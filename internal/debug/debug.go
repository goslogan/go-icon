// Package debug is the interactive debugger of iconx.
package debug

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/goslogan/go-icon/internal/rt"
	"github.com/goslogan/go-icon/internal/trans"
	"github.com/goslogan/go-icon/internal/ucode"
)

const helpText = `Commands, which can be shortened to the part before the bracket:
  s[tep]              go to the next line, even if it is in another procedure
  n[ext]              go to the next line of this procedure, or of its caller
  o[ut]               go on until this procedure returns
  c[ontinue]          go on until a breakpoint
  b[reak] WHERE       stop at a line, FILE:LINE, or procedure
  b[reak] WHERE if E  stop there if the expression E succeeds
  b[reak]             list the breakpoints
  d[elete] [N]        delete breakpoint N, or all of them
  p[rint] E           show the first result of an Icon expression
  e[very] E           show all of its results
  v[ariables]         show the variables of this procedure
  g[lobals]           show the global variables
  w[here]             show the calls in progress
  u[p], do[wn]        look at the caller, or back at what it called
  l[ist] [LINE]       show the source
  h[elp]              show this
  q[uit]              end the program
An empty line repeats step, next, or list. Expressions can use and change the
program's variables, and call its procedures: print x := f(3)
`

// commands has the names of the commands. A prefix stands for the first one that
// it matches.
var commands = []string{
	"step", "next", "out", "continue", "break", "delete", "print", "every",
	"variables", "globals", "where", "up", "down", "list", "help", "quit",
}

// maxResults is the most results that the every command shows.
const maxResults = 100

type breakpoint struct {
	id   int
	at   rt.Pos
	cond string
}

// maxCalls is about how many calls the where command shows.
const maxCalls = 50

// Session is one use of the debugger.
type Session struct {
	*rt.Debugger

	in     *bufio.Reader
	out    io.Writer
	search []string            // directories that can have source files
	source map[string][]string // the lines of files, or nil if they weren't found

	breaks  []*breakpoint
	lastID  int
	hit     *breakpoint
	frames  []rt.Frame // while the program is stopped
	current int        // index of the frame that is being looked at
	shown   string     // procedure and file at the last stop
	listed  int        // the last line that list showed
	repeat  string     // the command that an empty line repeats
	failed  bool
}

// New returns a session that reads commands from in and writes to out. search
// lists directories to look for source files in.
func New(in io.Reader, out io.Writer, search []string) *Session {
	s := &Session{out: out, search: search, source: map[string][]string{}}
	// Don't read ahead: the program can be reading from the same place.
	s.in = bufio.NewReaderSize(oneByte{in}, 16)
	s.Debugger = &rt.Debugger{Stopped: s.stopped, Hit: s.isHit}
	return s
}

type oneByte struct{ r io.Reader }

func (o oneByte) Read(b []byte) (int, error) { return o.r.Read(b[:min(len(b), 1)]) }

func (s *Session) printf(format string, args ...any) { fmt.Fprintf(s.out, format, args...) }

// isHit decides whether a breakpoint stops the program.
func (s *Session) isHit(at rt.Pos) bool {
	for _, b := range s.breaks {
		if b.at != at {
			continue
		}
		if b.cond != "" {
			ok := false
			err := s.eval(b.cond, s.Frames()[0], func(rt.Value) bool {
				ok = true
				return false
			})
			if err != nil {
				s.printf("The condition of breakpoint %d has an error: %v\n", b.id, err)
			} else if !ok {
				continue
			}
		}
		s.hit = b
		return true
	}
	return false
}

// stopped reads and obeys commands until one of them lets the program go on.
func (s *Session) stopped(why rt.Reason) {
	s.frames, s.current, s.failed = s.Frames(), 0, why == rt.Failed
	f := s.frames[0]
	where := fmt.Sprintf("%s in %s, co-expression %d", f.Proc, f.File, f.Coexpr)
	switch why {
	case rt.AtBreak:
		s.printf("Breakpoint %d, in ", s.hit.id)
	case rt.Interrupted:
		s.printf("Interrupted in ")
	case rt.Failed:
		s.printf("The program can't go on, but you can look at it. It is in ")
	}
	if why != rt.Stepped || where != s.shown {
		s.printf("%s\n", s.describe(f))
	}
	s.shown = where
	s.showLine(f)

	for {
		s.printf("(icon) ")
		line, err := s.in.ReadString('\n')
		if err != nil && line == "" {
			s.printf("\n")
			s.Exit(1)
		}
		line = strings.TrimSpace(line)
		if line == "" {
			line = s.repeat
		}
		if line != "" && s.obey(line) {
			return
		}
	}
}

// obey executes a command, and reports whether the program is to go on.
func (s *Session) obey(line string) bool {
	name, arg := line, ""
	if i := strings.IndexFunc(line, func(r rune) bool { return r < 'a' || r > 'z' }); i >= 0 {
		name, arg = line[:i], strings.TrimSpace(line[i:])
	}
	s.repeat = ""
	i := slices.IndexFunc(commands, func(c string) bool { return strings.HasPrefix(c, name) })
	if name == "" || i < 0 {
		s.printf("There is no command %q. Type help for a list, or print and an expression.\n", line)
		return false
	}
	name = commands[i]
	switch name {
	case "step", "next", "out", "continue":
		if s.failed {
			s.printf("The program can't go on after an error. Type quit to end it.\n")
			return false
		}
	}
	switch name {
	case "step":
		s.repeat = name
		s.Step()
		return true
	case "next":
		s.repeat = name
		s.Next()
		return true
	case "out":
		s.Out()
		return true
	case "continue":
		s.Continue()
		return true
	case "break":
		if arg == "" {
			s.listBreaks()
		} else if err := s.addBreak(arg); err != nil {
			s.printf("%v\n", err)
		}
	case "delete":
		s.deleteBreak(arg)
	case "print", "every":
		s.print(arg, name == "every")
	case "variables":
		vars, _ := s.Variables(s.frames[s.current])
		s.showVariables(vars)
	case "globals":
		s.showVariables(s.Globals())
	case "where":
		for i, f := range s.frames {
			mark := " "
			if i == s.current {
				mark = ">"
			}
			s.printf("%s %s\n", mark, s.describe(f))
			if n := len(s.frames) - 1 - i; i >= s.current && i >= maxCalls && n > 0 {
				s.printf("  and %d more\n", n)
				break
			}
		}
	case "up":
		s.move(1)
	case "down":
		s.move(-1)
	case "list":
		s.list(arg)
		s.repeat = name
	case "help":
		s.printf("%s", helpText)
	case "quit":
		s.Exit(1)
	}
	return false
}

func (s *Session) move(n int) {
	if i := s.current + n; i < 0 {
		s.printf("This is the innermost call.\n")
	} else if i >= len(s.frames) {
		s.printf("This is the outermost call.\n")
	} else {
		s.current = i
		s.printf("%s\n", s.describe(s.frames[i]))
		s.showLine(s.frames[i])
	}
}

// describe says what a call is, and where it has got to.
func (s *Session) describe(f rt.Frame) string {
	vars, nargs := s.Variables(f)
	var args []string
	for _, v := range vars[:nargs] {
		args = append(args, v.Name+" = "+shorten(v.Describe(), 40))
	}
	d := fmt.Sprintf("%s(%s) at %s:%d", f.Proc, strings.Join(args, ", "), f.File, f.Line)
	if f.Coexpr != 1 {
		d += fmt.Sprintf(" in co-expression_%d", f.Coexpr)
	}
	return d
}

func shorten(s string, n int) string {
	if len(s) > n {
		return s[:n-3] + "..."
	}
	return s
}

func (s *Session) showVariables(vars []rt.Variable) {
	if len(vars) == 0 {
		s.printf("There are none.\n")
	}
	for _, v := range vars {
		s.printf("%s = %s\n", v.Name, v.Describe())
	}
}

// Source code.

// lines returns the lines of a source file, or nil.
func (s *Session) lines(file string) []string {
	lines, ok := s.source[file]
	if ok {
		return lines
	}
	names := []string{file}
	for _, d := range s.search {
		names = append(names, filepath.Join(d, file), filepath.Join(d, filepath.Base(file)))
	}
	for _, name := range names {
		if b, err := os.ReadFile(name); err == nil {
			lines = strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n"), "\n")
			break
		}
	}
	s.source[file] = lines
	return lines
}

func (s *Session) showLine(f rt.Frame) {
	s.listed = 0
	lines := s.lines(f.File)
	if f.Line < 1 || f.Line > len(lines) {
		s.printf("%s:%d (the source isn't available)\n", f.File, f.Line)
		return
	}
	s.printf("%d\t%s\n", f.Line, lines[f.Line-1])
}

func (s *Session) list(arg string) {
	const around, count = 5, 11
	f := s.frames[s.current]
	from := s.listed + 1
	if arg != "" {
		n, err := strconv.Atoi(arg)
		if err != nil {
			s.printf("%q isn't a line number.\n", arg)
			return
		}
		from = n - around
	} else if s.listed == 0 {
		from = f.Line - around
	}
	from = max(from, 1)
	lines := s.lines(f.File)
	if lines == nil {
		s.printf("The source of %s isn't available.\n", f.File)
		return
	}
	if from > len(lines) {
		s.printf("%s has only %d lines.\n", f.File, len(lines))
		return
	}
	s.listed = min(from+count-1, len(lines))
	for n := from; n <= s.listed; n++ {
		mark := " "
		if n == f.Line {
			mark = ">"
		}
		s.printf("%s%d\t%s\n", mark, n, lines[n-1])
	}
}

// Breakpoints.

func (s *Session) listBreaks() {
	if len(s.breaks) == 0 {
		s.printf("There are no breakpoints.\n")
	}
	for _, b := range s.breaks {
		s.printf("%s\n", s.breakText(b))
	}
}

func (s *Session) breakText(b *breakpoint) string {
	t := fmt.Sprintf("Breakpoint %d at %s:%d", b.id, s.Files()[b.at.File], b.at.Line)
	if b.cond != "" {
		t += " if " + b.cond
	}
	return t
}

func (s *Session) addBreak(arg string) error {
	place, cond := arg, ""
	if i := strings.IndexAny(arg, " \t"); i >= 0 {
		rest := strings.TrimSpace(arg[i:])
		c, ok := strings.CutPrefix(rest, "if")
		if c = strings.TrimSpace(c); !ok || c == "" {
			return errors.New("After the place, there can only be \"if\" and an expression.")
		}
		place, cond = arg[:i], c
	}
	at, err := s.find(place)
	if err != nil {
		return err
	}
	if cond != "" {
		if _, err := s.compile(cond); err != nil {
			return err
		}
	}
	s.lastID++
	b := &breakpoint{s.lastID, at, cond}
	s.breaks = append(s.breaks, b)
	s.Breaks[at] = true
	s.printf("%s\n", s.breakText(b))
	return nil
}

// find returns the position that LINE, FILE:LINE, or a procedure's name means.
func (s *Session) find(place string) (rt.Pos, error) {
	if at, ok := s.Proc(place); ok {
		return at, nil
	}
	file, number := s.frames[s.current].File, place
	if i := strings.LastIndexByte(place, ':'); i >= 0 {
		file, number = place[:i], place[i+1:]
	}
	line, err := strconv.Atoi(number)
	if err != nil {
		return rt.Pos{}, fmt.Errorf("There is no procedure or line %q.", place)
	}
	for _, same := range []func(name string) bool{
		func(name string) bool { return name == file },
		func(name string) bool { return filepath.Base(name) == file },
		func(name string) bool { return strings.TrimSuffix(filepath.Base(name), ".icn") == file },
	} {
		if i := slices.IndexFunc(s.Files(), same); i >= 0 {
			at, ok := s.LineAt(rt.Pos{File: i, Line: line})
			if !ok {
				return at, fmt.Errorf("There is no code at or after line %d of %s.", line, s.Files()[i])
			}
			return at, nil
		}
	}
	return rt.Pos{}, fmt.Errorf("The program has no source file %q.", file)
}

func (s *Session) deleteBreak(arg string) {
	if arg == "" {
		s.breaks = nil
		clear(s.Breaks)
		s.printf("There are no breakpoints now.\n")
		return
	}
	id, _ := strconv.Atoi(arg)
	i := slices.IndexFunc(s.breaks, func(b *breakpoint) bool { return b.id == id })
	if i < 0 {
		s.printf("There is no breakpoint %s.\n", arg)
		return
	}
	at := s.breaks[i].at
	s.breaks = slices.Delete(s.breaks, i, i+1)
	if !slices.ContainsFunc(s.breaks, func(b *breakpoint) bool { return b.at == at }) {
		delete(s.Breaks, at)
	}
}

// Expressions.

func (s *Session) print(expr string, all bool) {
	if expr == "" {
		s.printf("What is the expression?\n")
		return
	}
	n := 0
	err := s.eval(expr, s.frames[s.current], func(v rt.Value) bool {
		n++
		s.printf("%s\n", v.Describe())
		if all && n == maxResults {
			s.printf("There may be more.\n")
		}
		return all && n < maxResults
	})
	if err != nil {
		s.printf("%v\n", err)
	} else if n == 0 {
		s.printf("It failed.\n")
	}
}

// evalName is the name of the procedure that an expression is compiled as.
const evalName = "debug_expression"

func (s *Session) eval(expr string, f rt.Frame, each func(rt.Value) bool) error {
	prog, err := s.compile(expr)
	if err != nil {
		return err
	}
	err = s.Eval(prog, evalName, f, each)
	var e *rt.RunError
	if errors.As(err, &e) {
		text := fmt.Sprintf("Error %d: %s", e.Num, e.Text)
		if e.HasVal {
			text += "; offending value: " + e.Val.Image()
		}
		return errors.New(text)
	}
	return err
}

// compile compiles an expression. It is linked with nothing but a record that
// has all of the program's fields, so that their names mean something.
func (s *Session) compile(expr string) (*ucode.Program, error) {
	var b strings.Builder
	if fields := s.Fields(); len(fields) > 0 {
		fmt.Fprintf(&b, "record debug_fields(%s)\n", strings.Join(fields, ","))
	}
	fmt.Fprintf(&b, "procedure %s(); suspend {%s}; end\n", evalName, expr)
	var first string
	u, n := trans.Translate("expression", strings.NewReader(b.String()), &trans.Options{
		Defines: trans.DefaultDefines,
		Silent:  true,
		Stderr:  io.Discard,
		Open:    func(string) (io.ReadCloser, error) { return nil, os.ErrNotExist },
		Report: func(_ string, _ int, msg string) {
			if first == "" {
				first = msg
			}
		},
	})
	if n > 0 {
		return nil, fmt.Errorf("That isn't an Icon expression: %s", first)
	}
	const name = "\x00expression"
	return ucode.Link([]string{name}, ucode.Options{
		Open:      func(string) (io.ReadCloser, error) { return nil, os.ErrNotExist },
		IsBuiltin: rt.IsBuiltin,
		Files:     map[string][]byte{name + ".u1": u.U1, name + ".u2": u.U2},
		KeepAll:   true,
	})
}
