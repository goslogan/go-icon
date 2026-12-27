// Package trans translates Icon source code to ucode, which package ucode can
// link. Its output is the same as that of the C translator, icont.
package trans

import (
	"bufio"
	"fmt"
	"io"

	"github.com/goslogan/go-icon/internal/ucode"
)

// DefaultDefines lists the preprocessor symbols that describe this
// implementation of Icon. See src/h/features.h.
var DefaultDefines = []string{
	"_V9", "_UNIX", "_ASCII", "_CO_EXPRESSIONS", "_LARGE_INTEGERS", "_PIPES", "_SYSTEM_FUNCTION",
}

// Options says how to translate a file.
type Options struct {
	Path       []string  // directories to search for $include files
	Defines    []string  // symbols predefined with the value 1
	Undeclared bool      // report undeclared identifiers when linking
	Trace      bool      // turn on procedure tracing
	Silent     bool      // don't list the procedures
	Stderr     io.Writer // for messages

	// Open opens $include files. If it is nil, os.Open does.
	Open func(name string) (io.ReadCloser, error)

	// Report, if not nil, receives the errors instead of Stderr.
	Report func(file string, line int, msg string)
}

// report counts and prints the errors in a file.
type report struct {
	w      io.Writer
	report func(file string, line int, msg string)
	errors int
	noCode bool // there was an error in the current declaration
}

func (r *report) printf(format string, args ...any) { fmt.Fprintf(r.w, format, args...) }

// errorAt reports an error. what is the offending text, if any.
func (r *report) errorAt(file string, line int, what, msg string) {
	if what != "" {
		what = fmt.Sprintf("\"%s\": ", what)
	}
	if r.report != nil {
		r.report(file, line, what+msg)
	} else {
		r.printf("File %s; Line %d # %s%s\n", file, line, what, msg)
	}
	r.errors++
	r.noCode = true
}

// Ucode is a translated file: the contents of a .u1 file, which holds the
// code, and a .u2 file, which holds the global declarations.
type Ucode struct {
	U1, U2 []byte
	Procs  []*Procedure
}

// Procedure is the parse tree of a procedure.
type Procedure struct {
	name string
	tree *node
}

// Translate translates the source code in r. It prints any errors in it, and
// returns how many there were. The result is valid only if there were none.
func Translate(name string, r io.Reader, opt *Options) (Ucode, int) {
	rep := &report{w: opt.Stderr, report: opt.Report}
	g := &generator{report: rep, opt: opt}
	fmt.Fprintf(&g.u2, "version\t%s\n", ucode.Version)
	p := &parser{lexer: newLexer(rep, newPreprocessor(rep, name, r, opt), name), gen: g}
	p.parse()
	return Ucode{g.u1.Bytes(), g.u2.Bytes(), g.procs}, rep.errors
}

// Preprocess writes the preprocessed source code to w, and returns the number
// of errors.
func Preprocess(w io.Writer, name string, r io.Reader, opt *Options) (int, error) {
	rep := &report{w: opt.Stderr, report: opt.Report}
	pp := newPreprocessor(rep, name, r, opt)
	b := bufio.NewWriter(w)
	for c := pp.next(); c != eof; c = pp.next() {
		b.WriteByte(byte(c))
	}
	return rep.errors, b.Flush()
}
