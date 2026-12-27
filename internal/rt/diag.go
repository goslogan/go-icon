package rt

import (
	"fmt"
	"math"
	"math/big"
	"strings"

	"github.com/goslogan/go-icon/internal/ucode"
)

var errorText = map[int]string{
	101: "integer expected or out of range",
	102: "numeric expected",
	103: "string expected",
	104: "cset expected",
	105: "file expected",
	106: "procedure or integer expected",
	107: "record expected",
	108: "list expected",
	109: "string or file expected",
	110: "string or list expected",
	111: "variable expected",
	112: "invalid type to size operation",
	113: "invalid type to random operation",
	114: "invalid type to subscript operation",
	115: "structure expected",
	116: "invalid type to element generator",
	117: "missing main procedure",
	118: "co-expression expected",
	119: "set expected",
	120: "two csets or two sets expected",
	121: "function not supported",
	122: "set or table expected",
	123: "invalid type",
	124: "table expected",
	125: "list, record, or set expected",
	126: "list or record expected",
	201: "division by zero",
	202: "remaindering by zero",
	203: "integer overflow",
	204: "real overflow, underflow, or division by zero",
	205: "invalid value",
	206: "negative first argument to real exponentiation",
	207: "invalid field name",
	208: "second and third arguments to map of unequal length",
	209: "invalid second argument to open",
	210: "non-ascending arguments to detab/entab",
	211: "by value equal to zero",
	212: "attempt to read file not open for reading",
	213: "attempt to write file not open for writing",
	214: "input/output error",
	215: "attempt to refresh &main",
	216: "external function not found",
	217: "error in Go function",
	218: "co-expression is waiting for a Go function",
	301: "evaluation stack overflow",
	307: "inadequate space in block region",
	500: "program malfunction",
	600: "vidget usage error",
}

// runtimeError deals with the error in in.pend. It returns only if &error has
// been set to convert errors to failure. op and base describe the operation
// at fault.
func (in *Interp) runtimeError(op ucode.Op, base int) {
	e := in.pend
	in.errNum, in.errValue, in.haveErrVal = e.num, e.val, e.have
	in.errText = errorText[e.num]
	if e.cause != nil {
		in.errText = e.cause.Error()
	}
	c := in.cur

	if c.fr == nil {
		in.diag("\nRun-time error %d in startup code\n", e.num)
	} else if in.errorKw != 0 {
		in.errorKw--
		return
	} else if in.hosted {
		r := &RunError{Num: e.num, Text: in.errText, Val: e.val, HasVal: e.have, Cause: e.cause}
		r.File, r.Line = c.fr.proc.src.find(c.pc)
		in.capture = new(strings.Builder)
		in.traceback(op, base)
		r.Traceback = in.capture.String()
		in.capture = nil
		panic(exitPanic{1, r})
	} else {
		file, line := c.fr.proc.src.find(c.pc)
		in.diag("\nRun-time error %d\nFile %s; Line %d\n", e.num, file, line)
	}
	in.diag("%s\n", in.errText)
	if e.have {
		in.diag("offending value: %s\n", in.show(e.val, 0))
	}
	if c.fr != nil {
		in.diag("Traceback:\n")
		in.traceback(op, base)
		if in.debug != nil {
			in.debug.failed()
		}
	}
	in.exit(1)
}

// fatal reports an error that cannot be converted to failure.
func (in *Interp) fatal(num int, val ...Value) {
	in.errorKw = 0
	if len(val) > 0 {
		in.err(num, val[0])
	} else {
		in.errn(num)
	}
	if in.compiled {
		in.compiledError(ucode.OpNone, nil, -1)
	}
	op, base := ucode.OpInvoke, 0
	if c := in.cur; c.fr != nil && c.pc > 0 && c.pc <= len(c.fr.proc.plain) {
		i := c.fr.proc.plain[c.pc-1]
		op = i.op
		n := 0
		switch {
		case op == ucode.OpInvoke:
			n = int(i.a)
		case op < ucode.NumOperators:
			n = operators[op].stackArgs()
		}
		base = max(c.sp-1-n, 0)
	}
	in.runtimeError(op, base)
}

func (in *Interp) traceback(op ucode.Op, base int) {
	c := in.cur
	var chain []*frame
	for f := c.fr; f != nil; f = f.caller {
		if !f.proc.stub {
			chain = append(chain, f)
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		f := chain[i]
		in.diag("%s(%s)", f.proc.name, in.showList(f.vars[:f.proc.nargs]))
		if file, line := f.callSite.find(f.ret - 1); line != 0 {
			in.diag(" from line %d in %s", line, file)
		}
		in.diag("\n")
	}
	if in.errNum == 301 {
		return // there isn't an operation to describe
	}
	in.diag("%s", in.showOperation(op, base))
	if c.fr.proc.stub {
		in.diag("\n")
		return
	}
	file, line := c.fr.proc.src.find(c.pc)
	in.diag(" from line %d in %s\n", line, file)
}

func (in *Interp) showList(v []Value) string {
	s := make([]string, len(v))
	for i := range v {
		s[i] = in.show(v[i], 0)
	}
	return strings.Join(s, ",")
}

// showOperation describes the operation at fault, whose result was to go at
// stack index base.
func (in *Interp) showOperation(op ucode.Op, base int) string {
	c := in.cur
	field := -1
	switch op {
	case ucode.OpKeywd:
		return "bad keyword reference"
	case ucode.OpField:
		field = int(c.fr.proc.plain[c.pc-1].a)
	}
	if base < 0 || base >= len(c.stk) {
		return in.describe(op, nil, field)
	}
	vals := c.stk[base:]
	if op == ucode.OpInvoke {
		vals = c.stk[base:max(c.sp, base+1)]
	}
	return in.describe(op, vals, field)
}

// describe describes an operation. Its operands follow vals[0], or for an
// invocation, a limitation, or scanning begin there.
func (in *Interp) describe(op ucode.Op, vals []Value, field int) string {
	arg := func(i int) string {
		if i >= len(vals) {
			return "?"
		}
		return in.show(vals[i], 0)
	}
	switch op {
	case ucode.OpInvoke:
		if len(vals) == 0 {
			return "?"
		}
		name := arg(0)
		if p, ok := vals[0].ref.(*Proc); ok {
			name = p.name
		}
		return name + "(" + in.showList(vals[1:]) + ")"
	case ucode.OpToby:
		return "{" + arg(1) + " to " + arg(2) + " by " + arg(3) + "}"
	case ucode.OpSubsc:
		return "{" + arg(1) + "[" + arg(2) + "]}"
	case ucode.OpSect:
		return "{" + arg(1) + "[" + arg(2) + ":" + arg(3) + "]}"
	case ucode.OpBscan:
		return "{" + arg(0) + " ? ..}"
	case ucode.OpCoact:
		return "{" + arg(1) + " @ " + arg(2) + "}"
	case ucode.OpApply:
		return arg(0) + " ! " + in.show(in.applyArg, 0)
	case ucode.OpCreate:
		return "{create ..}"
	case ucode.OpField:
		name := "field"
		if field >= 0 {
			name = in.fieldNames[field]
		}
		return "{" + arg(1) + " . " + name + "}"
	case ucode.OpLimit:
		return "limit counter: " + arg(0)
	case ucode.OpLlist:
		return "[ ... ]"
	}
	if op == ucode.OpNone || op >= ucode.NumOperators {
		return "?"
	}
	p := operators[op]
	if p.nparam >= 2 && op != ucode.OpBang && op != ucode.OpRandom {
		return "{" + arg(1) + " " + p.name + " " + arg(2) + "}"
	}
	return "{" + p.name + arg(1) + "}"
}

func (in *Interp) tracePrefix(src *procSource, pc int) {
	in.traceAt(src.find(pc))
}

func (in *Interp) traceAt(file string, line int) {
	if len(file) > 13 {
		file = file[len(file)-13:]
	}
	if line > 0 {
		in.diag("%-13s: %4d  ", file, line)
	} else {
		in.diag("             :       ")
	}
	in.diag("%s", strings.Repeat("| ", int(max(in.level, 0))))
}

func (in *Interp) traceCall(from *frame, pc int, f *frame) {
	var src *procSource
	if from != nil {
		src = from.proc.src
	}
	in.tracePrefix(src, pc)
	in.diag("%s(%s)\n", f.proc.name, in.showList(f.vars[:f.proc.nargs]))
}

// traceResult reports what became of procedure p, at pc in procedure at.
func (in *Interp) traceResult(p, at *Proc, pc int, what string, v *Value) {
	in.tracePrefix(at.src, pc)
	if v != nil {
		what += " " + in.show(*v, 0)
	}
	in.diag("%s %s\n", p.name, what)
}

func (in *Interp) traceSwitch(from, to *Coexpr, v Value, how string) {
	in.tracePrefix(from.fr.proc.src, from.pc-1)
	in.showSwitch(from.fr.proc.name, from, to, v, how)
}

func (in *Interp) showSwitch(proc string, from, to *Coexpr, v Value, how string) {
	in.diag("%s; co-expression_%d ", proc, from.id)
	switch how {
	case "@":
		in.diag(": %s @ ", in.show(v, 0))
	case "returned":
		in.diag("returned %s to ", in.show(v, 0))
	case "failed":
		in.diag("failed to ")
	}
	in.diag("co-expression_%d\n", to.id)
}

// appendChar adds a byte to an image, escaping it if necessary. q is the
// enclosing quote character, or 0.
func appendChar(b []byte, c, q byte) []byte {
	switch c {
	case '"', '\'':
		if c == q {
			b = append(b, '\\')
		}
		return append(b, c)
	case '\\':
		return append(b, '\\', '\\')
	case '\b':
		return append(b, '\\', 'b')
	case 0x7f:
		return append(b, '\\', 'd')
	case 0x1b:
		return append(b, '\\', 'e')
	case '\f':
		return append(b, '\\', 'f')
	case '\n':
		return append(b, '\\', 'n')
	case '\r':
		return append(b, '\\', 'r')
	case '\t':
		return append(b, '\\', 't')
	case '\v':
		return append(b, '\\', 'v')
	}
	if c >= ' ' && c < 0x7f {
		return append(b, c)
	}
	return fmt.Appendf(b, "\\x%02x", c)
}

// quoted returns an image of s. limit bounds the number of characters shown;
// there is no bound if it is negative.
func quoted(s string, q byte, limit int) string {
	more := limit >= 0 && len(s) > limit
	if more {
		s = s[:limit]
	}
	b := make([]byte, 0, len(s)+5)
	if q != 0 {
		b = append(b, q)
	}
	for i := 0; i < len(s); i++ {
		b = appendChar(b, s[i], q)
	}
	if more {
		b = append(b, "..."...)
	}
	if q != 0 {
		b = append(b, q)
	}
	return string(b)
}

func csetName(c *Cset) string {
	switch c.bits {
	case csLetters.bits:
		return "&letters"
	case csLcase.bits:
		return "&lcase"
	case csUcase.bits:
		return "&ucase"
	case csDigits.bits:
		return "&digits"
	case csAll.bits:
		return "&cset"
	case csASCII.bits:
		return "&ascii"
	}
	return ""
}

func bigImage(b *big.Int) string {
	const maxDigits = 30
	d := digits32(b)
	n := int64(float64(len(d)-1)*32*0.3010299956639812 +
		math.Log(float64(d[0]))*0.4342944819032518 + 0.5)
	if n >= maxDigits {
		return fmt.Sprintf("integer(~10^%d)", n)
	}
	return b.String()
}

func (p *Proc) image() string {
	switch p.kind {
	case kindProcedure:
		return "procedure " + p.name
	case kindRecord:
		return "record constructor " + p.name
	}
	return "function " + p.name
}

// image returns the result of image(v).
func image(v Value) string {
	switch r := v.ref.(type) {
	case nil:
		return "&null"
	case strPtr:
		return quoted(v.str(), '"', -1)
	case *big.Int:
		return bigImage(r)
	case *Cset:
		if n := csetName(r); n != "" {
			return n
		}
		return quoted(r.str(), '\'', -1)
	case *File:
		return r.image()
	case *Proc:
		return r.image()
	case *List:
		return fmt.Sprintf("list_%d(%d)", r.id, r.size)
	case *Set:
		return fmt.Sprintf("set_%d(%d)", r.id, r.size)
	case *Table:
		return fmt.Sprintf("table_%d(%d)", r.id, r.size)
	case *Record:
		return fmt.Sprintf("record %s_%d(%d)", r.con.name, r.id, len(r.vals))
	case *Coexpr:
		return fmt.Sprintf("co-expression_%d(%d)", r.id, r.size)
	}
	s, _ := toStr(v)
	return s
}

// show returns the more detailed but abbreviated image used in diagnostics.
// Structures inside other structures (depth > 0) are not expanded.
func (in *Interp) show(v Value, depth int) string {
	const stringLimit, listLimit = 16, 6
	switch r := v.ref.(type) {
	case strPtr:
		return quoted(v.str(), '"', stringLimit)
	case *Cset:
		if n := csetName(r); n != "" {
			return n
		}
		return quoted(r.str(), '\'', stringLimit)
	case *List:
		if depth > 0 && r.size > 0 {
			return image(v)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "list_%d = [", r.id)
		for i, x := range r.values() {
			n := int64(i) + 1
			if n <= listLimit/2 || n > r.size-listLimit/2 {
				b.WriteString(in.show(x, depth+1))
				if n < r.size {
					b.WriteByte(',')
				}
			} else if n == listLimit/2+1 {
				b.WriteString("...,")
			}
		}
		b.WriteByte(']')
		return b.String()
	case *Record:
		name := fmt.Sprintf("record %s_%d", r.con.name, r.id)
		if depth > 0 && len(r.vals) > 0 {
			return fmt.Sprintf("%s(%d)", name, len(r.vals))
		}
		s := make([]string, len(r.vals))
		for i, x := range r.vals {
			s[i] = in.show(x, depth+1)
		}
		return name + "(" + strings.Join(s, ",") + ")"
	case *subsRef:
		whole := in.deref(r.v)
		s := "&subject"
		if k, ok := r.v.ref.(kwTag); !ok || k != (kwTag{}) || r.v.n != kwSubject {
			s = in.show(whole, depth)
		}
		if r.len == 1 {
			s += fmt.Sprintf("[%d]", r.pos)
		} else {
			s += fmt.Sprintf("[%d+:%d]", r.pos, r.len)
		}
		if w, ok := whole.asStr(); ok && r.pos+r.len-1 <= int64(len(w)) {
			s += " = " + in.show(Str(w[r.pos-1:r.pos-1+r.len]), depth)
		}
		return s
	case *tableRef:
		return in.show(Value{r.t, 0}, depth) + "[" + in.show(r.key, depth) + "]"
	case kwTag:
		name := ""
		switch v.n {
		case kwRandom:
			name = "&random = "
		case kwTrace:
			name = "&trace = "
		case kwDump:
			name = "&dump = "
		case kwError:
			name = "&error = "
		case kwPos:
			name = "&pos = "
		case kwSubject:
			name = "&subject = "
		}
		return name + in.show(in.deref(v), depth)
	case *Value:
		return "(variable = " + in.show(*r, depth) + ")"
	case elemRef, fieldRef:
		return "(variable = " + in.show(in.deref(v), depth) + ")"
	}
	return image(v)
}
