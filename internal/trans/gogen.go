package trans

import (
	"bytes"
	"fmt"
	"go/format"
	gotoken "go/token"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/goslogan/go-icon/internal/ucode"
)

// This file writes Go code for Icon procedures.
//
// The code for an expression is built around the code for what is to be done with
// each of its results, which the caller supplies as a function, k. If the
// expression can fail, k's code goes inside an if statement; if it can produce
// several results, it goes inside a loop. So failure is reaching the end of k's
// code, which leads either to the next result of the innermost generator, or
// past the whole expression. An expression that needs only one result is left
// with a goto once it has it.
//
// Icon passes references to variables around, and looks at their values only
// when an operator needs them. Go code can do that by mentioning the variable
// where the value is needed; only when that wouldn't do is there a reference.

// want says what is wanted of the result of an expression.
type want uint8

const (
	wantNone  want = iota // nothing
	wantValue             // the value
	wantLate              // the value, but not until later, when it might have changed
	wantRef               // a reference, if it is a variable
	wantRet               // a reference, if it is a variable that outlives the procedure
)

// operand is a result: a Go expression with no side effects.
type operand struct {
	code     string
	variable bool // it is a Go variable that holds the value of an Icon variable
	local    bool // which is an argument or a dynamic local
	ref      bool // its value might be a reference
	compound bool // it isn't just a variable or a constant
}

type line struct {
	depth int
	text  string
	loc   location // in the Icon program, of an operation
}

// jumpTarget is a place that can be reached from inside the function literals
// that begin after it.
type jumpTarget struct {
	code  string // a statement that goes there
	lits  int    // how many literals it is in
	scans int    // how many scanning expressions it is in
	label string // that the statement needs, if any
	used  bool
}

// literal is a function literal that generates results.
type literal struct {
	id      int
	targets []*jumpTarget // that are reached from inside
}

type goLoop struct {
	brk, next *jumpTarget
	result    func(n *node) // evaluates the operand of break
	control   bool          // in the control clause of every, where next just fails
}

type goGen struct {
	errs     []error
	fields   map[string]int
	globals  map[string]*goGlobal
	names    map[string]bool // that are in use throughout the package
	csets    map[string]string
	kwords   map[string]string
	params   map[string]int               // of each procedure
	statics  map[string]map[string]string // names of static variables
	once     map[string]string            // names of variables for initial clauses
	decls    []string                     // for csets and keywords
	files    map[string]string            // the source file of each
	refs     map[string]bool              // whether each procedure can return a reference
	suspends map[string]bool              // whether it can suspend
	changed  map[changeKey]bool
	uses     uses

	// For the current procedure.
	proc    *ucode.Proc
	locals  map[string]*goSymbol
	symbols map[string]*goSymbol
	out     []line
	depth   int
	next    map[string]int // for numbering names
	temps   []string
	lits    []*literal
	loops   []*goLoop
	scans   []string // the variables of scanning expressions that are being evaluated
	root    *node    // the statement being evaluated
	inExpr  int
	loc     location // of the operation that code is being written for
	saveRet bool     // a return needs variables for its result
}

var reservedNames = []string{
	"in", "ok", "rt", "os", "yield", "ret", "retOK", "main", "init", "program", "suspend", "saved", "any", "append", "bool", "byte",
	"false", "int", "len", "nil", "range", "true", "string",
}

var tempName = regexp.MustCompile(`^((t|ok|n|got|sel|alt|jump|more|scan|g|L|cset)[0-9]+|kw[A-Z]\w*)$`)

// goName returns a Go name for an Icon one that taken doesn't have, and adds it.
func goName(name string, taken ...map[string]bool) string {
	if strings.Trim(name, "_") == "" {
		name = "x" + name
	}
	if gotoken.IsKeyword(name) || slices.Contains(reservedNames, name) || tempName.MatchString(name) {
		name += "_"
	}
	for slices.ContainsFunc(taken, func(m map[string]bool) bool { return m[name] }) {
		name += "_"
	}
	taken[0][name] = true
	return name
}

// GoSource returns Go source for a program, and a second file that says which lines
// of the Icon program its lines come from. procs holds the trees of the program's
// procedures, and comment describes where it came from. If trace is set, &trace is
// on at the start.
func GoSource(prog *ucode.Program, procs []*Procedure, comment string, trace bool) (source, lines []byte, errs []error) {
	g := &goGen{
		fields:   map[string]int{},
		globals:  map[string]*goGlobal{},
		names:    map[string]bool{},
		csets:    map[string]string{},
		kwords:   map[string]string{},
		params:   map[string]int{},
		statics:  map[string]map[string]string{},
		once:     map[string]string{},
		files:    map[string]string{},
		refs:     map[string]bool{},
		suspends: map[string]bool{},
		changed:  map[changeKey]bool{},
	}
	for i, f := range prog.Fields {
		g.fields[f] = i
	}
	trees := map[string]*node{}
	for _, p := range procs {
		trees[p.name] = p.tree
	}
	var globals []*goGlobal
	for _, gl := range prog.Globals {
		v := &goGlobal{Global: gl}
		globals = append(globals, v)
		g.globals[gl.Name] = v
	}
	// Procedures have the first choice of names, then variables.
	for _, v := range globals {
		if v.Kind != ucode.GlobalVar {
			v.callName = goName(v.Name, g.names)
		}
	}
	for _, v := range globals {
		if v.Kind == ucode.GlobalVar {
			v.varName = goName(v.Name, g.names)
		} else {
			v.varName = goName(v.Name+"Var", g.names)
		}
	}
	for _, p := range prog.Procs {
		g.params[p.Name] = p.NParam
		g.statics[p.Name] = map[string]string{}
		for _, s := range p.Statics {
			g.statics[p.Name][s] = goName(p.Name+"_"+s, g.names)
		}
		g.once[p.Name] = goName(p.Name+"Initial", g.names)
	}
	if globals[0].Kind != ucode.GlobalProc {
		return nil, nil, []error{fmt.Errorf("missing main procedure")}
	}

	for _, p := range prog.Procs {
		n := trees[p.Name]
		if n == nil {
			g.errs = append(g.errs, fmt.Errorf("procedure %s: only ucode is available, and its source is needed", p.Name))
			continue
		}
		g.suspends[p.Name] = canSuspend(n)
		g.files[p.Name] = n.loc.file
		g.enter(p)
		g.findUses(n)
		g.variables(n, false, func(id *node) {
			if s := g.symbol(id.str); s.global != nil {
				s.global.assigned = true
			}
		})
	}
	if g.errs != nil {
		return nil, nil, g.errs
	}
	g.uses.trace = g.uses.trace || trace
	if g.uses.variable {
		for _, v := range globals {
			v.assigned = true
		}
	}
	for again := true; again; {
		again = false
		for _, p := range prog.Procs {
			g.enter(p)
			if !g.refs[p.Name] && g.returnsRef(trees[p.Name]) {
				g.refs[p.Name], again = true, true
			}
		}
	}

	var body bytes.Buffer
	for _, p := range prog.Procs {
		g.enter(p)
		g.procedure(&body, trees[p.Name])
	}
	if g.errs != nil {
		return nil, nil, g.errs
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "// %s\n\npackage main\n\nimport (\n\t\"os\"\n\n\trt %q\n)\n\n", comment, RuntimePackage)
	b.WriteString("func main() { os.Exit(rt.Main(&program)) }\n\n")
	g.program(&b, prog, globals, trace)
	b.Write(body.Bytes())
	src, err := format.Source(b.Bytes())
	if err != nil {
		return b.Bytes(), nil, []error{fmt.Errorf("internal error: %v", err)}
	}
	source, lines = g.linesOf(src, prog.Procs)
	return source, lines, nil
}

// lineMark begins a comment that says where the code after it came from. The marks
// are taken out once the code has been formatted, because that decides which line
// everything is on.
const lineMark = "//icon:at " // gofmt leaves directives alone

// linesOf removes the marks, and returns the source of a table with what they said.
func (g *goGen) linesOf(src []byte, procs []*ucode.Proc) (source, table []byte) {
	var out, t bytes.Buffer
	names := map[string]*ucode.Proc{}
	for _, p := range procs {
		names[g.globals[p.Name].callName] = p
	}
	t.WriteString("// Made by icon2go to go with main.go.\n\npackage main\n\n")
	fmt.Fprintf(&t, "import rt %q\n\n", RuntimePackage)
	t.WriteString("// This says which lines of the Icon program the lines of each function come from,\n" +
		"// so that error messages can. The program works without it.\n" +
		"func init() {\nprogram.Lines = []rt.Lines{\n")
	n, start := 0, 0
	var items []string
	var file, was, now string
	end := func() {
		if start > 0 {
			fmt.Fprintf(&t, "%q),\n", strings.Join(items, " "))
		}
		start, items, was, now = 0, nil, "", ""
	}
	for s := range strings.Lines(string(src)) {
		if _, mark, ok := strings.Cut(s, lineMark); ok {
			now = strings.TrimSpace(mark)
			continue
		}
		n++
		out.WriteString(s)
		if name, ok := strings.CutPrefix(s, "func "); ok {
			end()
			name, _, _ = strings.Cut(name, "(")
			if p := names[name]; p != nil {
				start, file = n, g.files[p.Name]
				fmt.Fprintf(&t, "rt.LinesOf(%s, %q, %q, ", name, p.Name, file)
			}
			continue
		}
		if start > 0 && now != was && strings.TrimSpace(s) != "" {
			was = now
			i := strings.LastIndexByte(now, ':')
			item := now[i+1:]
			if now[:i] != file {
				file = now[:i]
				item = strings.ReplaceAll(strconv.Quote(file), " ", `\x20`) + ":" + item
			}
			items = append(items, fmt.Sprintf("%d:%s", n-start, item))
		}
	}
	end()
	t.WriteString("}\n}\n")
	table, err := format.Source(t.Bytes())
	if err != nil {
		panic(err)
	}
	return out.Bytes(), table
}

// RuntimePackage is the package that generated programs import.
const RuntimePackage = "github.com/goslogan/go-icon/compiled"

// program writes the declarations of the program and its global variables.
func (g *goGen) program(b *bytes.Buffer, prog *ucode.Program, globals []*goGlobal, trace bool) {
	fmt.Fprintf(b, "// program describes the Icon program to the runtime package.\nvar program = rt.Program{\nMain: %s,\nGlobals: []rt.Global{\n", g.adapter(prog.Procs[globals[0].Index], globals[0]))
	for _, v := range globals {
		fmt.Fprintf(b, "{Name: %q", v.Name)
		if v.varUsed {
			fmt.Fprintf(b, ", Var: &%s", v.varName)
		}
		switch v.Kind {
		case ucode.GlobalProc:
			fmt.Fprintf(b, ", Proc: %s", g.adapter(prog.Procs[v.Index], v))
		case ucode.GlobalRecord:
			if v.callUsed {
				fmt.Fprintf(b, ", Proc: %s", v.callName)
			} else {
				fmt.Fprintf(b, ", Proc: %s", recordText(prog.Records[v.Index]))
			}
		case ucode.GlobalBuiltin:
			fmt.Fprintf(b, ", Proc: rt.Builtin(%q)", v.Name)
		}
		b.WriteString("},\n")
	}
	b.WriteString("},\n")
	if len(prog.Fields) > 0 {
		fmt.Fprintf(b, "Fields: %#v,\n", prog.Fields)
	}
	for _, f := range []struct {
		set  bool
		name string
	}{{g.uses.trace, "Tracing"}, {trace, "Trace"}, {g.uses.errorKw, "ErrorKw"}, {g.uses.frames, "Frames"}} {
		if f.set {
			fmt.Fprintf(b, "%s: true,\n", f.name)
		}
	}
	b.WriteString("}\n\n")

	group := func(comment string, lines []string) {
		if len(lines) > 0 {
			fmt.Fprintf(b, "// %s\nvar (\n%s\n)\n\n", comment, strings.Join(lines, "\n"))
		}
	}
	var vars, records, builtins []string
	for _, v := range globals {
		if v.varUsed {
			s := v.varName + " rt.Value"
			if v.varName != v.Name {
				s += " // " + v.Name
			}
			vars = append(vars, s)
		}
		if v.callUsed && v.Kind == ucode.GlobalRecord {
			records = append(records, v.callName+" = "+recordText(prog.Records[v.Index]))
		}
		if v.callUsed && v.Kind == ucode.GlobalBuiltin {
			builtins = append(builtins, fmt.Sprintf("%s = rt.Builtin(%q)", v.callName, v.Name))
		}
	}
	group("Global variables.", vars)
	group("Record constructors.", records)
	group("Built-in functions.", builtins)
	group("Constants.", g.decls)
}

func recordText(r *ucode.Record) string {
	s := fmt.Sprintf("rt.Record(%q, %#v, %#v)", r.Name, r.Fields, r.FieldIDs)
	return strings.ReplaceAll(s, "[]string(nil), []int(nil)", "nil, nil")
}

// adapter returns code that describes a procedure to the runtime.
func (g *goGen) adapter(p *ucode.Proc, v *goGlobal) string {
	args := "in"
	for i := range p.NArgs() {
		args += fmt.Sprintf(", a[%d]", i)
	}
	a := "a"
	if p.NArgs() == 0 {
		a = "_"
	}
	kind, result := "Procedure", "(rt.Value, bool)"
	if g.suspends[p.Name] {
		kind, result = "Generator", "rt.Results"
	}
	return fmt.Sprintf("rt.%s(%q, %d, func(in *rt.Interp, %s []rt.Value) %s { return %s(%s) })", kind, p.Name, p.NParam, a, result, v.callName, args)
}

// Output. Lines are kept in a list so that code can be written around code.

func (g *goGen) emit(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	if g.uses.trace && operation.MatchString(text) && !strings.HasPrefix(text, "case ") {
		g.at()
	}
	g.out = append(g.out, line{g.depth, text, g.loc})
}

// at writes a record of the current position, for tracing.
func (g *goGen) at() {
	g.out = append(g.out, line{g.depth, fmt.Sprintf("in.At(%q, %d)", g.loc.file, g.loc.line), g.loc})
}

// operation matches code that has a position.
var operation = regexp.MustCompile(`\bin\.[A-Z]|\(in\b|\b(suspend|yield)\(`)

// sameLine reports whether two operations are on the same line.
func sameLine(a, b location) bool { return a.line == b.line && a.file == b.file }

func (g *goGen) open(format string, args ...any) {
	g.emit(format+" {", args...)
	g.depth++
}

func (g *goGen) close(rest string) {
	g.depth--
	g.emit("}%s", rest)
}

// clause writes a clause of a switch statement.
func (g *goGen) clause(header string, body func()) {
	g.emit("%s:", header)
	g.depth++
	body()
	if g.label() {
		g.emit("{}") // which can't come last
	}
	g.depth--
}

// label reports whether the last line is a label.
func (g *goGen) label() bool {
	if len(g.out) == 0 {
		return false
	}
	s := g.out[len(g.out)-1].text
	return strings.HasPrefix(s, "L") && strings.HasSuffix(s, ":")
}

// capture returns what f writes.
func (g *goGen) capture(f func()) []line {
	saved := g.out
	g.out = nil
	f()
	l := g.out
	g.out = saved
	return l
}

// name returns a new name for a variable or label.
func (g *goGen) name(prefix string) string {
	g.next[prefix]++
	return prefix + strconv.Itoa(g.next[prefix])
}

func (g *goGen) temp(prefix string) string {
	t := g.name(prefix)
	g.temps = append(g.temps, t)
	return t
}

// block writes code that is followed by a label, if target is used.
func (g *goGen) block(l []line, target *jumpTarget) {
	if !target.used {
		g.out = append(g.out, l...)
		return
	}
	// Go doesn't allow a goto to jump over the declaration of a variable
	// into its scope, so hide any.
	hide := slices.ContainsFunc(l, func(l line) bool {
		return l.depth == g.depth && (strings.HasPrefix(l.text, "var ") || declaration.MatchString(l.text))
	})
	if hide {
		g.emit("{")
	}
	g.out = append(g.out, l...)
	if hide {
		g.emit("}")
	}
	g.emit("%s:", target.label)
}

var declaration = regexp.MustCompile(`^\w+(, \w+)* := `)

// Jumps.

func (g *goGen) labelled(statement, label string) *jumpTarget {
	return &jumpTarget{code: statement + label, label: label, lits: len(g.lits), scans: len(g.scans)}
}

// endScans goes back to the environment of a scanning expression, or to that of
// the procedure's caller if n is 0.
func (g *goGen) endScans(n int) {
	if len(g.scans) > n {
		g.emit("in.EndScan(&%s)", g.scans[n])
	}
}

func (g *goGen) jump(t *jumpTarget) {
	g.endScans(t.scans)
	g.leave(t)
}

func (g *goGen) leave(t *jumpTarget) {
	if t.lits == len(g.lits) {
		t.used = true
		g.emit("%s", t.code)
		return
	}
	// Leave the literal; the code after it will go on from there.
	l := g.lits[len(g.lits)-1]
	i := slices.Index(l.targets, t)
	if i < 0 {
		i = len(l.targets)
		l.targets = append(l.targets, t)
	}
	g.emit("jump%d = %d", l.id, i+1)
	g.emit("return")
}

func (g *goGen) ret(value, ok string) {
	g.endScans(0)
	result := value + ", " + ok
	switch {
	case g.uses.trace && ok == "false":
		result = "in.TraceFail()"
	case g.uses.trace && g.suspends[g.proc.Name]:
		result = "in.TraceLast(" + value + ")"
	case g.uses.trace:
		result = "in.TraceReturn(" + value + ")"
	}
	g.leaveProc(result)
}

// leaveProc returns from the procedure.
func (g *goGen) leaveProc(result string) {
	if len(g.lits) == 0 {
		if result == "rt.Null, false" {
			result = "rt.Fail()"
		}
		g.emit("return %s", result)
		return
	}
	g.saveRet = true
	g.emit("ret, retOK = %s", result)
	g.leave(returnTarget)
}

var returnTarget = &jumpTarget{code: "return ret, retOK"}

// Results and variables.

func (g *goGen) symbol(name string) *goSymbol {
	if s := g.locals[name]; s != nil {
		return s
	}
	if v := g.globals[name]; v != nil {
		return &goSymbol{goName: v.varName, global: v}
	}
	// The linker has found everything that there is.
	panic("trans: unknown identifier " + name)
}

func (o operand) value() string {
	if o.ref {
		return "in.Deref(" + o.code + ")"
	}
	return o.code
}

func (o operand) reference() string {
	if o.variable {
		return "rt.Ref(&" + o.code + ")"
	}
	return o.code
}

// partOf returns what an operation that refers to part of a variable's value
// needs. If the variable is a local one that won't change while the result is in
// use, its value will do, and that saves Go from allocating it on the heap.
func (g *goGen) partOf(o operand, w want) string {
	if o.variable && o.local {
		if w == wantRet {
			return o.code
		}
		if w != wantRef && g.root != nil {
			for name, s := range g.locals {
				if s.goName == o.code && !g.changes(g.root, name) {
					return o.code
				}
			}
		}
	}
	return o.reference()
}

// result passes a result on to k in the form that is wanted.
func (g *goGen) result(o operand, w want, k func(operand)) {
	switch w {
	case wantNone:
		o = operand{}
	case wantValue:
		if o.ref {
			o = operand{code: o.value(), compound: true}
		}
	case wantRet:
		if o.variable && o.local {
			o = operand{code: o.code}
		} else if o.variable {
			o = operand{code: o.reference(), ref: true}
		}
	}
	k(o)
}

// hold gives an operand a name if its code shouldn't be used later, or twice.
func (g *goGen) hold(o operand) operand {
	if o.compound {
		t := g.temp("t")
		g.emit("%s := %s", t, o.code)
		o.code, o.compound = t, false
	}
	return o
}

// operands evaluates expressions in turn.
func (g *goGen) operands(list []*node, w []want, k func([]operand)) {
	res := make([]operand, len(list))
	var from func(i int)
	from = func(i int) {
		if i == len(list) {
			k(res)
			return
		}
		later := !allPure(list[i+1:]) || g.elsewhere(list[i+1:])
		wi := w[i]
		if later && wi == wantValue {
			wi = wantLate
		}
		g.expr(list[i], wi, func(o operand) {
			if later {
				o = g.hold(o)
			}
			res[i] = o
			from(i + 1)
		})
	}
	from(0)
}

func (g *goGen) values(k func([]operand), list ...*node) {
	w := make([]want, len(list))
	for i := range w {
		w[i] = wantValue
	}
	g.operands(list, w, k)
}

func valueList(l []operand) string {
	s := make([]string, len(l))
	for i, o := range l {
		s[i] = o.value()
	}
	return strings.Join(s, ", ")
}

// give passes on the result of an operation that only fails if &error is set.
func (g *goGen) give(code string, ref bool, w want, k func(operand)) {
	if g.uses.errorKw {
		g.maybe("in.Check("+code+")", ref, w, k)
		return
	}
	if w == wantNone {
		g.emit("%s", code) // it might be an error
	}
	g.result(operand{code: code, ref: ref, compound: true}, w, k)
}

// maybe writes an operation with an optional result.
func (g *goGen) maybe(call string, ref bool, w want, k func(operand)) {
	t := "_"
	if w != wantNone {
		t = g.temp("t")
	}
	g.depth++
	l := g.capture(func() { g.result(operand{code: t, ref: ref}, w, k) })
	g.depth--
	if len(l) == 0 {
		if w == wantNone {
			g.emit("%s", call)
			return
		}
		t = "_"
	}
	g.open("if %s, ok := %s; ok", t, call)
	g.out = append(g.out, l...)
	g.close("")
}

// iterate writes a loop over the results of a built-in generator.
func (g *goGen) iterate(call string, ref bool, w want, k func(operand)) {
	t := g.name("g")
	g.open("for %s := %s; %[1]s.Next();", t, call)
	if w == wantNone {
		k(operand{})
	} else {
		g.result(operand{code: t + ".V()", ref: ref}, w, k)
	}
	g.close("")
}

// each writes a loop over the results of a procedure.
func (g *goGen) each(seq string, ref bool, w want, k func(operand)) {
	if w == wantNone {
		g.open("for range %s", seq)
		k(operand{})
	} else {
		t := g.temp("t")
		g.open("for %s := range %s", t, seq)
		g.result(operand{code: t, ref: ref}, w, k)
	}
	g.close("")
}

// merge writes code with results from several places. body is called with the
// function to give them to; if one is true, it does so at most once. The code
// for the results is written after it.
func (g *goGen) merge(one bool, w want, k func(operand), body func(k func(operand))) {
	t, ref := "", w >= wantLate
	if w != wantNone {
		t = g.temp("t")
	}
	form := func(o operand) string {
		switch w {
		case wantLate:
			return g.partOf(o, w)
		case wantRef:
			return o.reference()
		}
		return o.code
	}
	if one {
		ok := g.name("ok")
		if t != "" {
			g.emit("var %s rt.Value", t)
		}
		used := false
		l := g.capture(func() {
			body(func(o operand) {
				used = true
				if t != "" {
					g.emit("%s, %s = %s, true", t, ok, form(o))
				} else {
					g.emit("%s = true", ok)
				}
			})
		})
		if used {
			g.emit("%s := false", ok)
		}
		g.out = append(g.out, l...)
		if used {
			g.open("if %s", ok)
			g.result(operand{code: t, ref: ref}, w, k)
			g.close("")
		}
		return
	}

	lit := &literal{id: g.next["jump"] + 1}
	g.next["jump"]++
	g.lits = append(g.lits, lit)
	g.depth++
	l := g.capture(func() {
		body(func(o operand) {
			arg := ""
			if t != "" {
				arg = form(o)
			}
			g.emit("if !yield(%s) {", arg)
			g.emit("return")
			g.emit("}")
		})
	})
	g.depth--
	g.lits = g.lits[:len(g.lits)-1]
	if len(lit.targets) > 0 {
		g.emit("jump%d := 0", lit.id)
	}
	if t != "" {
		g.emit("for %s := range func(yield func(rt.Value) bool) {", t)
	} else {
		g.emit("for range func(yield func() bool) {")
	}
	g.out = append(g.out, l...)
	g.emit("} {%s", litEnd+t)
	g.depth++
	g.result(operand{code: t, ref: ref}, w, k)
	g.close("")
	for i, target := range lit.targets {
		g.open("if jump%d == %d", lit.id, i+1)
		g.leave(target)
		g.close("")
	}
}

// Statements: expressions that are evaluated until they have a result, which is
// then dropped.

func (g *goGen) stmt(n *node) {
	if g.root == nil || g.inExpr == 0 {
		saved := g.root
		g.root = n
		defer func() { g.root = saved }()
	}
	loc := g.loc
	defer func() { g.loc = loc }()
	switch n.kind {
	case nEmpty, nId, nInt, nReal, nStr, nCset:
	case nSlist:
		g.stmt(n.kids[0])
		g.stmt(n.kids[1])
	case nIf:
		g.cond(n.kids[0], func() { g.stmt(n.kids[1]) }, g.branch(n.kids[2]))
	case nCase:
		g.caseOf(n, g.stmt)
	case nNot:
		g.stmt(n.kids[0])
	case nAlt:
		g.cond(n.kids[0], nil, func() { g.stmt(n.kids[1]) })
	case nLoop:
		g.loop(n, g.stmt)
	case nBinop:
		target := n.kids[1]
		g.loc = n.loc
		if n.kids[0].val == tokASSIGN && target.kind == nId {
			x := g.identifier(target)
			g.first(n.kids[2], wantValue, false, func(o operand) { g.emit("%s = %s", x.code, o.code) })
			return
		}
		g.bounded(n, wantNone, func(operand) {})
	default:
		g.bounded(n, wantNone, func(operand) {})
	}
}

// branch returns a function that writes a statement, or nil if it is empty.
func (g *goGen) branch(n *node) func() {
	if n.kind == nEmpty {
		return nil
	}
	return func() { g.stmt(n) }
}

// bounded evaluates n for its first result. The code that k writes should be
// small and not fail.
func (g *goGen) bounded(n *node, w want, k func(operand)) {
	if g.single(n) {
		g.expr(n, w, k)
		return
	}
	end := g.labelled("goto ", g.name("L"))
	g.block(g.capture(func() {
		g.expr(n, w, func(o operand) {
			k(o)
			g.jump(end)
		})
	}), end)
}

// first is like bounded, with simpler code where control structures choose the
// expression. If last is set, k's code leaves the procedure.
func (g *goGen) first(n *node, w want, last bool, k func(operand)) {
	switch n.kind {
	case nSlist:
		g.stmt(n.kids[0])
		g.first(n.kids[1], w, last, k)
	case nIf:
		var els func()
		if n.kids[2].kind != nEmpty {
			els = func() { g.first(n.kids[2], w, last, k) }
		} // or it fails
		g.cond(n.kids[0], func() { g.first(n.kids[1], w, last, k) }, els)
	case nCase:
		g.caseOf(n, func(n *node) { g.first(n, w, last, k) })
	case nAlt:
		if last {
			g.first(n.kids[0], w, last, k)
			if l := len(g.out); l == 0 || g.out[l-1].depth > g.depth || !strings.HasPrefix(g.out[l-1].text, "return ") {
				g.first(n.kids[1], w, last, k)
			}
			return
		}
		g.either(n.kids[0], w, k, func() { g.first(n.kids[1], w, last, k) })
	default:
		g.bounded(n, w, k)
	}
}

// either evaluates n for its first result, and does els if there is none.
func (g *goGen) either(n *node, w want, k func(operand), els func()) {
	ok := g.name("ok")
	depth, sure, never := g.depth, false, true
	one := g.single(n)
	end := g.labelled("goto ", g.name("L"))
	mark := "\x00" + ok
	l := g.capture(func() {
		g.expr(n, w, func(o operand) {
			never = false
			k(o)
			if g.depth == depth {
				sure = true // there is always a result
				if !one {
					g.jump(end)
				}
				return
			}
			g.emit("%s", mark)
			if !one {
				g.jump(end)
			}
		})
	})
	switch {
	case sure:
		g.block(l, end)
		return
	case never:
		g.out = append(g.out, l...)
		els()
		return
	}
	for i := range l {
		if l[i].text == mark {
			l[i].text = ok + " = true"
		}
	}
	g.emit("%s := false", ok)
	g.block(l, end)
	g.open("if !%s", ok)
	els()
	g.close("")
}

// cond does then if n has a result, and els otherwise. Either can be nil.
func (g *goGen) cond(n *node, then, els func()) {
	if n.kind == nNot {
		g.cond(n.kids[0], els, then)
		return
	}
	do := func(f func()) {
		if f != nil {
			f()
		}
	}
	if init, test, ok := g.test(n); ok {
		if then == nil && els == nil {
			if init != "" {
				g.emit("%s", init)
				g.out[len(g.out)-1].text = strings.TrimPrefix(init, "_, ok := ")
			}
			return
		}
		if then == nil {
			test, then, els = negate(test), els, nil
		}
		g.open("if %s%s", semicolon(init), test)
		then()
		if els != nil {
			l := g.capture(els)
			if len(l) > 0 {
				g.depth--
				g.emit("} else {")
				g.depth++
				g.out = append(g.out, l...)
			}
		}
		g.close("")
		return
	}
	if els == nil && g.single(n) {
		g.expr(n, wantNone, func(operand) { do(then) })
		return
	}
	if then == nil {
		g.either(n, wantNone, func(operand) {}, func() { do(els) })
		return
	}
	// Do neither until the evaluation of n is over.
	ok := g.name("ok")
	depth, sure, never := g.depth, false, true
	one := g.single(n)
	end := g.labelled("goto ", g.name("L"))
	l := g.capture(func() {
		g.expr(n, wantNone, func(operand) {
			never = false
			if g.depth == depth {
				sure = true
				if !one {
					g.jump(end)
				}
				return
			}
			g.emit("%s = true", ok)
			if !one {
				g.jump(end)
			}
		})
	})
	if sure || never {
		g.block(l, end)
		if sure {
			then()
		} else {
			do(els)
		}
		return
	}
	g.emit("%s := false", ok)
	g.block(l, end)
	g.open("if %s", ok)
	then()
	if els != nil {
		g.depth--
		g.emit("} else {")
		g.depth++
		els()
	}
	g.close("")
}

func semicolon(init string) string {
	if init == "" {
		return ""
	}
	return init + "; "
}

func negate(test string) string {
	if s, ok := strings.CutPrefix(test, "!"); ok && !strings.ContainsAny(s, "&|") {
		return s
	}
	if strings.ContainsAny(test, "&|") || strings.HasPrefix(test, "!") {
		return "!(" + test + ")"
	}
	return "!" + test
}

// test returns a Go condition that says whether n succeeds, if that is possible,
// with a statement that has to come before it.
func (g *goGen) test(n *node) (init, test string, ok bool) {
	if g.uses.trace {
		return // each operation is a separate statement
	}
	savedNext, savedTemps := map[string]int{}, len(g.temps)
	for k, v := range g.next {
		savedNext[k] = v
	}
	defer func() {
		if !ok {
			g.next, g.temps = savedNext, g.temps[:savedTemps]
		}
	}()
	// simple returns the values of operands that need no statements.
	simple := func(f func([]operand) string, list ...*node) (string, bool) {
		s, depth, done := "", g.depth, false
		l := g.capture(func() {
			g.values(func(v []operand) {
				if g.depth == depth {
					s, done = f(v), true
				}
			}, list...)
		})
		return s, done && len(l) == 0
	}
	both := func(op string) (string, string, bool) {
		k := n.kids[len(n.kids)-2:]
		i1, a, ok1 := g.test(k[0])
		if !ok1 || i1 != "" {
			return "", "", false
		}
		i2, b, ok2 := g.test(k[1])
		if !ok2 || i2 != "" {
			return "", "", false
		}
		for _, s := range []*string{&a, &b} {
			if op == "&&" && strings.Contains(*s, "||") {
				*s = "(" + *s + ")"
			}
		}
		return "", a + " " + op + " " + b, true
	}
	switch n.kind {
	case nBinop:
		if c := comparisons[n.kids[0].val]; c != "" {
			test, ok = simple(func(v []operand) string {
				return fmt.Sprintf("in.%s(%s)", c, valueList(v))
			}, n.kids[1:]...)
		}
	case nUnop:
		if op := n.kids[0].val; op == tokBACKSLASH || op == tokSLASH {
			test, ok = simple(func(v []operand) string {
				s := v[0].value() + ".IsNull()"
				if op == tokBACKSLASH {
					s = "!" + s
				}
				return s
			}, n.kids[1])
		}
	case nConj:
		if n.kids[0].val != tokAUGAND {
			return both("&&")
		}
	case nAlt:
		return both("||")
	case nNot:
		init, test, ok = g.test(n.kids[0])
		if ok = ok && init == ""; ok {
			test = negate(test)
		}
	case nInvok:
		if !g.single(n) || g.callee(n.kids[0]) == nil {
			break
		}
		l := g.capture(func() {
			g.expr(n, wantNone, func(operand) { g.emit("\x00") })
		})
		if len(l) == 3 && l[1].text == "\x00" {
			init, ok = strings.CutPrefix(l[0].text, "if ")
			init, ok = strings.CutSuffix(init, "; ok {")
			test = "ok"
		}
	}
	return
}

// caseOf writes a case expression. branch writes the expression that is chosen.
func (g *goGen) caseOf(n *node, branch func(*node)) {
	list, def := clauses(n.kids[1])
	g.withResult(n.kids[0], func(x operand) {
		tests := make([]string, len(list))
		simple := true
		loc := g.loc
		for i, c := range list {
			g.loc = c.loc
			var alts []string
			for _, a := range alternatives(c.kids[0]) {
				l := g.capture(func() {
					depth := g.depth
					g.expr(a, wantValue, func(o operand) {
						if g.depth == depth {
							alts = append(alts, fmt.Sprintf("in.Same(%s, %s)", x.value(), o.value()))
						}
					})
				})
				simple = simple && len(l) == 0
			}
			if len(alts) != len(alternatives(c.kids[0])) {
				simple = false
			}
			tests[i] = strings.Join(alts, " || ")
		}
		g.loc = loc
		if simple {
			g.emit("switch {")
			for i, c := range list {
				g.clause("case "+tests[i], func() { branch(c.kids[1]) })
			}
		} else {
			sel := g.name("sel")
			g.emit("%s := 0", sel)
			for i, c := range list {
				if i > 0 {
					g.open("if %s == 0", sel)
				}
				end := g.labelled("goto ", g.name("L"))
				one := g.single(c.kids[0])
				g.block(g.capture(func() {
					g.expr(c.kids[0], wantValue, func(o operand) {
						g.open("if in.Same(%s, %s)", x.value(), o.value())
						g.emit("%s = %d", sel, i+1)
						if !one {
							g.jump(end)
						}
						g.close("")
					})
				}), end)
				if i > 0 {
					g.close("")
				}
			}
			g.emit("switch %s {", sel)
			for i, c := range list {
				g.clause(fmt.Sprintf("case %d", i+1), func() { branch(c.kids[1]) })
			}
		}
		if def != nil {
			g.clause("default", func() { branch(def) })
		}
		g.emit("}")
	})
}

// withResult evaluates n for its first result, and does body with it once the
// evaluation is over.
func (g *goGen) withResult(n *node, body func(operand)) {
	if g.single(n) {
		g.expr(n, wantLate, func(o operand) { body(g.hold(o)) })
		return
	}
	g.merge(true, wantLate, body, func(k func(operand)) { g.bounded(n, wantLate, k) })
}

// loop writes a loop. result evaluates the operand of a break.
func (g *goGen) loop(n *node, result func(*node)) {
	control, body := n.kids[1], n.kids[2]
	op := n.kids[0].val
	label := g.name("L")
	l := &goLoop{result: result}
	loc := g.loc
	defer func() { g.loc = loc }()
	if op == tokEVERY || op == tokSUSPEND {
		if op == tokSUSPEND {
			g.loc = n.loc
		}
		next := g.name("L")
		l.brk, l.next, l.control = g.labelled("goto ", label), g.labelled("goto ", next), true
		g.loops = append(g.loops, l)
		g.block(g.capture(func() {
			w := wantNone
			if op == tokSUSPEND {
				w = wantRet
			}
			g.expr(control, w, func(o operand) {
				if op == tokSUSPEND {
					g.suspend(o)
				}
				l.control = false
				g.block(g.capture(func() { g.stmt(body) }), l.next)
				l.control = true
				if last := g.lastOperation(n); g.uses.trace && last != nil {
					loc := g.loc
					g.loc = last.loc
					g.at()
					g.loc = loc
				}
			})
		}), l.brk)
		g.loops = g.loops[:len(g.loops)-1]
		return
	}

	l.brk, l.next = g.labelled("break ", label), g.labelled("continue ", label)
	g.loops = append(g.loops, l)
	header := "for {"
	g.depth++
	code := g.capture(func() {
		until := op == tokUNTIL
		if op == tokREPEAT {
			g.stmt(control)
			return
		}
		if init, test, ok := g.test(control); ok {
			if until {
				test = negate(test)
			}
			if init == "" {
				header = "for " + test + " {"
			} else {
				g.open("if %s; %s", init, negate(test))
				g.emit("break")
				g.close("")
			}
			g.stmt(body)
			return
		}
		if until || !g.single(control) {
			stop := func() { g.jump(l.brk) }
			if until {
				g.cond(control, stop, nil)
			} else {
				g.either(control, wantNone, func(operand) {}, stop)
			}
			g.stmt(body)
			return
		}
		// Do the body where the control expression succeeds.
		depth, sure := g.depth, false
		g.expr(control, wantNone, func(operand) {
			g.stmt(body)
			if sure = g.depth == depth; !sure {
				g.jump(l.next)
			}
		})
		if !sure {
			g.emit("break")
		}
	})
	g.depth--
	g.loops = g.loops[:len(g.loops)-1]
	if l.brk.used || l.next.used {
		g.emit("%s:", label)
	}
	g.emit("%s", header)
	g.out = append(g.out, code...)
	g.emit("}")
}

// suspend writes the suspension of the procedure with a result.
func (g *goGen) suspend(o operand) {
	if len(g.scans) == 0 {
		g.open("if !suspend(%s)", o.code)
	} else {
		// The caller has its own scanning environment.
		o = g.hold(o)
		more := g.name("more")
		g.emit("in.SwitchScan(&%s)", g.scans[0])
		g.emit("%s := suspend(%s)", more, o.code)
		g.emit("in.SwitchScan(&%s)", g.scans[0])
		g.open("if !%s", more)
	}
	// The caller doesn't want any more, which isn't failure.
	g.endScans(0)
	g.leaveProc("rt.Null, false")
	g.close("")
}

// Procedures.

// enter makes p the current procedure.
func (g *goGen) enter(p *ucode.Proc) {
	g.proc = p
	g.locals = map[string]*goSymbol{}
	names := map[string]bool{}
	for _, name := range p.Locals {
		g.locals[name] = &goSymbol{goName: goName(name, names, g.names), local: true}
	}
	for _, name := range p.Statics {
		g.locals[name] = &goSymbol{goName: g.statics[p.Name][name]}
	}
	clear(g.changed)
	g.out, g.depth, g.next, g.temps = nil, 0, map[string]int{}, nil
	g.lits, g.loops, g.scans, g.root, g.inExpr, g.saveRet = nil, nil, nil, nil, 0, false
	g.loc = location{}
}

func (g *goGen) procedure(b *bytes.Buffer, n *node) {
	p := g.proc
	v := g.globals[p.Name]
	initial, body := n.kids[1], n.kids[2]
	g.depth = 1
	var once string
	if initial.kind != nEmpty {
		once = g.once[p.Name]
		g.open("if !%s", once)
		g.emit("%s = true", once)
		g.stmt(initial)
		g.close("")
	}
	g.stmt(body)
	if l := len(g.out); l == 0 || g.out[l-1].depth != 1 || !strings.HasPrefix(g.out[l-1].text, "return ") {
		g.loc = n.kids[3].loc
		g.ret("rt.Null", "false")
	}

	var statics []string
	for _, name := range p.Statics {
		statics = append(statics, g.locals[name].goName+" rt.Value")
	}
	if once != "" {
		statics = append(statics, once+" bool // whether the initial clause has been done")
	}
	if len(statics) > 0 {
		fmt.Fprintf(b, "// Static variables of %s.\nvar (\n%s\n)\n\n", p.Name, strings.Join(statics, "\n"))
	}
	var params, vars []string
	for i, name := range p.Locals {
		s := g.locals[name].goName
		if i < p.NArgs() {
			params = append(params, s)
		} else {
			vars = append(vars, s)
		}
	}
	fmt.Fprintf(b, "// %s is from line %d of %s.\nfunc %[1]s(in *rt.Interp", v.callName, n.loc.line, n.loc.file)
	if len(params) > 0 {
		fmt.Fprintf(b, ", %s rt.Value", strings.Join(params, ", "))
	}
	args := strings.Join(params, ", ")
	traced := fmt.Sprintf("%q", p.Name)
	if args != "" {
		traced += ", " + args
	}
	ending := ""
	if g.suspends[p.Name] {
		b.WriteString(") rt.Results {\nreturn ")
		ending = "})\n"
		if g.uses.trace {
			fmt.Fprintf(b, "in.TraceResults(%q, ", p.Name)
			ending = "})" + strings.TrimPrefix(traced, fmt.Sprintf("%q", p.Name)) + ")\n"
		}
		b.WriteString("in.Generator(func(suspend func(rt.Value) bool) (rt.Value, bool) {\n")
		if args != "" {
			fmt.Fprintf(b, "defer func() {\nif in.Unwinding() {\nin.Args(%s)\n}\n}()\n", args)
		}
	} else {
		b.WriteString(") (rt.Value, bool) {\n")
		if g.uses.trace {
			fmt.Fprintf(b, "defer in.TraceLeave(in.TraceEnter(%s))\n", traced)
		}
		fmt.Fprintf(b, "defer func() {\nif in.Leave() {\nin.Args(%s)\n}\n}()\n", args)
		b.WriteString("in.Enter()\n")
	}
	if len(vars) > 0 {
		fmt.Fprintf(b, "var %s rt.Value\n", strings.Join(vars, ", "))
	}
	if g.uses.frames {
		frame := g.frame(func(name string) string { return g.locals[name].goName })
		if g.suspends[p.Name] {
			fmt.Fprintf(b, "%s\n", frame)
		} else {
			fmt.Fprintf(b, "defer in.PopFrame(%s)\n", frame)
		}
	}
	if g.saveRet {
		b.WriteString("var ret rt.Value\nvar retOK bool\n")
	}
	unused := g.unused(append(vars, g.temps...))
	for _, name := range vars {
		if unused[name] {
			fmt.Fprintf(b, "_ = %s\n", name)
		}
	}
	var was location
	for _, l := range g.out {
		if l.loc.line > 0 && !sameLine(l.loc, was) {
			was = l.loc
			fmt.Fprintf(b, "%s%s:%d\n", lineMark, was.file, was.line)
		}
		text, lit, _ := strings.Cut(l.text, litEnd)
		b.WriteString(text)
		b.WriteByte('\n')
		if unused[lit] {
			fmt.Fprintf(b, "_ = %s\n", lit)
		}
		// Mention what would otherwise be unused, which Go doesn't allow.
		for _, d := range declaredIn(l.text) {
			if unused[d] {
				fmt.Fprintf(b, "_ = %s\n", d)
			}
		}
	}
	b.WriteString(ending + "}\n\n")
}

// frame returns a call of Frame. goName gives the Go variable for each variable of
// the procedure.
func (g *goGen) frame(goName func(name string) string) string {
	p := g.proc
	names := append(slices.Clone(p.Locals), p.Statics...)
	s := fmt.Sprintf("in.Frame(%q, %#v", p.Name, names)
	if names == nil {
		s = fmt.Sprintf("in.Frame(%q, nil", p.Name)
	}
	for _, name := range names {
		s += ", &" + goName(name)
	}
	return s + ")"
}

var (
	declares = regexp.MustCompile(`^(?:if |for |var )?(\w+(?:, \w+)*)(?: := | rt\.Value$)`)
	assigns  = regexp.MustCompile(`^(?:if |for |var )?\w+(?:, \w+)*(?: :?= | rt\.Value$)`)
	word     = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|/\*.*?\*/|\.?[A-Za-z_]\w*`) // or what isn't one
)

// litEnd comes between the end of a function literal that a loop ranges over and
// the name of the loop's variable.
const litEnd = "\x00"

func declaredIn(s string) []string {
	if strings.HasSuffix(s, " func(yield func(rt.Value) bool) {") || strings.HasSuffix(s, " rt.Results {") {
		return nil
	}
	if m := declares.FindStringSubmatch(s); m != nil {
		return strings.Split(m[1], ", ")
	}
	return nil
}

// unused returns the variables whose values the code never uses.
func (g *goGen) unused(names []string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	for _, l := range g.out {
		text, _, _ := strings.Cut(l.text, litEnd)
		for _, w := range word.FindAllString(assigns.ReplaceAllString(text, ""), -1) {
			delete(m, w)
		}
	}
	return m
}

// Constants.

func constant(n *node) string {
	switch n.kind {
	case nEmpty:
		return "rt.Null"
	case nInt:
		c := ucode.IntConst(n.str)
		if c.Kind == ucode.ConstInt {
			return fmt.Sprintf("rt.Int(%d)", c.Int)
		}
		return fmt.Sprintf("in.Number(rt.Str(%q))", c.Str)
	case nReal:
		f, _ := strconv.ParseFloat(n.str, 64)
		if math.IsInf(f, 0) {
			return "rt.Inf"
		}
		return fmt.Sprintf("rt.Real(%s)", strconv.FormatFloat(f, 'g', -1, 64))
	case nStr:
		return "rt.Str(" + strconv.Quote(n.str) + ")"
	}
	return ""
}

func (g *goGen) cset(s string) string {
	name := g.csets[s]
	if name == "" {
		name = fmt.Sprintf("cset%d", len(g.csets)+1)
		g.csets[s] = name
		g.decls = append(g.decls, fmt.Sprintf("%s = rt.Cset(%s)", name, strconv.Quote(s)))
	}
	return name
}

func (g *goGen) keyword(name, make string) string {
	v := g.kwords[name]
	if v == "" {
		v = "kw" + strings.ToUpper(name[:1]) + name[1:]
		g.kwords[name] = v
		g.decls = append(g.decls, fmt.Sprintf("%s = rt.%s(%q)", v, make, name))
	}
	return v
}
