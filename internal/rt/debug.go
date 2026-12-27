package rt

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/goslogan/go-icon/internal/ucode"
)

// This is the part of the debugger that needs to know how the interpreter
// works. Package debug has the part that talks to the user.
//
// A program that is being debugged isn't optimized. In Proc.code, opTrap takes
// the place of the first instruction of each piece of code that comes from a
// different position in the source; Proc.plain still has the original, which is
// executed once the debugger lets the program go on. The trap has the line
// number in a, and the index of the file in b. value is set in the first trap
// of those for a line, so that a loop on one line stops each time around.

// Debugger controls a program that is being debugged. The functions are called
// while the program is stopped, and only then can the methods be used.
type Debugger struct {
	// Stopped is called when the program stops. The program goes on when it
	// returns, as the last call of Step, Next, Out, or Continue says.
	Stopped func(why Reason)
	// Hit is called when the program gets to a place in Breaks, and says
	// whether to stop.
	Hit func(at Pos) bool
	// Breaks has the places to stop at.
	Breaks map[Pos]bool

	in    *Interp
	files []string
	lines [][]int        // those with code, for each file
	procs map[string]Pos // where each procedure starts

	mode      stepMode
	within    map[*frame]bool // where Next and Out can stop
	at        Pos
	busy      bool // evaluating an expression, so don't stop
	interrupt atomic.Bool
}

// Reason says why a program stopped.
type Reason uint8

const (
	Stepped Reason = iota
	AtBreak
	Interrupted
	Failed // a run-time error; the program can't go on
)

type stepMode uint8

const (
	stepInto stepMode = iota
	stepOver
	stepOut
	stepNone
)

// Pos is a line of a source file, which is an index for File.
type Pos struct{ File, Line int }

// attach prepares to debug the program that in has loaded.
func (d *Debugger) attach(in *Interp) {
	d.in = in
	d.procs = map[string]Pos{}
	d.Breaks = map[Pos]bool{}
	for i := range in.globals {
		if p, ok := in.globals[i].ref.(*Proc); ok && p.kind == kindProcedure {
			d.setTraps(p)
		}
	}
	for i := range d.lines {
		slices.Sort(d.lines[i])
		d.lines[i] = slices.Compact(d.lines[i])
	}
}

func (d *Debugger) setTraps(p *Proc) {
	last := Pos{-1, 0}
	for k, e := range p.src.lines {
		if e.PC >= len(p.code) || k+1 < len(p.src.lines) && p.src.lines[k+1].PC == e.PC {
			continue // another one replaces it
		}
		name, line := p.src.find(e.PC)
		if line == 0 {
			continue
		}
		file := slices.Index(d.files, name)
		if file < 0 {
			file = len(d.files)
			d.files, d.lines = append(d.files, name), append(d.lines, nil)
		}
		at := Pos{file, line}
		p.code[e.PC] = instr{op: opTrap, a: int32(line), b: int32(file), value: at != last}
		last = at
		d.lines[file] = append(d.lines[file], line)
		if _, ok := d.procs[p.name]; !ok {
			d.procs[p.name] = at
		}
	}
}

// trap is called for each opTrap.
func (d *Debugger) trap(fr *frame, i *instr) {
	if d.busy {
		return
	}
	at := Pos{int(i.b), int(i.a)}
	if fr.line == 0 {
		delete(d.within, fr) // it was a different call, which has ended
	}
	moved := fr.line != i.a
	fr.line = i.a
	d.at = at

	why := Stepped
	switch {
	case d.interrupt.Swap(false):
		why = Interrupted
	case (moved || i.value) && d.Breaks[at] && d.Hit(at):
		why = AtBreak
	case d.mode == stepInto && moved,
		d.mode == stepOver && moved && d.within[fr],
		d.mode == stepOut && d.within[fr]:
	default:
		return
	}
	d.stop(why)
}

func (d *Debugger) stop(why Reason) {
	d.in.output.w.Flush()
	d.in.errout.w.Flush()
	d.mode, d.within = stepNone, nil
	d.Stopped(why)
}

// failed is called when there has been a run-time error.
func (d *Debugger) failed() {
	if d.busy {
		return
	}
	d.at = Pos{-1, 0}
	d.stop(Failed)
}

// Step makes the program stop at the next line.
func (d *Debugger) Step() { d.mode = stepInto }

// Next is like Step, but doesn't stop in anything that is called.
func (d *Debugger) Next() { d.stepIn(stepOver, d.Frames()) }

// Out makes the program stop when the current procedure returns.
func (d *Debugger) Out() { d.stepIn(stepOut, d.Frames()[1:]) }

func (d *Debugger) stepIn(mode stepMode, frames []Frame) {
	d.mode, d.within = mode, map[*frame]bool{}
	for _, f := range frames {
		d.within[f.fr] = true
	}
}

// Continue makes the program stop only at breakpoints.
func (d *Debugger) Continue() { d.mode = stepNone }

// Interrupt makes the program stop as soon as it can. Unlike the other methods,
// it can be used at any time. It returns false if that has been done already,
// and the program hasn't stopped yet.
func (d *Debugger) Interrupt() bool { return !d.interrupt.Swap(true) }

// Exit ends the program.
func (d *Debugger) Exit(status int) { d.in.exit(status) }

// Files returns the names of the source files, indexed by Pos.File.
func (d *Debugger) Files() []string { return d.files }

// Proc returns the place where a procedure starts.
func (d *Debugger) Proc(name string) (Pos, bool) {
	at, ok := d.procs[name]
	return at, ok
}

// LineAt returns the first place in at.File that is at or after at.Line and has
// some code.
func (d *Debugger) LineAt(at Pos) (Pos, bool) {
	lines := d.lines[at.File]
	i, _ := slices.BinarySearch(lines, at.Line)
	if i == len(lines) {
		return at, false
	}
	return Pos{at.File, lines[i]}, true
}

// Frame is a call that hasn't ended.
type Frame struct {
	Proc   string
	File   string
	Line   int
	Coexpr int64 // the co-expression that it is in: 1 for &main

	fr *frame
}

// Frames returns the calls in progress, innermost first. After those in the
// current co-expression come those in the one that activated it, and so on.
func (d *Debugger) Frames() []Frame {
	var frames []Frame
	seen := map[*Coexpr]bool{}
	for c := d.in.cur; c != nil && !seen[c]; {
		seen[c] = true
		var file string
		var line int
		if c != d.in.cur {
			file, line = c.fr.proc.src.find(c.pc - 1)
		} else if d.at.File >= 0 {
			file, line = d.files[d.at.File], d.at.Line
		} else {
			file, line = c.fr.proc.src.find(c.pc)
		}
		for f := c.fr; f != nil; f = f.caller {
			if !f.proc.stub {
				frames = append(frames, Frame{f.proc.name, file, line, c.id, f})
			}
			file, line = f.callSite.find(f.ret - 1)
		}
		if len(c.activators) == 0 {
			break
		}
		c = c.activators[len(c.activators)-1].c
	}
	return frames
}

// Variable is a variable of the program.
type Variable struct {
	Name string
	p    *Value
}

// Describe returns the value of a variable in the form that is shown to users.
func (v Variable) Describe() string { return v.p.Describe() }

// Variables returns the variables of a call: its arguments, the other locals,
// and the static variables. nargs is the number of arguments.
func (d *Debugger) Variables(f Frame) (vars []Variable, nargs int) {
	p := f.fr.proc
	for i, name := range p.src.names {
		if i < p.nlocals {
			vars = append(vars, Variable{name, &f.fr.vars[i]})
		} else {
			vars = append(vars, Variable{name, &d.in.statics[p.fstatic+i-p.nlocals]})
		}
	}
	return vars, p.nargs
}

// Globals returns the global variables in order of their names, except for those
// that still hold the procedures, functions, and record constructors that they
// were declared as.
func (d *Debugger) Globals() []Variable {
	var vars []Variable
	for _, i := range sortedIndexes(d.in.globalNames) {
		if p, ok := d.in.globals[i].ref.(*Proc); !ok || p.name != d.in.globalNames[i] {
			vars = append(vars, Variable{d.in.globalNames[i], &d.in.globals[i]})
		}
	}
	return vars
}

// Fields returns the names of all the fields of records.
func (d *Debugger) Fields() []string { return d.in.fieldNames }

// IsVariable reports whether a call can refer to a variable called name.
func (d *Debugger) IsVariable(f Frame, name string) bool { return d.variable(f, name) != nil }

func (d *Debugger) variable(f Frame, name string) *Value {
	vars, _ := d.Variables(f)
	for _, v := range vars {
		if v.Name == name {
			return v.p
		}
	}
	if p := d.in.Global(name); p != nil {
		return p
	}
	if p := d.in.builtins[name]; p != nil {
		return &Value{p, 0}
	}
	return nil
}

// Eval calls the procedure called name in prog, which is not a part of the
// program. Its local and global variables stand for those with the same names
// that f can refer to. each is given the results until it returns false.
func (d *Debugger) Eval(prog *ucode.Program, name string, f Frame, each func(v Value) bool) (err error) {
	in := d.in
	i := slices.IndexFunc(prog.Procs, func(p *ucode.Proc) bool { return p.Name == name })
	if i < 0 {
		return fmt.Errorf("no procedure %s", name)
	}
	up := *prog.Procs[i]
	up.Code = slices.Clone(up.Code)
	vars := make([]*Value, len(up.Code))
	for pc := range up.Code {
		var name string
		switch c := &up.Code[pc]; c.Op {
		case ucode.OpArg:
			name = up.Locals[c.A]
		case ucode.OpGlobal:
			name = prog.Globals[c.A].Name
		case ucode.OpField:
			if c.A >= 0 {
				c.A = int32(slices.Index(in.fieldNames, prog.Fields[c.A]))
			}
			continue
		default:
			continue
		}
		up.Code[pc].Op = ucode.OpGlobal
		if vars[pc] = d.variable(f, name); vars[pc] == nil {
			return fmt.Errorf("There is no variable %s here.", name)
		}
	}
	p, err := in.loadProc(&up, func(pc int) *Value { return vars[pc] })
	if err != nil {
		return err
	}
	p.optimize(p.plain, false)

	// The program shouldn't be able to tell that this happened, except by its
	// effects. Errors come back here instead of ending the program.
	busy, hosted, serial := d.busy, in.hosted, in.coexprSer
	d.busy, in.hosted = true, true
	defer func() {
		d.busy, in.hosted = busy, hosted
		if in.coexprSer == serial+1 {
			in.coexprSer = serial
		}
		in.output.w.Flush()
		in.errout.w.Flush()
	}()
	t := in.Start(Value{p, 0}, nil)
	for {
		v, ok, err := t.Next(context.Background())
		var exit *ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("It tried to end the program, with status %d.", exit.Code)
		}
		if err != nil || !ok || !each(v) {
			return err
		}
	}
}

// Describe returns an image of v that shows what is in a structure.
func (v Value) Describe() string {
	const limit = 20
	var items []string
	var size int64
	switch r := v.ref.(type) {
	case *List:
		size = r.size
		for _, x := range r.section(1, min(size, limit)+1) {
			items = append(items, image(x))
		}
	case *Set:
		size = r.size
		vals, _ := elements(v)
		slices.SortStableFunc(vals, anyCmp)
		for _, x := range vals[:min(size, limit)] {
			items = append(items, image(x))
		}
	case *Table:
		size = r.size
		var elems []*hashElem
		r.each(func(e *hashElem) bool {
			elems = append(elems, e)
			return true
		})
		slices.SortStableFunc(elems, func(x, y *hashElem) int { return anyCmp(x.key, y.key) })
		for _, e := range elems[:min(size, limit)] {
			items = append(items, image(e.key)+": "+image(e.val))
		}
	case *Record:
		size = int64(len(r.vals))
		for i, x := range r.vals {
			items = append(items, r.con.fields[i]+": "+image(x))
		}
	default:
		return image(v)
	}
	if n := size - int64(len(items)); n > 0 {
		items = append(items, fmt.Sprintf("and %d more", n))
	}
	return image(v) + " [" + strings.Join(items, ", ") + "]"
}
