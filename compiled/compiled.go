// Package compiled is the runtime support for the Go programs that icon2go
// writes. It isn't meant for other programs, and changes with icon2go: a program
// should use the version that it was written by. To use Icon from Go, see
// package icon.
package compiled

import (
	"fmt"
	"math"
	"os"
	"strconv"

	"github.com/goslogan/go-icon/internal/rt"
)

type (
	// Interp holds the state of the program. Its methods are the operations of
	// Icon.
	Interp = rt.Interp
	// Value is an Icon value, or a reference to a variable.
	Value = rt.Value
	// Proc is a procedure, function, or record constructor.
	Proc = rt.Proc
	// Results is a sequence of results.
	Results = rt.Results
	// Program describes a program.
	Program = rt.GoProgram
	// Global is a global variable.
	Global = rt.GoGlobal
	// Lines says which lines of an Icon procedure its code comes from.
	Lines = rt.GoLines
)

// Null is the null value.
var Null Value

// Inf stands for a real literal that is too large.
var Inf = rt.Real(math.Inf(1))

// Comparison operators for Interp.Compare.
const (
	NumEq = rt.NumEq
	NumNe = rt.NumNe
	NumLt = rt.NumLt
	NumLe = rt.NumLe
	NumGt = rt.NumGt
	NumGe = rt.NumGe
	StrEq = rt.StrEq
	StrNe = rt.StrNe
	StrLt = rt.StrLt
	StrLe = rt.StrLe
	StrGt = rt.StrGt
	StrGe = rt.StrGe
)

// Int returns an integer.
func Int(i int64) Value { return rt.Int(i) }

// Real returns a real number.
func Real(f float64) Value { return rt.Real(f) }

// Str returns a string.
func Str(s string) Value { return rt.Str(s) }

// Cset returns the set of the characters in s.
func Cset(s string) Value { return rt.CsetOf(s) }

// Ref returns a reference to a variable.
func Ref(p *Value) Value { return rt.Ref(p) }

// KeywordVar returns a reference to a keyword that is a variable.
func KeywordVar(name string) Value { return rt.KeywordRef(name) }

// KeywordConst returns the value of a keyword that never changes.
func KeywordConst(name string) Value { return rt.KeywordRef(name) }

// Fail is what a procedure that fails returns.
func Fail() (Value, bool) { return Value{}, false }

// Procedure returns a procedure. nparam is negative if the last parameter takes
// a variable number of arguments.
func Procedure(name string, nparam int, f rt.GoProc) *Proc { return rt.NewGoProc(name, nparam, f) }

// Generator is like Procedure for a procedure that can suspend.
func Generator(name string, nparam int, f rt.GoGenerator) *Proc {
	return rt.NewGoGenerator(name, nparam, f)
}

// Record returns a record constructor.
func Record(name string, fields []string, ids []int) *Proc { return rt.NewGoRecord(name, fields, ids) }

// Builtin returns a built-in function.
func Builtin(name string) *Proc { return rt.Builtin(name) }

// LinesOf says where the code of a procedure came from. f is the Go function, name
// and file are the Icon procedure and its source file, and lines has the lines.
func LinesOf(f any, name, file, lines string) Lines {
	return Lines{Func: f, Name: name, File: file, Lines: lines}
}

// Main runs a program with the arguments and standard files of the process, and
// returns its exit status.
func Main(p *Program) int {
	// If the program doesn't use &trace, this has no effect.
	trace, _ := strconv.ParseInt(os.Getenv("TRACE"), 10, 64)
	status, err := rt.RunGo(p, rt.Config{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Name:   os.Args[0],
		Trace:  trace,
	}, os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", os.Args[0], err)
		return 1
	}
	return status
}
