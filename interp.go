package icon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"

	"github.com/goslogan/go-icon/internal/rt"
)

// Config supplies an interpreter's surroundings.
type Config struct {
	Stdin          io.Reader // nil for no input
	Stdout, Stderr io.Writer // nil to discard output

	// Access says what else the program can reach: by default, nothing.
	Access Access
	// Dir is the program's initial current directory. If it is empty, that is
	// the current directory of the process. The program can change only its
	// own.
	Dir string

	// MaxDepth limits the nesting of procedure calls. If it is 0, there is a
	// limit of about two million. Exceeding it is run-time error 301.
	MaxDepth int
}

// Interp is an instance of a program. Its global and static variables keep their
// values from one call to the next.
//
// Only one goroutine can use an Interp, or the values that come from it, at a
// time. A Go function called from Icon may use the Interp that called it.
type Interp struct {
	in  *rt.Interp
	sys *system
}

// New returns a new instance of the program.
func (p *Program) New(cfg Config) (*Interp, error) {
	sys, err := newSystem(cfg.Access, cfg.Dir)
	if err != nil {
		return nil, err
	}
	in := &Interp{sys: sys}
	c := rt.Config{
		Stdin:    cfg.Stdin,
		Stdout:   cfg.Stdout,
		Stderr:   cfg.Stderr,
		Name:     p.name,
		Hosted:   true,
		System:   sys,
		MaxDepth: cfg.MaxDepth,
		Funcs:    map[string]rt.Function{},
		GenFuncs: map[string]rt.GenFunction{},
	}
	for name, f := range p.funcs {
		c.Funcs[name] = in.function(f)
	}
	for name, f := range p.genFuncs {
		c.GenFuncs[name] = in.genFunction(f)
	}
	if in.in, err = rt.New(p.prog, c); err != nil {
		sys.close()
		return nil, err
	}
	return in, nil
}

// Close closes any files that the program left open.
func (in *Interp) Close() error {
	in.in.Close()
	in.sys.close()
	return nil
}

// Main calls the main procedure with a list of the arguments. Icon's exit and
// stop functions end the call with an [*ExitError].
func (in *Interp) Main(ctx context.Context, args ...string) error {
	t, err := in.in.StartMain(args)
	if err == nil {
		_, _, err = t.Next(ctx)
	}
	return convertError(err)
}

// Call calls a procedure, function, or record constructor, and returns its first
// result. If it fails, which isn't an error in Icon, then ok is false. The
// arguments are converted as by [Interp.Value].
//
// Call returns an [*Error] if there is a run-time error, an [*ExitError] if the
// program calls exit or stop, or the context's error if that is done first. The
// interpreter can still be used afterwards.
func (in *Interp) Call(ctx context.Context, proc string, args ...any) (v Value, ok bool, err error) {
	t, err := in.start(proc, args)
	if err != nil {
		return Value{}, false, err
	}
	r, ok, err := t.Next(ctx)
	return Value{r}, ok, convertError(err)
}

// Generate calls a procedure and iterates over all of its results, asking for
// each only when it is needed. If there is an error, it comes last, with a null
// value. Other calls can be made between results.
func (in *Interp) Generate(ctx context.Context, proc string, args ...any) iter.Seq2[Value, error] {
	return func(yield func(Value, error) bool) {
		t, err := in.start(proc, args)
		if err != nil {
			yield(Value{}, err)
			return
		}
		for {
			v, ok, err := t.Next(ctx)
			if err != nil {
				yield(Value{}, convertError(err))
				return
			}
			if !ok || !yield(Value{v}, nil) {
				return
			}
		}
	}
}

func (in *Interp) start(proc string, args []any) (*rt.Thread, error) {
	p, ok := in.in.Lookup(proc, len(args))
	if !ok {
		return nil, fmt.Errorf("icon: no procedure %q", proc)
	}
	vals := make([]rt.Value, len(args))
	for i, a := range args {
		v, err := in.Value(a)
		if err != nil {
			return nil, fmt.Errorf("icon: argument %d of %s: %w", i+1, proc, err)
		}
		vals[i] = v.v
	}
	return in.in.Start(p, vals), nil
}

// Global returns the value of a global variable. ok is false if there isn't one
// with that name. Procedures are the initial values of global variables.
func (in *Interp) Global(name string) (v Value, ok bool) {
	if g := in.in.Global(name); g != nil {
		return Value{*g}, true
	}
	return Value{}, false
}

// SetGlobal assigns to a global variable.
func (in *Interp) SetGlobal(name string, v any) error {
	x, err := in.Value(v)
	if err != nil {
		return err
	}
	g := in.in.Global(name)
	if g == nil {
		return fmt.Errorf("icon: no global variable %q", name)
	}
	*g = x.v
	return nil
}

// Error is an Icon run-time error.
type Error struct {
	Number   int // as listed in the Icon book
	Message  string
	Value    Value // the offending value
	HasValue bool  // whether there is one
	File     string
	Line     int    // 0 if it isn't in Icon code
	Trace    string // the procedure calls that led to it, one to a line

	err error
}

// Error describes the error, without the traceback.
func (e *Error) Error() string {
	s := "icon: "
	if e.Line > 0 {
		s = fmt.Sprintf("%s:%d: ", e.File, e.Line)
	}
	s += fmt.Sprintf("run-time error %d: %s", e.Number, e.Message)
	if e.HasValue {
		s += "; offending value: " + e.Value.String()
	}
	return s
}

// Unwrap returns the error that a Go function reported, if that was the cause.
func (e *Error) Unwrap() error { return e.err }

// ExitError says that the program called exit or stop.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("icon: exit status %d", e.Code) }

// convertError converts the errors of package rt.
func convertError(err error) error {
	switch e := err.(type) {
	case *rt.RunError:
		file := e.File
		if e.Line == 0 {
			file = ""
		}
		return &Error{e.Num, e.Text, Value{e.Val}, e.HasVal, file, e.Line, e.Traceback, e.Cause}
	case *rt.ExitError:
		return &ExitError{e.Code}
	}
	return err
}

// Func is a Go function that Icon code can call. It gets exactly the arguments in
// the call, however many there are. To fail, in Icon's sense, it returns
// [ErrFail]. An [*ExitError] ends the program. Any other error is run-time error
// 217, which the caller of the program can get with [errors.As] or [errors.Is].
type Func func(c *Call, args []Value) (Value, error)

// GenFunc is a Go generator that Icon code can call. The function that it returns
// is called for each result until it returns ErrFail, or for as long as the
// program wants more. There is no notice that it doesn't.
type GenFunc func(c *Call, args []Value) (next func() (Value, error), err error)

// ErrFail is what a Go function returns to fail.
var ErrFail = errors.New("icon: failure")

// Call is a call of a Go function from Icon.
type Call struct{ in *Interp }

// Interp returns the interpreter, which the function can use to call Icon code.
func (c *Call) Interp() *Interp { return c.in }

// Context returns the context that was given to the call of the program.
func (c *Call) Context() context.Context { return c.in.in.Context() }

func functionError(err error) error {
	var exit *ExitError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrFail):
		return rt.ErrFail
	case errors.As(err, &exit):
		return &rt.ExitError{Code: exit.Code}
	}
	return err
}

func (in *Interp) function(f Func) rt.Function {
	c := &Call{in}
	return func(a []rt.Value) (rt.Value, error) {
		v, err := f(c, wrap(a))
		return v.v, functionError(err)
	}
}

func (in *Interp) genFunction(f GenFunc) rt.GenFunction {
	c := &Call{in}
	return func(a []rt.Value) (func() (rt.Value, error), error) {
		next, err := f(c, wrap(a))
		if err != nil {
			return nil, functionError(err)
		}
		if next == nil {
			return nil, rt.ErrFail
		}
		return func() (rt.Value, error) {
			v, err := next()
			return v.v, functionError(err)
		}, nil
	}
}

func wrap(a []rt.Value) []Value {
	vals := make([]Value, len(a))
	for i, v := range a {
		vals[i] = Value{v}
	}
	return vals
}
