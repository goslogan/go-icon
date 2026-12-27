package rt

import (
	"math"
	"strings"

	"github.com/goslogan/go-icon/internal/ucode"
)

// These are the built-in generators as compiled programs use them:
//
//	for g := in.To(a, b); g.Next(); {
//		... g.V() ...
//	}
//
// Next produces the next result and V is its value, until Next is called again. A
// loop can be left at any time. The common ones don't allocate memory; Gen does for
// the rest what the interpreter does.

// Range generates integers.
type Range struct {
	v, by int64
	left  uint64 // how many more there are
}

func (r *Range) V() Value { return Int(r.v) }

func (r *Range) Next() bool {
	if r.left == 0 {
		return false
	}
	r.left--
	r.v += r.by
	return true
}

// To generates a to b.
func (in *Interp) To(a, b Value) Range {
	if a.isInt() && b.isInt() && a.n > math.MinInt64 {
		if a.n > b.n {
			return Range{}
		}
		return Range{a.n - 1, 1, uint64(b.n) - uint64(a.n) + 1}
	}
	return in.ToBy(a, b, Int(1))
}

// ToBy generates a to b by c.
func (in *Interp) ToBy(a, b, c Value) Range {
	v, sig := in.operate(ucode.OpToby, a, b, c)
	if _, ok := in.outcome(v, sig, ucode.OpToby, a, b, c); !ok {
		return Range{}
	}
	from, to, by := intOf(a), intOf(b), intOf(c)
	var steps uint64
	if by > 0 {
		steps = (uint64(to) - uint64(from)) / uint64(by)
	} else {
		steps = (uint64(from) - uint64(to)) / -uint64(by)
	}
	if steps == math.MaxUint64 {
		steps--
	}
	return Range{from - by, by, steps + 1} // this can wrap round, and does so again
}

func intOf(v Value) int64 {
	n, _ := toInt(v)
	return n
}

// Gen generates the results of any operator or built-in function.
type Gen struct {
	in   *Interp
	v    Value
	g    generator // nil if there is one result at most
	more bool      // v is the next result
	p    *Proc
	op   ucode.Op // if p is nil
	n    int
	args [6]Value
}

func (g *Gen) V() Value { return g.v }

func (g *Gen) Next() bool {
	if g.more {
		g.more = false
		return true
	}
	return g.g != nil && g.resume()
}

func (g *Gen) resume() bool {
	v, sig := g.g.resume(g.in)
	if sig == sigFail || sig == sigError {
		g.g = nil
		g.outcome(v, sig)
		return false
	}
	g.v = v
	return true
}

func (g *Gen) outcome(v Value, sig signal) (Value, bool) {
	if g.p != nil {
		return g.in.called(v, sig, g.p, g.args[:g.n])
	}
	return g.in.outcome(v, sig, g.op, g.args[0], g.args[1], g.args[2])
}

func (g *Gen) start(v Value, sig signal) {
	if sig == sigSuspend {
		g.g = g.in.gen
	}
	g.v, g.more = g.outcome(v, sig)
}

// operation generates the results of an operator.
func (in *Interp) operation(op ucode.Op, a, b Value) Gen {
	g := Gen{in: in, op: op, args: [6]Value{a, b}}
	g.start(in.operate(op, a, b, Null))
	return g
}

// CallAll generates the results of a built-in function.
func (in *Interp) CallAll(p *Proc, args ...Value) Gen {
	base := len(in.args)
	in.args = append(in.args, args...)
	a := in.arguments(p, base)
	g := Gen{in: in, p: p}
	g.n = copy(g.args[:], a)
	g.start(p.fn(in, a))
	return g
}

// SwapUndo performs v <-> w.
func (in *Interp) SwapUndo(v, w Value) Gen { return in.operation(ucode.OpRswap, v, w) }

// Undo is a reversible assignment.
type Undo struct {
	in   *Interp
	v    Value // the variable
	old  Value
	next undoState
}

type undoState uint8

const (
	undoDone undoState = iota
	undoFirst
	undoRestore
)

func (u *Undo) V() Value { return u.v }

func (u *Undo) Next() bool {
	switch u.next {
	case undoFirst:
		u.next = undoRestore
		return true
	case undoRestore:
		u.next = undoDone
		if sig := u.in.assign(u.v, u.old); sig == sigError {
			u.in.outcome(Null, sig, ucode.OpRasgn, u.v, u.old, Null)
		}
	}
	return false
}

// AssignUndo performs v <- x.
func (in *Interp) AssignUndo(v, x Value) Undo {
	if !v.isVar() {
		in.err(111, v)
		in.outcome(Null, sigError, ucode.OpRasgn, v, x, Null)
		return Undo{}
	}
	old := in.deref(v)
	if _, ok := in.outcome(Null, in.assign(v, x), ucode.OpRasgn, v, x, Null); !ok {
		return Undo{}
	}
	return Undo{in, v, old, undoFirst}
}

// Elements generates the elements of a structure or string.
type Elements struct {
	in     *Interp
	v      Value
	b      *listBlock // for a list
	k      int
	s      string // for a string that won't change
	str    *Value // for the values of a string variable, which might change
	i      int
	values bool // rather than references
	other  Gen
}

func (e *Elements) V() Value { return e.v }

func (e *Elements) Next() bool {
	for ; e.b != nil; e.b, e.k = e.b.next, 0 {
		if e.k < e.b.used {
			i := e.b.slot(e.k)
			e.k++
			if e.values {
				e.v = e.b.slots[i]
			} else {
				e.v = Value{elemRef{e.b}, int64(i)}
			}
			return true
		}
	}
	if e.i < len(e.s) {
		e.i++
		e.v = Str(e.s[e.i-1 : e.i])
		return true
	}
	if e.str != nil {
		return e.nextOfVar()
	}
	if e.other.in == nil || !e.other.Next() {
		return false
	}
	e.v = e.other.v
	if e.values {
		e.v = e.in.deref(e.v)
	}
	return true
}

func (e *Elements) nextOfVar() bool {
	s, ok := e.str.asStr()
	if !ok {
		x := *e.str
		e.in.err(103, x)
		e.in.outcome(Null, sigError, ucode.OpBang, x, Null, Null)
	}
	if e.i >= len(s) {
		e.str = nil
		return false
	}
	e.i++
	e.v = Str(s[e.i-1 : e.i])
	return true
}

func (in *Interp) elements(x Value, values bool) Elements {
	e := Elements{in: in, values: values}
	switch r := x.ref.(type) {
	case strPtr:
		e.s = x.str()
		return e
	case *List:
		e.b = r.head
		return e
	case *Value:
		if l, ok := r.ref.(*List); ok {
			e.b = l.head
			return e
		}
	}
	e.other = in.operation(ucode.OpBang, x, Null)
	return e
}

// Elements generates !x, as references. If x is a reference to a variable that
// holds a string, they are references to parts of it.
func (in *Interp) Elements(x Value) Elements { return in.elements(x, false) }

// Values generates the values of !x.
func (in *Interp) Values(x Value) Elements { return in.elements(x, true) }

// ValuesVar generates the values of !x, where x is a variable. As with SetIndexVar,
// Go can still keep the variable on the stack.
func (in *Interp) ValuesVar(x *Value) Elements {
	if x.isStr() {
		return Elements{in: in, str: x, values: true}
	}
	return in.elements(*x, true)
}

// String scanning.

// Advance is a change of &pos, which is put back if another result is asked for.
type Advance struct {
	in   *Interp
	v    Value
	old  int64
	next undoState
	p    *Proc // tab or move, or nil for =s
	arg  Value
}

func (a *Advance) V() Value { return a.v }

func (a *Advance) Next() bool {
	if a.next == undoFirst {
		a.next = undoRestore
		return true
	}
	if a.next == undoRestore {
		a.restore()
	}
	return false
}

func (a *Advance) restore() {
	a.next = undoDone
	if _, sig := posGen(a.old).resume(a.in); sig == sigError {
		a.in.advanceOutcome(sig, a.p, a.arg)
	}
}

// advanceOutcome deals with failure or an error.
func (in *Interp) advanceOutcome(sig signal, p *Proc, arg Value) Advance {
	if p != nil {
		in.called(Null, sig, p, []Value{arg})
	} else {
		in.outcome(Null, sig, ucode.OpTabmat, arg, Null, Null)
	}
	return Advance{}
}

func (in *Interp) advanceTo(pos int64, p *Proc, arg Value) Advance {
	old := in.pos
	in.pos = pos
	return Advance{in, Str(in.subject.str()[min(old, pos)-1 : max(old, pos)-1]), old, undoFirst, p, arg}
}

// Tab performs tab(x).
func (in *Interp) Tab(x Value) Advance {
	n, ok := toInt(x)
	if !ok {
		in.err(101, x)
		return in.advanceOutcome(sigError, builtins["tab"], x)
	}
	pos, ok := cvPos(n, in.subject.n)
	if !ok {
		return Advance{}
	}
	return in.advanceTo(pos, procTab, x)
}

// Move performs move(x).
func (in *Interp) Move(x Value) Advance {
	n, ok := toInt(x)
	if !ok {
		in.err(101, x)
		return in.advanceOutcome(sigError, builtins["move"], x)
	}
	pos, ok := addInt(in.pos, n)
	if !ok || pos < 1 || pos > in.subject.n+1 {
		return Advance{}
	}
	return in.advanceTo(pos, procMove, x)
}

// TabMatch performs =x.
func (in *Interp) TabMatch(x Value) Advance {
	s, ok := toStr(x)
	if !ok {
		in.err(103, x)
		return in.advanceOutcome(sigError, nil, x)
	}
	if !strings.HasPrefix(in.subject.str()[in.pos-1:], s) {
		return Advance{}
	}
	return in.advanceTo(in.pos+int64(len(s)), nil, x)
}

var procTab, procMove = builtins["tab"], builtins["move"]

// scanCset converts the argument of a function that is to examine &subject.
func (in *Interp) scanCset(name string, x Value) (*Cset, bool) {
	if c, ok := x.ref.(*Cset); ok {
		return c, true
	}
	c, ok := toCset(x)
	if !ok {
		in.err(104, x)
		in.called(Null, sigError, builtins[name], []Value{x, Null, Null, Null})
	}
	return c, ok
}

// Upto generates upto(x) in the rest of &subject.
type Upto struct {
	c *Cset
	s string
	i int
}

func (g *Upto) V() Value { return Int(int64(g.i)) }

func (g *Upto) Next() bool {
	for g.i < len(g.s) {
		if g.i++; g.c.has(g.s[g.i-1]) {
			return true
		}
	}
	return false
}

func (in *Interp) Upto(x Value) Upto {
	c, ok := in.scanCset("upto", x)
	if !ok {
		return Upto{}
	}
	return Upto{c, in.subject.str(), int(in.pos) - 1}
}

// Find generates find(x) in the rest of &subject.
type Find struct {
	x, s string
	i    int
}

func (g *Find) V() Value { return Int(int64(g.i)) }

func (g *Find) Next() bool {
	if g.i <= len(g.s) {
		if k := strings.Index(g.s[g.i:], g.x); k >= 0 {
			g.i += k + 1
			return true
		}
		g.i = len(g.s) + 1
	}
	return false
}

func (in *Interp) Find(x Value) Find {
	s, ok := toStr(x)
	if !ok {
		in.err(103, x)
		in.called(Null, sigError, builtins["find"], []Value{x, Null, Null, Null})
		return Find{i: 1}
	}
	return Find{s, in.subject.str(), int(in.pos) - 1}
}

// Many performs many(x) on &subject.
func (in *Interp) Many(x Value) (Value, bool) {
	c, ok := in.scanCset("many", x)
	if !ok {
		return Null, false
	}
	s, i := in.subject.str(), int(in.pos)-1
	from := i
	for i < len(s) && c.has(s[i]) {
		i++
	}
	return Int(int64(i) + 1), i > from
}

// Any performs any(x) on &subject.
func (in *Interp) Any(x Value) (Value, bool) {
	c, ok := in.scanCset("any", x)
	if !ok {
		return Null, false
	}
	return Int(in.pos + 1), in.pos <= in.subject.n && c.has(in.subject.str()[in.pos-1])
}

// Match performs match(x) on &subject.
func (in *Interp) Match(x Value) (Value, bool) {
	s, ok := toStr(x)
	if !ok {
		in.err(103, x)
		in.called(Null, sigError, builtins["match"], []Value{x, Null, Null, Null})
		return Null, false
	}
	return Int(in.pos + int64(len(s))), strings.HasPrefix(in.subject.str()[in.pos-1:], s)
}
