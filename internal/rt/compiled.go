package rt

import (
	"math"
	"runtime/debug"
	"slices"

	"github.com/goslogan/go-icon/internal/ucode"
)

// This file is what the Go programs written by icon2go are built on; package
// compiled makes it available to them. An Icon procedure becomes a Go function,
// and goal-directed evaluation becomes nested Go statements: what can fail is
// an if statement, and what can produce several results is a loop. The
// operations themselves are those of the interpreter.
//
// Where a Value is said to be a reference, it can also be a plain value.

// Results is a sequence of results, for a range statement.
type Results = func(yield func(Value) bool)

// GoProc is an Icon procedure as a Go function. The runtime calls it with as
// many arguments as the procedure has parameters.
type GoProc = func(in *Interp, a []Value) (Value, bool)

// GoGenerator is an Icon procedure that can suspend, as a Go function.
type GoGenerator = func(in *Interp, a []Value) Results

// GoGlobal is a global variable of a compiled program.
type GoGlobal struct {
	Name string
	Var  *Value // where it is kept, or nil if nothing refers to it by name
	Proc *Proc  // its initial value, or nil
}

// GoProgram is a compiled program.
type GoProgram struct {
	Main    *Proc
	Globals []GoGlobal
	Fields  []string // field names, indexed by field id
	Lines   []GoLines

	Tracing bool // the program has the code that tracing needs
	Trace   bool // &trace is to be on at the start

	// ErrorKw says that the program can set &error, and so checks each operation
	// that can only fail if there is an error.
	ErrorKw bool
	// Frames says that every procedure calls Frame.
	Frames bool
}

// maxGoLevel bounds procedure depth in compiled programs, which use the Go
// stack. A program that exceeds maxGoStack can't report it.
const (
	maxGoLevel = 1 << 19
	maxGoStack = min(4<<30, math.MaxInt)
)

// RunGo runs a compiled program and returns its exit status.
func RunGo(p *GoProgram, cfg Config, args []string) (int, error) {
	in, err := New(&ucode.Program{Fields: p.Fields}, cfg)
	if err != nil {
		return 0, err
	}
	in.compiled = true
	in.goErrorKw, in.goFrames, in.goLines = p.ErrorKw, p.Frames, p.Lines
	if !p.Tracing {
		in.trace = 0
	} else if p.Trace && in.trace == 0 {
		in.trace = -1
	}
	in.main.pushActivator(in.main)
	in.maxLevel = min(in.maxLevel, maxGoLevel)
	in.globalVars = make([]*Value, len(p.Globals))
	in.globalNames = make([]string, len(p.Globals))
	for i, g := range p.Globals {
		if g.Var == nil {
			g.Var = new(Value)
		}
		if g.Proc != nil {
			*g.Var = Value{g.Proc, 0}
		}
		in.globalVars[i], in.globalNames[i] = g.Var, g.Name
	}
	debug.SetMaxStack(maxGoStack)
	return in.finish(func() {
		defer in.finishTraceback()
		a := []Value{}
		if p.Main.nparam != 0 {
			vals := make([]Value, len(args))
			for i, s := range args {
				vals[i] = Str(s)
			}
			a = append(a, in.List(vals...))
		}
		in.Call(p.Main, a...)
	}), nil
}

// NewGoProc returns a procedure. nparam is negative if the last parameter
// takes a variable number of arguments.
func NewGoProc(name string, nparam int, f GoProc) *Proc {
	return &Proc{name: name, nparam: nparam, nargs: max(nparam, -nparam), kind: kindProcedure, goProc: f}
}

// NewGoGenerator is like NewGoProc for a procedure that can suspend.
func NewGoGenerator(name string, nparam int, f GoGenerator) *Proc {
	return &Proc{name: name, nparam: nparam, nargs: max(nparam, -nparam), kind: kindProcedure, goGen: f}
}

// NewGoRecord returns a record constructor. ids are the field ids.
func NewGoRecord(name string, fields []string, ids []int) *Proc {
	c := &Proc{name: name, nparam: len(fields), kind: kindRecord, fields: fields}
	for i, id := range ids {
		for id >= len(c.fieldAt) {
			c.fieldAt = append(c.fieldAt, -1)
		}
		c.fieldAt[id] = int32(i)
	}
	c.fn = makeRecord(c)
	return c
}

// Builtin returns a built-in function.
func Builtin(name string) *Proc { return builtins[name] }

// CsetOf returns the cset of the characters in s.
func CsetOf(s string) Value {
	c := newCset(s)
	c.count()
	return Value{c, 0}
}

// KeywordRef returns a reference to a keyword that is a variable, or the value
// of one that never changes. The name doesn't include the &.
func KeywordRef(name string) Value {
	v, _ := keywords[name].fn(nil, nil)
	return v
}

// Ref returns a reference to a variable.
func Ref(p *Value) Value { return Value{p, 0} }

// Enter begins a procedure.
func (in *Interp) Enter() {
	if in.level++; in.level > in.maxLevel {
		in.fatal(301)
	}
}

// Leave ends a procedure.
func (in *Interp) Leave() {
	in.level--
	if in.unwind != nil {
		in.unwind.left()
	}
}

// Generator returns the results of a procedure that can suspend. body is given a
// function that produces a result, which returns false if no more are wanted. It
// returns the last result, as other procedures do. Tracebacks depend on the names
// of these functions; see goframes.go.
//
//go:noinline
func (in *Interp) Generator(body func(suspend func(Value) bool) (Value, bool)) Results {
	return func(yield func(Value) bool) {
		more := true
		v, ok := in.generatorBody(body, yield, &more)
		if ok && more {
			yield(v)
		}
	}
}

//go:noinline
func (in *Interp) generatorBody(body func(func(Value) bool) (Value, bool), yield func(Value) bool, more *bool) (Value, bool) {
	outer := in.frame
	defer func() {
		in.frame = outer
		in.Leave()
	}()
	in.Enter()
	return body(func(v Value) bool {
		in.level--
		inner := in.frame
		in.frame = outer
		*more = yield(v)
		in.frame = inner
		in.level++
		return *more
	})
}

// Deref returns the value of a reference.
func (in *Interp) Deref(v Value) Value { return in.deref(v) }

// DerefLocal returns the value of v if it refers to one of the variables, which
// are those of a procedure that is about to return it, or to part of one.
func (in *Interp) DerefLocal(v Value, vars ...*Value) Value {
	of := v
	if s, ok := v.ref.(*subsRef); ok {
		of = s.v
	}
	if p, ok := of.ref.(*Value); ok && slices.Contains(vars, p) {
		return in.deref(v)
	}
	return v
}

// outcome turns the outcome of an operator that isn't to be resumed into a
// result, and whether there is one.
func (in *Interp) outcome(v Value, sig signal, op ucode.Op, a, b, c Value) (Value, bool) {
	switch sig {
	case sigFail:
		return Null, false
	case sigError:
		in.compiledError(op, []Value{Null, a, b, c}, -1)
		return Null, false
	}
	return v, true
}

// called is like outcome for an invocation.
func (in *Interp) called(v Value, sig signal, p *Proc, args []Value) (Value, bool) {
	switch sig {
	case sigFail:
		return Null, false
	case sigError:
		in.compiledError(ucode.OpInvoke, append([]Value{{p, 0}}, args...), -1)
		return Null, false
	}
	return v, true
}

// operate performs an operator. Operators don't call anything that could use
// opArgs again, and don't keep their arguments.
func (in *Interp) operate(op ucode.Op, a, b, c Value) (Value, signal) {
	p := operators[op]
	in.opArgs = [3]Value{a, b, c}
	return p.fn(in, in.opArgs[:p.nparam:p.nparam])
}

func (in *Interp) one(op ucode.Op, a, b, c Value) (Value, bool) {
	v, sig := in.operate(op, a, b, c)
	return in.outcome(v, sig, op, a, b, c)
}

// value performs an operator that doesn't fail, unless &error is set; see Check.
func (in *Interp) value(op ucode.Op, a, b Value) Value {
	v, ok := in.one(op, a, b, Null)
	if !ok {
		in.unchecked = true
	}
	return v
}

// Check is given the result of an operation that fails only if &error is set, and
// says whether that has happened.
func (in *Interp) Check(v Value) (Value, bool) {
	if in.unchecked {
		in.unchecked = false
		return Null, false
	}
	return v, true
}

func (in *Interp) all(op ucode.Op, a, b, c Value) Results {
	return func(yield func(Value) bool) {
		v, sig := in.operate(op, a, b, c)
		if sig == sigSuspend {
			v, sig = in.resumeAll(yield, v)
		}
		if v, ok := in.outcome(v, sig, op, a, b, c); ok {
			yield(v)
		}
	}
}

// resumeAll passes on the results of a generator, whose first is v. It returns the
// outcome that ended it: failure or an error.
func (in *Interp) resumeAll(yield func(Value) bool, v Value) (Value, signal) {
	for g := in.gen; ; {
		if !yield(v) {
			return fail()
		}
		var sig signal
		if v, sig = g.resume(in); sig == sigFail || sig == sigError {
			return v, sig
		}
	}
}

// Arithmetic. Integers and reals are dealt with here if the result is simple.

func (in *Interp) Add(a, b Value) Value {
	if a.isInt() && b.isInt() {
		if n, ok := addInt(a.n, b.n); ok {
			return Int(n)
		}
	}
	return in.value(ucode.OpPlus, a, b)
}

func (in *Interp) Sub(a, b Value) Value {
	if a.isInt() && b.isInt() {
		if n, ok := subInt(a.n, b.n); ok {
			return Int(n)
		}
	}
	return in.value(ucode.OpMinus, a, b)
}

func (in *Interp) Mul(a, b Value) Value {
	if a.isInt() && b.isInt() {
		if n, ok := mulInt(a.n, b.n); ok {
			return Int(n)
		}
	}
	return in.value(ucode.OpMult, a, b)
}

func (in *Interp) Div(a, b Value) Value {
	if a.isInt() && b.isInt() && b.n > 0 {
		return Int(a.n / b.n)
	}
	return in.value(ucode.OpDiv, a, b)
}

func (in *Interp) Mod(a, b Value) Value {
	if a.isInt() && b.isInt() && b.n > 0 {
		return Int(a.n % b.n)
	}
	return in.value(ucode.OpMod, a, b)
}

func (in *Interp) Power(a, b Value) Value { return in.value(ucode.OpPower, a, b) }
func (in *Interp) Neg(a Value) Value      { return in.value(ucode.OpNeg, a, Null) }
func (in *Interp) Number(a Value) Value   { return in.value(ucode.OpNumber, a, Null) }

// Strings, csets, and structures.

func (in *Interp) Concat(a, b Value) Value     { return in.value(ucode.OpCat, a, b) }
func (in *Interp) ListConcat(a, b Value) Value { return in.value(ucode.OpLconcat, a, b) }
func (in *Interp) Union(a, b Value) Value      { return in.value(ucode.OpUnions, a, b) }
func (in *Interp) Inter(a, b Value) Value      { return in.value(ucode.OpInter, a, b) }
func (in *Interp) Diff(a, b Value) Value       { return in.value(ucode.OpDiff, a, b) }
func (in *Interp) Compl(a Value) Value         { return in.value(ucode.OpCompl, a, Null) }

func (in *Interp) Size(a Value) Value {
	switch r := a.ref.(type) {
	case strPtr:
		return Int(a.n)
	case *List:
		return Int(r.size)
	}
	return in.value(ucode.OpSize, a, Null)
}

// List returns a new list, which keeps vals.
func (in *Interp) List(vals ...Value) Value { return Value{in.newList(vals), 0} }

// Comparison. Each function says whether the comparison succeeds; Compare
// also gives its result, which is the second operand after conversion.

func (in *Interp) compare(op ucode.Op, a, b Value) bool {
	if a.isInt() && b.isInt() {
		return compareHolds(op, cmpInt(a.n, b.n))
	}
	_, ok := in.one(op, a, b, Null)
	return ok
}

func (in *Interp) NumEq(a, b Value) bool { return in.compare(ucode.OpNumeq, a, b) }
func (in *Interp) NumNe(a, b Value) bool { return in.compare(ucode.OpNumne, a, b) }
func (in *Interp) NumLt(a, b Value) bool { return in.compare(ucode.OpNumlt, a, b) }
func (in *Interp) NumLe(a, b Value) bool { return in.compare(ucode.OpNumle, a, b) }
func (in *Interp) NumGt(a, b Value) bool { return in.compare(ucode.OpNumgt, a, b) }
func (in *Interp) NumGe(a, b Value) bool { return in.compare(ucode.OpNumge, a, b) }

func (in *Interp) compareStr(op ucode.Op, a, b Value) bool {
	_, ok := in.one(op, a, b, Null)
	return ok
}

func (in *Interp) StrEq(a, b Value) bool { return in.compareStr(ucode.OpLexeq, a, b) }
func (in *Interp) StrNe(a, b Value) bool { return in.compareStr(ucode.OpLexne, a, b) }
func (in *Interp) StrLt(a, b Value) bool { return in.compareStr(ucode.OpLexlt, a, b) }
func (in *Interp) StrLe(a, b Value) bool { return in.compareStr(ucode.OpLexle, a, b) }
func (in *Interp) StrGt(a, b Value) bool { return in.compareStr(ucode.OpLexgt, a, b) }
func (in *Interp) StrGe(a, b Value) bool { return in.compareStr(ucode.OpLexge, a, b) }

// Same reports whether a === b.
func (in *Interp) Same(a, b Value) bool { return equiv(a, b) }

// NotSame reports whether a ~=== b.
func (in *Interp) NotSame(a, b Value) bool { return !equiv(a, b) }

// CompareOp is a comparison operator.
type CompareOp ucode.Op

const (
	NumEq = CompareOp(ucode.OpNumeq)
	NumNe = CompareOp(ucode.OpNumne)
	NumLt = CompareOp(ucode.OpNumlt)
	NumLe = CompareOp(ucode.OpNumle)
	NumGt = CompareOp(ucode.OpNumgt)
	NumGe = CompareOp(ucode.OpNumge)
	StrEq = CompareOp(ucode.OpLexeq)
	StrNe = CompareOp(ucode.OpLexne)
	StrLt = CompareOp(ucode.OpLexlt)
	StrLe = CompareOp(ucode.OpLexle)
	StrGt = CompareOp(ucode.OpLexgt)
	StrGe = CompareOp(ucode.OpLexge)
)

func (in *Interp) Compare(a Value, op CompareOp, b Value) (Value, bool) {
	return in.one(ucode.Op(op), a, b, Null)
}

// Parts of structures and strings. The functions whose names end in Ref return
// a reference, so that the part can be assigned to; to assign to part of a
// string, x must be a reference to a variable.

// Index returns the value of x[i].
func (in *Interp) Index(x, i Value) (Value, bool) {
	switch r := x.ref.(type) {
	case *List:
		if b := r.head; i.isInt() && i.n > 0 && i.n <= int64(b.used) {
			return b.slots[b.slot(int(i.n-1))], true
		}
	case strPtr:
		if i.isInt() && i.n > 0 && i.n <= x.n {
			return Str(x.str()[i.n-1 : i.n]), true
		}
	case *Table:
		if e, _ := r.find(i, hash(i)); e != nil {
			return e.val, true
		}
		return r.def, true
	}
	v, ok := in.one(ucode.OpSubsc, x, i, Null)
	return in.deref(v), ok
}

func (in *Interp) IndexRef(x, i Value) (Value, bool) { return in.one(ucode.OpSubsc, x, i, Null) }

// Section returns the value of x[i:j].
func (in *Interp) Section(x, i, j Value) (Value, bool) {
	v, ok := in.one(ucode.OpSect, x, i, j)
	return in.deref(v), ok
}

func (in *Interp) SectionRef(x, i, j Value) (Value, bool) { return in.one(ucode.OpSect, x, i, j) }

// FieldRef returns a reference to a field of a record. id is negative if no
// record has a field with the name.
func (in *Interp) FieldRef(x Value, id int) Value {
	r, ok := x.ref.(*Record)
	if !ok {
		return in.fieldError(107, x, id)
	}
	if id < 0 || id >= len(r.con.fieldAt) || r.con.fieldAt[id] < 0 {
		return in.fieldError(207, x, id)
	}
	return Value{fieldRef{r}, int64(r.con.fieldAt[id])}
}

func (in *Interp) fieldError(num int, x Value, id int) Value {
	in.err(num, x)
	in.compiledError(ucode.OpField, []Value{Null, x}, id)
	in.unchecked = true
	return Null
}

// Field returns the value of a field.
func (in *Interp) Field(x Value, id int) Value { return in.deref(in.FieldRef(x, id)) }

// Random returns ?x.
func (in *Interp) Random(x Value) (Value, bool) { return in.one(ucode.OpRandom, x, Null, Null) }

// Assignment.

// Assign performs v := x, where x is not a reference. It fails if v is a
// keyword that can't have the value.
func (in *Interp) Assign(v, x Value) bool {
	_, ok := in.outcome(Null, in.assign(v, x), ucode.OpAsgn, v, x, Null)
	return ok
}

// Swap performs v :=: w.
func (in *Interp) Swap(v, w Value) bool {
	_, ok := in.one(ucode.OpSwap, v, w, Null)
	return ok
}

// AssignUndo performs v <- x.
func (in *Interp) AssignUndo(v, x Value) Results { return in.all(ucode.OpRasgn, v, x, Null) }

// SwapUndo performs v <-> w.
func (in *Interp) SwapUndo(v, w Value) Results { return in.all(ucode.OpRswap, v, w, Null) }

// Generation.

// To generates a to b.
func (in *Interp) To(a, b Value) Results { return in.ToBy(a, b, Int(1)) }

// ToBy generates a to b by c.
func (in *Interp) ToBy(a, b, c Value) Results {
	return func(yield func(Value) bool) {
		if a.isInt() && b.isInt() && c.isInt() && c.n > 0 {
			for i, ok := a.n, true; ok && i <= b.n; i, ok = addInt(i, c.n) {
				if !yield(Int(i)) {
					return
				}
			}
			return
		}
		in.all(ucode.OpToby, a, b, c)(yield)
	}
}

// Elements generates !x. If x is a reference to a variable that holds a string,
// the results are references to parts of it.
func (in *Interp) Elements(x Value) Results { return in.all(ucode.OpBang, x, Null, Null) }

// TabMatch generates =x.
func (in *Interp) TabMatch(x Value) Results { return in.all(ucode.OpTabmat, x, Null, Null) }

// Limit returns the number of results that x allows an expression.
func (in *Interp) Limit(x Value) int64 {
	n, ok := toInt(x)
	if !ok {
		in.err(101, x)
	} else if n < 0 {
		in.err(205, Int(n))
	} else {
		return n
	}
	in.compiledError(ucode.OpLimit, []Value{x}, -1)
	return 0
}

// String scanning.

// Scan is a scanning environment that isn't in use: the one outside a scanning
// expression while that is being evaluated, and the one inside while its result
// is being used.
type Scan struct {
	subject Value
	pos     int64
}

// Scan begins to scan a string, and returns the environment outside. If x isn't
// a string, that is for Check to find out.
func (in *Interp) Scan(x Value) Scan {
	outside := Scan{in.subject, in.pos}
	s, ok := toStr(x)
	if !ok {
		in.err(103, x)
		in.compiledError(ucode.OpBscan, []Value{x}, -1)
		in.unchecked = true
		return outside
	}
	in.subject, in.pos = Str(s), 1
	return outside
}

// SwitchScan exchanges the current environment and s.
func (in *Interp) SwitchScan(s *Scan) {
	in.subject, s.subject = s.subject, in.subject
	in.pos, s.pos = s.pos, in.pos
}

// EndScan goes back to s.
func (in *Interp) EndScan(s *Scan) { in.subject, in.pos = s.subject, s.pos }

// Keywords.

// Keyword returns the first result of a keyword.
func (in *Interp) Keyword(name string) (Value, bool) {
	v, sig := keywords[name].fn(in, nil)
	return v, sig != sigFail
}

// KeywordValue returns the value of a keyword that doesn't fail.
func (in *Interp) KeywordValue(name string) Value {
	v, _ := in.Keyword(name)
	return v
}

// KeywordResults generates the results of a keyword.
func (in *Interp) KeywordResults(name string) Results {
	return func(yield func(Value) bool) {
		v, sig := keywords[name].fn(in, nil)
		if sig == sigSuspend {
			in.resumeAll(yield, v) // there are no errors
		} else if sig == sigReturn {
			yield(v)
		}
	}
}

// Invocation.

// arguments removes the arguments that begin at base from in.args, and returns as
// many as p needs. They must be used before anything else is put there.
func (in *Interp) arguments(p *Proc, base int) []Value {
	if p.kind == kindProcedure && p.nparam < 0 {
		// The last parameter gets a list of the remaining arguments.
		for len(in.args)-base < p.nargs-1 {
			in.args = append(in.args, Null)
		}
		rest := append([]Value(nil), in.args[base+p.nargs-1:]...)
		in.args = append(in.args[:base+p.nargs-1], in.List(rest...))
	} else {
		n := p.nparam
		if n < 0 {
			n = max(-n-1, len(in.args)-base)
		}
		for len(in.args)-base < n {
			in.args = append(in.args, Null)
		}
		in.args = in.args[:base+n]
	}
	a := in.args[base:len(in.args):len(in.args)]
	in.args = in.args[:base]
	return a
}

// allFrom calls p with the arguments that begin at base, and passes on its results.
func (in *Interp) allFrom(p *Proc, base int, yield func(Value) bool) {
	a := in.arguments(p, base)
	switch {
	case p.goGen != nil:
		p.goGen(in, a)(yield)
	case p.goProc != nil:
		if v, ok := p.goProc(in, a); ok {
			yield(v)
		}
	default:
		v, sig := p.fn(in, a)
		if sig != sigSuspend {
			if v, ok := in.called(v, sig, p, a); ok {
				yield(v)
			}
			return
		}
		// The arguments are needed if there is an error later.
		var kept [6]Value
		n := copy(kept[:], a)
		v, sig = in.resumeAll(yield, v)
		in.called(v, sig, p, kept[:n])
	}
}

// Call calls a procedure, function, or record constructor that produces at
// most one result, or of which only the first is wanted. The arguments must not
// be references.
func (in *Interp) Call(p *Proc, args ...Value) (Value, bool) {
	base := len(in.args)
	in.args = append(in.args, args...)
	if p.goGen != nil {
		for v := range p.goGen(in, in.arguments(p, base)) {
			return v, true
		}
		return Null, false
	}
	if p.goProc != nil {
		return p.goProc(in, in.arguments(p, base))
	}
	a := in.arguments(p, base)
	v, sig := p.fn(in, a)
	return in.called(v, sig, p, a)
}

// CallAll is like Call for a function that is a generator.
func (in *Interp) CallAll(p *Proc, args ...Value) Results {
	return func(yield func(Value) bool) {
		base := len(in.args)
		in.args = append(in.args, args...)
		in.allFrom(p, base, yield)
	}
}

// Invoke applies any value to arguments, which can be references.
func (in *Interp) Invoke(f Value, args ...Value) Results {
	return in.invoke(f, args, ucode.OpInvoke)
}

// invoke does the work of Invoke. op is for error messages.
func (in *Interp) invoke(f Value, args []Value, op ucode.Op) Results {
	return func(yield func(Value) bool) {
		p, ok := f.ref.(*Proc)
		if !ok {
			if n, isInt := toInt(f); isInt {
				if k, ok := cvPos(n, int64(len(args))); ok && k <= int64(len(args)) {
					yield(args[k-1])
				}
				return
			}
			name, isStr := toStr(f)
			if isStr {
				p = in.lookupProc(name, len(args))
			}
			if p == nil {
				if isStr {
					f = Str(name)
				}
				in.err(106, f)
				in.compiledError(op, append([]Value{f}, args...), -1)
				return
			}
		}
		if !in.goFrames && (p == builtins["display"] || p == builtins["name"] || p == builtins["variable"]) {
			// These look at a procedure's variables, and there aren't any frames.
			in.err(121, Str(p.name))
			in.compiledError(ucode.OpInvoke, append([]Value{{p, 0}}, args...), -1)
			return
		}
		base := len(in.args)
		in.args = append(in.args, args...)
		if !p.keepVars {
			for i := base; i < len(in.args); i++ {
				in.args[i] = in.deref(in.args[i])
			}
		}
		in.allFrom(p, base, yield)
	}
}

// InvokeList performs f ! x.
func (in *Interp) InvokeList(f, x Value) Results {
	in.applyArg = x
	switch r := x.ref.(type) {
	case *List:
		return in.invoke(f, r.values(), ucode.OpApply)
	case *Record:
		return in.invoke(f, r.vals, ucode.OpApply)
	}
	return func(func(Value) bool) {
		in.err(126, x)
		in.compiledError(ucode.OpApply, []Value{f}, -1)
	}
}
