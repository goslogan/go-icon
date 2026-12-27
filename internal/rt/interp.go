package rt

import (
	"context"
	"fmt"
	"io"
	"maps"
	"math/big"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/goslogan/go-icon/internal/ucode"
)

// Config supplies an interpreter's surroundings.
type Config struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Name   string // initial value of &progname
	Trace  int64  // initial value of &trace

	// Profile receives a profile when the program ends, if the program was
	// linked for profiling.
	Profile io.Writer

	// Debug, if not nil, controls the program.
	Debug *Debugger

	// These are for programs that are part of another one.

	// Hosted makes run-time errors end the call from Go with a *RunError,
	// instead of printing a message, and lets calls be interrupted.
	Hosted   bool
	Funcs    map[string]Function
	GenFuncs map[string]GenFunction
	System   System // nil for full access
	MaxDepth int    // limit on the nesting of procedures, or 0
}

// Interp is one running Icon program.
type Interp struct {
	globals     []Value
	globalNames []string
	statics     []Value
	fieldNames  []string
	builtins    map[string]*Proc

	cur, main *Coexpr
	frames    [maxPooled][]*frame // free frames by number of variables

	// Keywords.
	subject     Value
	pos         int64
	random      int64
	trace       int64
	dump        int64
	errorKw     int64
	progname    Value
	events      [3]Value
	level       int64
	start       time.Time
	errNum      int
	errText     string
	errValue    Value
	haveErrVal  bool
	allocated   int64    // storage used for big integers
	collections [4]int64 // calls of collect: all, then by region

	// The pending error, set by err before an operation returns sigError.
	pend struct {
		num  int
		val  Value
		have bool

		cause error // from a Go function
	}
	gen      generator // set when an operation returns sigSuspend
	applyArg Value     // the list being applied, for error reports

	listSer, setSer, tableSer, coexprSer int64

	input, output, errout *File
	files                 map[*File]bool // open files, closed at exit
	strs                  stringSpace
	sys                   System
	maxLevel              int64

	// These are used by calls from Go; see host.go.
	hosted  bool
	stubs   map[int]*Proc
	nested  int             // how many calls are in progress
	host    *Coexpr         // that the innermost call began with
	ctx     context.Context // of the innermost call
	stop    atomic.Bool     // set when ctx may be done
	result  Value
	yielded bool             // there is a result
	capture *strings.Builder // where diag writes, if not nil

	debug *Debugger // nil if not debugging

	// These are for programs that are compiled to Go; see compiled.go.
	compiled   bool
	globalVars []*Value // instead of globals
	args       []Value  // of the calls in progress
	opArgs     [3]Value // of the operator in progress
	resumed    transfer // to the co-expression that is being resumed
	abandoned  abandonedList
	unwind     *unwinding // not nil if there has been an error
	unchecked  bool       // an operation has failed because of &error; see Check
	at         position   // when tracing
	returning  bool       // when tracing, the result is a procedure's last
	frame      *goFrame   // of the current procedure, if goFrames
	goErrorKw  bool       // see GoProgram
	goFrames   bool
	goLines    []GoLines

	prof      *profile // nil if not profiling
	profOut   io.Writer
	profLines []ucode.SourceLine
}

// procSource maps code positions to source positions.
type procSource struct {
	names []string // arguments, locals, then statics
	lines []ucode.LineEntry
	files []ucode.FileEntry
}

// find returns the source position in effect at pc.
func (s *procSource) find(pc int) (file string, line int) {
	file = "?"
	if s == nil || pc < 0 {
		return
	}
	for _, f := range s.files {
		if f.PC > pc {
			break
		}
		file = f.Name
	}
	lo, hi := 0, len(s.lines)
	for lo < hi {
		mid := (lo + hi) / 2
		if s.lines[mid].PC <= pc {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo > 0 {
		line = s.lines[lo-1].Line
	}
	return
}

// New loads a program.
func New(p *ucode.Program, cfg Config) (*Interp, error) {
	in := &Interp{
		start:    time.Now(),
		subject:  Str(""),
		pos:      1,
		trace:    cfg.Trace,
		progname: Str(cfg.Name),
		builtins: builtins,
		files:    map[*File]bool{},
		sys:      cfg.System,
		hosted:   cfg.Hosted,
		maxLevel: maxLevel,
	}
	if in.sys == nil {
		in.sys = osSystem{}
	}
	if cfg.MaxDepth > 0 {
		in.maxLevel = min(int64(cfg.MaxDepth), maxLevel)
	}
	if len(cfg.Funcs)+len(cfg.GenFuncs) > 0 {
		in.builtins = maps.Clone(builtins)
		for name, f := range cfg.Funcs {
			in.builtins[name] = f.proc(name)
		}
		for name, f := range cfg.GenFuncs {
			in.builtins[name] = f.proc(name)
		}
	}
	// Until something is called, there is nothing in &main to activate.
	in.coexprSer = 1
	in.main = &Coexpr{id: 1, size: 1, busy: true}
	in.cur = in.main
	if p.Trace && in.trace == 0 {
		in.trace = -1
	}
	in.input = newInput("&input", cfg.Stdin)
	// Both may lead to the same place, so they share a lock.
	mu := new(sync.Mutex)
	in.output = newOutput("&output", cfg.Stdout, mu)
	in.errout = newOutput("&errout", cfg.Stderr, mu)

	if cfg.Profile != nil && len(p.ProfileLines) > 0 {
		in.profOut, in.profLines = cfg.Profile, p.ProfileLines
	}

	records := make([]*Proc, len(p.Records))
	for i, r := range p.Records {
		c := &Proc{name: r.Name, nparam: len(r.Fields), kind: kindRecord, fields: r.Fields}
		c.fieldAt = make([]int32, len(p.Fields))
		for j := range c.fieldAt {
			c.fieldAt[j] = -1
		}
		for j, id := range r.FieldIDs {
			c.fieldAt[id] = int32(j)
		}
		c.fn = makeRecord(c)
		records[i] = c
	}
	in.statics = make([]Value, p.NStatics)
	in.globals = make([]Value, len(p.Globals))
	procs := make([]*Proc, len(p.Procs))
	for i, up := range p.Procs {
		pr, err := in.loadProc(up, func(pc int) *Value {
			switch c := up.Code[pc]; c.Op {
			case ucode.OpGlobal:
				return &in.globals[c.A]
			case ucode.OpStatic:
				return &in.statics[c.A]
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if cfg.Debug != nil {
			pr.code = slices.Clone(pr.plain) // attach adds to it
		} else {
			pr.optimize(pr.plain, in.hosted)
		}
		procs[i] = pr
	}
	in.fieldNames = p.Fields
	in.globalNames = make([]string, len(p.Globals))
	for i, g := range p.Globals {
		in.globalNames[i] = g.Name
		switch g.Kind {
		case ucode.GlobalProc:
			in.globals[i] = Value{procs[g.Index], 0}
		case ucode.GlobalRecord:
			in.globals[i] = Value{records[g.Index], 0}
		case ucode.GlobalBuiltin:
			in.globals[i] = Value{in.builtins[g.Name], 0}
		}
	}
	if cfg.Debug != nil {
		in.debug = cfg.Debug
		in.debug.attach(in)
	}
	return in, nil
}

// loadProc makes a procedure whose code, in Proc.plain, isn't optimized yet.
// variable returns the global or static variable that an instruction refers to.
func (in *Interp) loadProc(up *ucode.Proc, variable func(pc int) *Value) (*Proc, error) {
	p := &Proc{
		name:    up.Name,
		nparam:  up.NParam,
		kind:    kindProcedure,
		nargs:   up.NArgs(),
		nlocals: len(up.Locals),
		fstatic: up.FirstStatic,
		src: &procSource{
			names: append(append([]string{}, up.Locals...), up.Statics...),
			lines: up.Lines,
			files: up.Files,
		},
	}
	// No instruction pushes more than two values, and loops always cut the
	// stack back, so this is as much stack as one activation can use.
	p.room = 2*len(up.Code) + 16
	p.consts = make([]Value, len(up.Consts))
	for i, c := range up.Consts {
		switch c.Kind {
		case ucode.ConstInt:
			p.consts[i] = Int(c.Int)
		case ucode.ConstReal:
			p.consts[i] = Real(c.Real)
		case ucode.ConstString, ucode.ConstBigInt:
			p.consts[i] = Str(c.Str)
		case ucode.ConstCset:
			p.consts[i] = Value{newCset(c.Str), 0}
		case ucode.ConstKeyword:
			k, ok := keywords[c.Str]
			if !ok {
				return nil, fmt.Errorf("procedure %s: %q: invalid keyword", up.Name, c.Str)
			}
			p.consts[i] = Value{k, 0}
		}
	}
	code := make([]instr, len(up.Code))
	for i, c := range up.Code {
		code[i] = instr{op: c.Op, a: c.A, fail: -1, next: int32(i) + 1}
		switch c.Op {
		case ucode.OpConst, ucode.OpKeywd:
			code[i].p = &p.consts[c.A]
		case ucode.OpGlobal, ucode.OpStatic:
			code[i].p = variable(i)
		}
	}
	p.plain = code
	return p, nil
}

// exitPanic unwinds the Go stack when the program stops.
type exitPanic struct {
	code int
	err  error // if it isn't just an exit
}

func (in *Interp) exit(code int) { panic(exitPanic{code: code}) }

// Run executes the program and returns its exit status.
func (in *Interp) Run(args []string) (status int) {
	return in.finish(func() { in.runMain(args) })
}

// finish runs the program by calling f, tidies up after it, and returns its exit
// status.
func (in *Interp) finish(f func()) (status int) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(exitPanic)
			if !ok {
				panic(r)
			}
			status = e.code
		}
		for f := range in.files {
			f.close()
		}
		in.output.w.Flush()
		in.errout.w.Flush()
		if in.prof != nil {
			in.prof.report(in.profOut)
		}
	}()
	f()
	return 0
}

func (in *Interp) runMain(args []string) {
	if in.profOut != nil {
		in.prof = newProfile(in.profLines)
	}

	c := &Coexpr{id: 1, size: 1}
	c.stk = make([]Value, 1024)
	c.pushActivator(c)
	in.cur, in.main = c, c

	mainProc, ok := in.globals[0].ref.(*Proc)
	if !ok || in.globalNames[0] != "main" {
		in.fatal(117)
	}
	c.stk[0] = in.globals[0]
	c.sp = 1
	nargs := 0
	if mainProc.nparam != 0 {
		vals := make([]Value, len(args))
		for i, a := range args {
			vals[i] = Str(a)
		}
		c.stk[1] = Value{in.newList(vals), 0}
		c.sp = 2
		nargs = 1
	}
	c.marks = append(c.marks, mark{kind: markExpr, pc: pcQuit, efp: -1, gfp: -1})
	c.gfp = -1
	in.run(runMain, nargs)
}

// stringSpace holds strings made by concatenation. Appending to the string
// most recently added to a buffer extends it in place, so building a long
// string a piece at a time takes linear time. Long strings have a buffer to
// themselves, so that making the pieces doesn't get in the way.
type stringSpace struct {
	small, large []byte
}

const (
	strChunk = 4096
	strLarge = strChunk / 4
)

// extend returns x || y if x is the last string in buf and there is room.
func extend(buf *[]byte, x, y string) (string, bool) {
	b := *buf
	start := len(b) - len(x)
	// The bytes after the end of buf belong to no string yet, so writing
	// there disturbs nothing.
	if start < 0 || cap(b)-len(b) < len(y) || addr(b[start:]) != strAddr(x) {
		return "", false
	}
	*buf = append(b, y...)
	return unsafeStr((*buf)[start:]), true
}

// concat returns x || y.
func (sp *stringSpace) concat(x, y string) string {
	if len(y) == 0 {
		return x
	}
	if len(x) == 0 {
		return y
	}
	n := len(x) + len(y)
	if n > strLarge {
		if s, ok := extend(&sp.large, x, y); ok {
			return s
		}
		// Leave room to grow in proportion to the size.
		sp.large = append(append(make([]byte, 0, 2*n), x...), y...)
		return unsafeStr(sp.large)
	}
	if s, ok := extend(&sp.small, x, y); ok {
		return s
	}
	if cap(sp.small)-len(sp.small) < n {
		sp.small = make([]byte, 0, strChunk)
	}
	start := len(sp.small)
	sp.small = append(append(sp.small, x...), y...)
	return unsafeStr(sp.small[start:])
}

// frame is the activation record of an Icon procedure.
type frame struct {
	proc *Proc
	vars []Value // arguments, then locals

	base     int // stack index of the procedure value; the result goes here
	ret      int // return address in the caller
	caller   *frame
	callSite *procSource // the caller's source
	efp, gfp int32       // the caller's
	scan     *scanEnv
	line     int32 // that the debugger last saw it at
}

const maxPooled = 16

func (in *Interp) newFrame(p *Proc) *frame {
	n := p.nlocals
	if n < maxPooled {
		if pool := in.frames[n]; len(pool) > 0 {
			f := pool[len(pool)-1]
			in.frames[n] = pool[:len(pool)-1]
			return f
		}
	}
	return &frame{vars: make([]Value, n)}
}

// freeFrame recycles the frame of a procedure that has returned or failed.
// Nothing can refer to its variables by then: references to them are
// dereferenced on return, and suspended generators have been discarded.
func (in *Interp) freeFrame(f *frame) {
	n := len(f.vars)
	if n < maxPooled && len(in.frames[n]) < 64 {
		clear(f.vars)
		f.scan, f.caller, f.callSite, f.line = nil, nil, nil, 0
		in.frames[n] = append(in.frames[n], f)
	}
}

// owns reports whether v refers to one of the frame's variables, or to part
// of a string in one.
func (f *frame) owns(v Value) bool {
	if s, ok := v.ref.(*subsRef); ok {
		v = s.v
	}
	p, ok := v.ref.(*Value)
	return ok && within(p, f.vars)
}

// signal is the outcome of an operation.
type signal uint8

const (
	sigReturn  signal = iota // produced a result
	sigFail                  // failed
	sigSuspend               // produced a result; in.gen can be resumed for more
	sigError                 // run-time error, described by in.pend
)

// generator is a suspended built-in operation.
type generator interface {
	// resume produces the next result. It returns sigReturn or sigSuspend with
	// a result, and in either case is resumed again; or sigFail when finished.
	resume(in *Interp) (Value, signal)
}

func (in *Interp) suspend(v Value, g generator) (Value, signal) {
	in.gen = g
	return v, sigSuspend
}

// err reports a run-time error with an offending value.
func (in *Interp) err(num int, v Value) (Value, signal) {
	in.pend.num, in.pend.val, in.pend.have, in.pend.cause = num, v, true, nil
	return Null, sigError
}

// errn reports a run-time error with no offending value.
func (in *Interp) errn(num int) (Value, signal) {
	in.pend.num, in.pend.val, in.pend.have, in.pend.cause = num, Null, false, nil
	return Null, sigError
}

func fail() (Value, signal) { return Null, sigFail }

func ret(v Value) (Value, signal) { return v, sigReturn }

// bigResult returns an integer that may need more than 64 bits. If it does, it
// is counted in &allocated, which is how programs tell big integers apart.
func (in *Interp) bigResult(b *big.Int) (Value, signal) {
	v := bigInt(b)
	if !v.isInt() {
		in.allocated += int64(len(b.Bits())*8 + 24)
	}
	return v, sigReturn
}

// diag writes diagnostics, keeping them in order with standard output.
func (in *Interp) diag(format string, args ...any) {
	if in.capture != nil {
		fmt.Fprintf(in.capture, format, args...)
		return
	}
	fmt.Fprintf(in.errout.w, format, args...)
	in.errout.w.Flush()
}
