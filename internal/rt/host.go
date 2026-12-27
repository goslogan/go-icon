package rt

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/goslogan/go-icon/internal/ucode"
)

// This file is what the embeddable library is built on: calls from Go to Icon,
// and from Icon to Go.
//
// A call from Go gets a co-expression of its own. That has a frame for a stub
// procedure that invokes whatever is being called, and stops the interpreter
// each time there is a result. So nothing in the interpreter's main loop needs
// to know whether the caller is Icon or Go. When a Go function called from Icon
// calls Icon in turn, a second main loop runs until it has a result.

// Instructions for stub procedures.
const (
	opYield = opFieldS + 1 + iota // stop with a result; when resumed, fail
	opDone                        // stop without a result
	opLoop                        // go to a, unless the program is to be interrupted
	opTrap                        // tell the debugger, then do what is in Proc.plain
)

// maxNested limits how deeply calls from Go to Icon and back can be nested,
// because each uses the Go stack, and running out of that is fatal.
const maxNested = 10000

// RunError is a run-time error.
type RunError struct {
	Num       int
	Text      string
	Val       Value
	HasVal    bool
	File      string
	Line      int
	Traceback string
	Cause     error // from a Go function
}

func (e *RunError) Error() string { return e.Text }

// ExitError says that the program called exit or stop.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// ErrFail is returned by a Go function that fails, in Icon's sense.
var ErrFail = errors.New("failure")

// Function is a Go function that Icon can call.
type Function func(args []Value) (Value, error)

// GenFunction is a Go generator that Icon can call. The function that it
// returns produces the next result each time it is called.
type GenFunction func(args []Value) (func() (Value, error), error)

// hostError turns an error from a Go function into an outcome.
func (in *Interp) hostError(err error) (Value, signal) {
	in.checkInterrupt()
	var exit *ExitError
	switch {
	case err == ErrFail:
		return fail()
	case errors.As(err, &exit):
		in.exit(exit.Code)
	}
	in.errn(217)
	in.pend.cause = err
	return Null, sigError
}

func (f Function) proc(name string) *Proc {
	return &Proc{name: name, nparam: -1, fn: func(in *Interp, a []Value) (Value, signal) {
		v, err := f(a)
		if err != nil {
			return in.hostError(err)
		}
		return ret(v)
	}}
}

type hostGen func() (Value, error)

func (g hostGen) resume(in *Interp) (Value, signal) {
	v, err := g()
	if err != nil {
		return in.hostError(err)
	}
	return ret(v)
}

func (f GenFunction) proc(name string) *Proc {
	return &Proc{name: name, nparam: -1, fn: func(in *Interp, a []Value) (Value, signal) {
		next, err := f(a)
		if err != nil {
			return in.hostError(err)
		}
		return in.generate(hostGen(next))
	}}
}

// stub returns a procedure that calls the value on its stack with nargs
// arguments.
func (in *Interp) stub(nargs int) *Proc {
	if p := in.stubs[nargs]; p != nil {
		return p
	}
	code := []instr{
		{op: ucode.OpInvoke, a: int32(nargs)},
		{op: opYield},
		{op: opDone},
	}
	for i := range code {
		code[i].fail, code[i].next = -1, int32(i)+1
	}
	p := &Proc{kind: kindProcedure, code: code, plain: code, src: &procSource{}, room: nargs + 16, stub: true}
	if in.stubs == nil {
		in.stubs = map[int]*Proc{}
	}
	in.stubs[nargs] = p
	return p
}

// Thread is a call from Go that can produce a sequence of results.
type Thread struct {
	in      *Interp
	c       *Coexpr
	started bool
	done    bool
}

// Start prepares to call p.
func (in *Interp) Start(p Value, args []Value) *Thread {
	in.coexprSer++
	s := in.stub(len(args))
	c := &Coexpr{
		id:    in.coexprSer,
		size:  1,
		busy:  true,
		stk:   make([]Value, 1+len(args)+s.room+16),
		sp:    1 + len(args),
		marks: []mark{{kind: markExpr, pc: 2, efp: -1, gfp: -1}},
		gfp:   -1,
		fr:    &frame{proc: s, efp: -1, gfp: -1},
	}
	c.stk[0] = p
	copy(c.stk[1:], args)
	return &Thread{in: in, c: c}
}

// StartMain prepares to run the main procedure.
func (in *Interp) StartMain(args []string) (*Thread, error) {
	p, ok := in.globals[0].ref.(*Proc)
	if !ok || in.globalNames[0] != "main" {
		return nil, &RunError{Num: 117, Text: errorText[117]}
	}
	var a []Value
	if p.nparam != 0 {
		vals := make([]Value, len(args))
		for i, s := range args {
			vals[i] = Str(s)
		}
		a = []Value{{in.newList(vals), 0}}
	}
	t := in.Start(in.globals[0], a)
	// As far as the program can tell, this is the first co-expression.
	in.coexprSer--
	t.c.id = 1
	t.c.pushActivator(t.c)
	in.main = t.c
	return t, nil
}

// Next produces the next result. ok is false if there isn't one.
func (t *Thread) Next(ctx context.Context) (v Value, ok bool, err error) {
	if t.done {
		return Null, false, nil
	}
	in := t.in
	if err := ctx.Err(); err != nil {
		return Null, false, err
	}
	if in.nested >= maxNested {
		return Null, false, &RunError{Num: 301, Text: errorText[301]}
	}

	cur, busy, host, outer := in.cur, in.cur.busy, in.host, in.ctx
	level, subject, pos := in.level, in.subject, in.pos
	cur.busy, t.c.busy = true, false
	in.cur, in.host, in.ctx = t.c, t.c, ctx
	in.nested++
	stop := func() bool { return true }
	if ctx.Done() != nil {
		stop = context.AfterFunc(ctx, func() { in.stop.Store(true) })
	}
	defer func() {
		r := recover()
		stop()
		if r != nil {
			// What was being evaluated can't be continued.
			in.cur.busy = true
			t.done = true
			in.level, in.subject, in.pos = level, subject, pos
		}
		t.c.busy, cur.busy = true, busy
		in.cur, in.host, in.ctx = cur, host, outer
		in.nested--
		if outer != nil && outer.Err() != nil {
			in.stop.Store(true) // it can have been cleared
		}
		if r != nil {
			e, isExit := r.(exitPanic)
			if !isExit {
				panic(r)
			}
			v, ok, err = Null, false, e.err
			if err == nil {
				err = &ExitError{e.code}
			}
		}
	}()
	if t.started {
		in.run(runResume, 0)
	} else {
		t.started = true
		in.run(runStart, 0)
	}
	if !in.yielded {
		t.done = true
		return Null, false, nil
	}
	v = in.deref(in.result)
	in.result = Null
	return v, true, nil
}

// checkInterrupt stops the program if its context is done.
func (in *Interp) checkInterrupt() {
	if !in.stop.Load() {
		return
	}
	in.stop.Store(false)
	if in.ctx != nil && in.ctx.Err() != nil {
		panic(exitPanic{1, in.ctx.Err()})
	}
}

// canSwitch reports whether next can be activated. It can't be if it is waiting
// for a Go function to return, or belongs to a different call from Go.
func (in *Interp) canSwitch(next *Coexpr) bool {
	return !next.busy && (!next.wantsValue || next.host == in.host)
}

// Context returns the context of the innermost call from Go.
func (in *Interp) Context() context.Context {
	if in.ctx == nil {
		return context.Background()
	}
	return in.ctx
}

// Close closes the files that the program left open.
func (in *Interp) Close() {
	for f := range in.files {
		f.close()
		delete(in.files, f)
	}
	in.output.w.Flush()
	in.errout.w.Flush()
}

// Lookup returns the procedure, function, or record constructor that a string
// refers to when it is invoked with nargs arguments.
func (in *Interp) Lookup(name string, nargs int) (Value, bool) {
	p := in.lookupProc(name, nargs)
	return Value{p, 0}, p != nil
}

// NewRecord makes a record of the named type.
func (in *Interp) NewRecord(name string, fields []Value) (Value, error) {
	for i, n := range in.globalNames {
		if p, ok := in.globals[i].ref.(*Proc); ok && n == name && p.kind == kindRecord {
			if len(fields) > len(p.fields) {
				return Null, fmt.Errorf("record %s has only %d fields", name, len(p.fields))
			}
			r := p.newRecord()
			copy(r.vals, fields)
			return Value{r, 0}, nil
		}
	}
	return Null, fmt.Errorf("no record type %q", name)
}

// Global returns the global variable with the given name, or nil.
func (in *Interp) Global(name string) *Value {
	for i, n := range in.globalNames {
		if n == name {
			return &in.globals[i]
		}
	}
	return nil
}

// NewList returns a list that takes ownership of vals.
func (in *Interp) NewList(vals []Value) Value { return Value{in.newList(vals), 0} }

// NewSet returns a set of the given members.
func (in *Interp) NewSet(vals []Value) Value {
	s := in.newSet(int64(len(vals)))
	for _, v := range vals {
		s.insert(v)
	}
	return Value{s, 0}
}

// NewTable returns an empty table.
func (in *Interp) NewTable(def Value) Value { return Value{in.newTable(def), 0} }

// BigInt returns an Icon integer.
func BigInt(b *big.Int) Value { return bigInt(new(big.Int).Set(b)) }

// TypeName returns the result of type(v).
func (v Value) TypeName() string { return typeName(v) }

// Image returns the result of image(v).
func (v Value) Image() string { return image(v) }

// IsNull reports whether v is &null.
func (v Value) IsNull() bool { return v.isNull() }

// ToInt converts v as Icon does when it needs an integer.
func (v Value) ToInt() (int64, bool) { return toInt(v) }

// ToBig is like ToInt but has no limit on the size.
func (v Value) ToBig() (*big.Int, bool) {
	n, ok := toInteger(v)
	if !ok {
		return nil, false
	}
	if b, isBig := n.ref.(*big.Int); isBig {
		return new(big.Int).Set(b), true
	}
	return big.NewInt(n.n), true
}

// ToReal converts v as Icon does when it needs a real.
func (v Value) ToReal() (float64, bool) { return toReal(v) }

// ToStr converts v as Icon does when it needs a string. The result shares no
// memory with the interpreter.
func (v Value) ToStr() (string, bool) {
	s, ok := toStr(v)
	return strings.Clone(s), ok
}

// Size returns the result of *v, or 0 if it has no size.
func (v Value) Size() int {
	switch r := v.ref.(type) {
	case *List:
		return int(r.size)
	case *Set:
		return int(r.size)
	case *Table:
		return int(r.size)
	case *Record:
		return len(r.vals)
	case *Cset:
		return r.count()
	case *Coexpr:
		return int(r.size)
	}
	s, _ := toStr(v)
	return len(s)
}

// element returns a reference to v[key] if v is a list or record.
func (v Value) element(key Value) (Value, bool) {
	switch r := v.ref.(type) {
	case *List:
		if i, ok := toInt(key); ok {
			if p, ok := cvPos(i, r.size); ok && p <= r.size {
				return r.at(p), true
			}
		}
	case *Record:
		if name, ok := key.asStr(); ok {
			for i, f := range r.con.fields {
				if f == name {
					return Value{fieldRef{r}, int64(i)}, true
				}
			}
		}
		if i, ok := toInt(key); ok {
			n := int64(len(r.vals))
			if p, ok := cvPos(i, n); ok && p <= n {
				return Value{fieldRef{r}, p - 1}, true
			}
		}
	}
	return Null, false
}

// At returns v[key]. For a table without that key, it returns the default value
// and false.
func (v Value) At(key Value) (Value, bool) {
	switch r := v.ref.(type) {
	case *Table:
		if e, _ := r.find(key, hash(key)); e != nil {
			return e.val, true
		}
		return r.def, false
	case *Set:
		e, _ := r.find(key, hash(key))
		return key, e != nil
	case *List, *Record:
		e, ok := v.element(key)
		switch r := e.ref.(type) {
		case elemRef:
			e = r.slots[e.n]
		case fieldRef:
			e = r.vals[e.n]
		}
		return e, ok
	}
	s, ok := toStr(v)
	i, isInt := toInt(key)
	if ok && isInt {
		if p, ok := cvPos(i, int64(len(s))); ok && p <= int64(len(s)) {
			return Str(s[p-1 : p]), true
		}
	}
	return Null, false
}

// SetAt assigns x to v[key]. It reports whether that is possible.
func (v Value) SetAt(key, x Value) bool {
	if t, ok := v.ref.(*Table); ok {
		t.assign(key, hash(key), x)
		return true
	}
	e, ok := v.element(key)
	switch r := e.ref.(type) {
	case elemRef:
		r.slots[e.n] = x
	case fieldRef:
		r.vals[e.n] = x
	}
	return ok
}

// Pairs returns the keys and values of a structure. A list's keys are its
// indexes, a record's are the names of its fields, and a set's are the same as
// the values.
func (v Value) Pairs() (keys, vals []Value) {
	add := func(k, x Value) { keys, vals = append(keys, k), append(vals, x) }
	switch r := v.ref.(type) {
	case *List:
		for i, x := range r.values() {
			add(Int(int64(i)+1), x)
		}
	case *Record:
		for i, x := range r.vals {
			add(Str(r.con.fields[i]), x)
		}
	case *Table:
		r.each(func(e *hashElem) bool { add(e.key, e.val); return true })
	case *Set:
		r.each(func(e *hashElem) bool { add(e.key, e.key); return true })
	}
	return
}
