package rt

import (
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/goslogan/go-icon/internal/ucode"
)

// This file reports errors in compiled programs, and traces them.
//
// While a program is running it doesn't keep track of where it is, because that
// would make it slower. Go knows what functions are active and which lines they
// have reached, and a table made by icon2go says which lines of the Icon program
// those come from. The arguments of the procedures are collected by functions
// that they defer, as the panic that ends the program passes through them.
//
// Tracing, and the functions that look at variables, do need to keep track. The
// code for that is only in programs that could use it.

// GoLines says where the code of a procedure came from.
type GoLines struct {
	Func any    // the Go function
	Name string // the Icon procedure
	File string // its source file

	// Lines has items separated by spaces. "3:12" means that the code from 3
	// lines after the start of the function comes from line 12, and "3:a.icn:12"
	// that the file changes too.
	Lines string
}

// goFunction is a function that GoLines describes.
type goFunction struct {
	name   string // of the Go function
	proc   string
	file   string // that has the Go function
	start  int
	source string
	lines  string
}

// position is a place in an Icon program.
type position struct {
	proc, file string
	line       int
}

// find returns the position of a Go line that is n lines into the function.
func (f *goFunction) find(n int) position {
	p := position{f.proc, f.source, 0}
	for item := range strings.FieldsSeq(f.lines) {
		from, to, _ := strings.Cut(item, ":")
		if at, _ := strconv.Atoi(from); at > n {
			break
		}
		if i := strings.LastIndexByte(to, ':'); i >= 0 {
			p.file, to = to[:i], to[i+1:]
			if s, err := strconv.Unquote(p.file); err == nil {
				p.file = s
			}
		}
		p.line, _ = strconv.Atoi(to)
	}
	return p
}

func goFunctions(lines []GoLines) []goFunction {
	var list []goFunction
	for _, l := range lines {
		v := reflect.ValueOf(l.Func)
		if v.Kind() != reflect.Func {
			continue
		}
		f := runtime.FuncForPC(v.Pointer())
		if f == nil {
			continue
		}
		file, line := f.FileLine(f.Entry())
		list = append(list, goFunction{f.Name(), l.Name, file, line, l.File, l.Lines})
	}
	slices.SortFunc(list, func(a, b goFunction) int { return a.start - b.start })
	return list
}

// activation is a call of a procedure.
type activation struct {
	position       // that it has reached
	suspended bool // so it isn't one of the callers of the current one
}

// activations returns the procedures that are active according to a Go call
// stack, innermost first.
//
// A procedure that can suspend calls the code that uses its results, so those
// that are suspended are on the stack too, inside whatever called them. Their
// frames are between that of the function that generatorBody passes to the
// procedure, and that of generatorBody itself.
func (in *Interp) activations(pcs []uintptr) []activation {
	const runtimePath = "go-icon/internal/rt.(*Interp)."
	functions := goFunctions(in.goLines)
	var list []activation
	current := activation{}
	depth := 0 // of suspended procedures
	end := func() {
		if depth > 0 {
			depth--
			list = append(list, activation{suspended: true})
			return
		}
		list = append(list, current)
		current = activation{}
	}
	frames := runtime.CallersFrames(pcs)
	for more := len(pcs) > 0; more; {
		var f runtime.Frame
		f, more = frames.Next()
		if _, name, ok := strings.Cut(f.Function, runtimePath); ok {
			switch {
			case name == "generatorBody", name == "coroutine.func1":
				end()
			case strings.HasPrefix(name, "generatorBody.func"):
				depth++
			}
			continue
		}
		i, _ := slices.BinarySearchFunc(functions, f.Line+1, func(g goFunction, line int) int { return g.start - line })
		if i == 0 || functions[i-1].file != f.File {
			continue
		}
		g := &functions[i-1]
		if depth == 0 && current.proc == "" {
			current.position = g.find(f.Line - g.start)
		}
		if f.Function == g.name {
			end()
		}
	}
	return list
}

// callers returns the Go call stack.
func callers(skip int) []uintptr {
	pcs := make([]uintptr, 64)
	for {
		n := runtime.Callers(skip+1, pcs)
		if n < len(pcs) {
			return pcs[:n]
		}
		pcs = make([]uintptr, 4*len(pcs))
	}
}

// unwinding holds a traceback while the arguments are collected.
type unwinding struct {
	active []activation
	begun  int      // the first one that has begun to evaluate its procedure
	args   []string // of each
	origin *Coexpr  // in which the error happened
	last   string   // describes the operation

	reported bool // Args has been called for the current procedure
	done     bool // the rest isn't part of the traceback
}

// compiledError deals with the error in in.pend. It returns only if &error has
// been set to convert errors to failure. vals and field are for describe.
func (in *Interp) compiledError(op ucode.Op, vals []Value, field int) {
	e := &in.pend
	in.errNum, in.errValue, in.haveErrVal = e.num, e.val, e.have
	in.errText = errorText[e.num]
	if in.errorKw != 0 && in.goErrorKw {
		in.errorKw--
		return
	}
	u := &unwinding{active: in.activations(callers(2)), origin: in.cur}
	in.diag("\nRun-time error %d\n", in.errNum)
	for u.begun < len(u.active) && u.active[u.begun].line == 0 {
		u.begun++
	}
	if u.begun < len(u.active) {
		at := u.active[u.begun]
		in.diag("File %s; Line %d\n", at.file, at.line)
	}
	in.diag("%s\n", in.errText)
	if in.haveErrVal {
		in.diag("offending value: %s\n", in.show(in.errValue, 0))
	}
	if op != ucode.OpNone {
		u.last = in.describe(op, vals, field)
	}
	in.unwind = u
	in.exit(1)
}

// Unwinding reports whether an error is ending the program. The code of a procedure
// that can suspend, or of a co-expression, uses it like Leave.
func (in *Interp) Unwinding() bool { return in.unwind != nil }

// Args reports the arguments of a procedure that an error is ending.
func (in *Interp) Args(args ...Value) {
	u := in.unwind
	if u.done {
		return
	}
	u.args = append(u.args, in.showList(args))
	u.reported = true // left takes notice of this if it is called next
}

// left ends a procedure that can suspend, or a co-expression, which don't call Args
// if they have no arguments.
func (u *unwinding) left() {
	if !u.reported && !u.done {
		u.args = append(u.args, "") // it has no arguments
	}
	u.reported = false
}

// finishTraceback prints the traceback once the arguments have been collected.
func (in *Interp) finishTraceback() {
	u := in.unwind
	if u == nil || len(u.active) == 0 || len(in.goLines) == 0 {
		return
	}
	in.diag("Traceback:\n")
	var calls []activation
	var args []string
	for i, a := range u.active {
		if i >= u.begun && !a.suspended && i < len(u.args) {
			calls, args = append(calls, a), append(args, u.args[i])
		}
	}
	var from []activation // where the co-expression's procedure was called from
	if u.origin.compiled.origin != nil {
		from = in.activations(u.origin.compiled.origin)
	}
	for i := len(calls) - 1; i >= 0; i-- {
		in.diag("%s(%s)", calls[i].proc, args[i])
		var call position
		if i+1 < len(calls) {
			call = calls[i+1].position
		} else {
			from = slices.DeleteFunc(from, func(a activation) bool { return a.suspended })
			if len(from) > 1 {
				call = from[1].position
			}
		}
		if call.line > 0 {
			in.diag(" from line %d in %s", call.line, call.file)
		}
		in.diag("\n")
	}
	if u.last != "" && len(calls) > 0 {
		in.diag("%s from line %d in %s\n", u.last, calls[0].line, calls[0].file)
	}
}

// Tracing.

// At says what part of the Icon program is about to be evaluated.
func (in *Interp) At(file string, line int) { in.at.file, in.at.line = file, line }

// TraceEnter reports a call of a procedure. It returns what TraceLeave needs.
func (in *Interp) TraceEnter(proc string, args ...Value) position {
	from := in.at
	if in.trace != 0 {
		in.trace--
		in.traceAt(from.file, from.line)
		in.diag("%s(%s)\n", proc, in.showList(args))
	}
	in.at.proc = proc
	return from
}

// TraceLeave ends what TraceEnter began.
func (in *Interp) TraceLeave(from position) { in.at = from }

func (in *Interp) traceOutcome(proc, what string, v *Value) {
	if in.trace != 0 {
		in.trace--
		in.traceAt(in.at.file, in.at.line)
		if v != nil {
			what += " " + in.show(*v, 0)
		}
		in.diag("%s %s\n", proc, what)
	}
}

// TraceReturn reports the return of a value from the current procedure.
func (in *Interp) TraceReturn(v Value) (Value, bool) {
	in.level--
	in.traceOutcome(in.at.proc, "returned", &v)
	in.level++
	return v, true
}

// TraceLast is TraceReturn for a procedure that can suspend.
func (in *Interp) TraceLast(v Value) (Value, bool) {
	in.returning = true
	return in.TraceReturn(v)
}

// TraceFail reports the failure of the current procedure.
func (in *Interp) TraceFail() (Value, bool) {
	in.level--
	in.traceOutcome(in.at.proc, "failed", nil)
	in.level++
	return Null, false
}

// TraceResults traces a procedure that can suspend.
func (in *Interp) TraceResults(proc string, results Results, args ...Value) Results {
	return func(yield func(Value) bool) {
		from := in.TraceEnter(proc, args...)
		defer func() { in.at = from }()
		for v := range results {
			// The last result has been reported already.
			if in.returning {
				in.returning = false
				in.at = from
				yield(v)
				return
			}
			in.traceOutcome(proc, "suspended", &v)
			inside := in.at
			in.at = from
			if !yield(v) {
				return
			}
			in.traceOutcome(proc, "resumed", nil)
			in.at = inside
		}
	}
}

// Procedures' variables.

// goFrame has the variables of a procedure.
type goFrame struct {
	proc   string
	names  []string // arguments, locals, then statics
	vars   []*Value
	caller *goFrame
}

// Frame makes the variables of a procedure available to display, name, and
// variable. It returns what PopFrame needs.
func (in *Interp) Frame(proc string, names []string, vars ...*Value) *goFrame {
	f := &goFrame{proc, names, vars, in.frame}
	in.frame = f
	return f
}

// PopFrame ends what Frame began.
func (in *Interp) PopFrame(f *goFrame) { in.frame = f.caller }
