package trans

import (
	"bytes"
	"fmt"
	"strconv"
)

// generator writes ucode. It follows src/icont/tcode.c.
type generator struct {
	*report
	opt    *Options
	u1, u2 bytes.Buffer
	procs  []*Procedure

	nextLabel int
	loops     []loop
	cases     []caseState
	creates   int // depth of nesting in create expressions

	last location // that was written
}

type loop struct {
	nextLabel, breakLabel int
	marks                 int  // expression frames to remove before leaving
	every                 bool // next is reached by failure, not by a jump
}

type caseState struct {
	end int // label
	def *node
}

func (g *generator) emit(op string)            { fmt.Fprintf(&g.u1, "\t%s\n", op) }
func (g *generator) emitInt(op string, n int)  { fmt.Fprintf(&g.u1, "\t%s\t%d\n", op, n) }
func (g *generator) emitStr(op, s string)      { fmt.Fprintf(&g.u1, "\t%s\t%s\n", op, s) }
func (g *generator) emitJump(op string, l int) { fmt.Fprintf(&g.u1, "\t%s\tL%d\n", op, l) }
func (g *generator) label(l int)               { fmt.Fprintf(&g.u1, "lab L%d\n", l) }

// labels allocates n labels and returns the first.
func (g *generator) labels(n int) int {
	l := g.nextLabel
	g.nextLabel += n
	return l
}

func (g *generator) loop() *loop { return &g.loops[len(g.loops)-1] }

func (g *generator) fatal(n *node, msg string) { g.errorAt(n.loc.file, n.loc.line, "", msg) }

func (g *generator) setFile(n *node) {
	if f := n.loc.file; f != "" && f != g.last.file {
		g.last.file = f
		g.emitStr("filen", f)
	}
}

func (g *generator) setLine(n *node) {
	if n.loc.line != g.last.line || n.loc.col != g.last.col {
		g.last.line, g.last.col = n.loc.line, n.loc.col
		g.emitInt("line", n.loc.line)
		g.emitInt("colm", n.loc.col)
	}
}

func (g *generator) setLoc(n *node) {
	g.setFile(n)
	g.setLine(n)
}

// record writes a record declaration.
func (g *generator) record(name string, syms *symbols) {
	fmt.Fprintf(&g.u2, "record\t%s,%d\n", name, len(syms.locals.list))
	for i, f := range syms.locals.list {
		fmt.Fprintf(&g.u2, "\t%d,%s\n", i, f.name)
	}
}

// globals writes the declarations that concern the whole file.
func (g *generator) globals(syms *symbols) {
	impl := "local"
	if g.opt.Undeclared {
		impl = "error"
	}
	fmt.Fprintf(&g.u2, "impl\t%s\n", impl)
	if g.opt.Trace {
		g.u2.WriteString("trace\n")
	}
	for _, name := range syms.links {
		fmt.Fprintf(&g.u2, "link\t%s.u1\n", name)
	}
	for _, name := range syms.invocable {
		fmt.Fprintf(&g.u2, "invocable\t%s\n", name)
	}
	fmt.Fprintf(&g.u2, "global\t%d\n", len(syms.globals.list))
	for i, s := range syms.globals.list {
		fmt.Fprintf(&g.u2, "\t%d,%06o,%s,%d\n", i, s.flag, s.name, s.nargs)
	}
}

// procedure writes the code for a procedure.
func (g *generator) procedure(n *node, syms *symbols) {
	g.nextLabel = 1
	g.loops = append(g.loops[:0], loop{})
	g.cases = g.cases[:0]
	g.creates = 0
	name := n.kids[0].str
	g.procs = append(g.procs, &Procedure{name, n})
	fmt.Fprintf(&g.u1, "proc %s\n", name)
	g.setFile(n)
	for i, s := range syms.locals.list {
		fmt.Fprintf(&g.u1, "\tlocal\t%d,%06o,%s\n", i, s.flag, s.name)
	}
	for i, s := range syms.consts.list {
		fmt.Fprintf(&g.u1, "\tcon\t%d,%06o", i, s.flag)
		switch s.flag {
		case flagInt:
			fmt.Fprintf(&g.u1, ",%d,%s", len(s.name), s.name)
		case flagReal:
			fmt.Fprintf(&g.u1, ",%s", s.name)
		default:
			g.u1.WriteByte(',')
			g.u1.WriteString(strconv.Itoa(len(s.name)))
			for _, c := range []byte(s.name) {
				g.u1.Write([]byte{',', '0' + c>>6, '0' + c>>3&7, '0' + c&7})
			}
		}
		g.u1.WriteByte('\n')
	}
	g.emit("declend")
	g.setLine(n)
	if initial := n.kids[1]; initial.kind != nEmpty {
		l := g.labels(1)
		g.emitJump("init", l)
		g.emitJump("mark", l)
		g.expr(initial)
		g.emit("unmark")
		g.label(l)
	}
	if body := n.kids[2]; body.kind != nEmpty {
		g.expr(body)
	}
	g.setLoc(n.kids[3])
	g.emit("pfail")
	g.emit("end")
	if !g.opt.Silent {
		g.printf("  %s\n", name)
	}
}

// marked generates code for n, which is evaluated inside an expression frame.
func (g *generator) marked(n *node) {
	g.loop().marks++
	g.expr(n)
	g.loop().marks--
}

// args generates code for a list of expressions and returns its length.
func (g *generator) args(n *node) int {
	switch n.kind {
	case nEmpty:
		return 0
	case nElist:
		return g.elements(n.kids[0]) + g.elements(n.kids[1])
	}
	g.expr(n)
	return 1
}

// elements is like args, but an empty expression counts as a null value.
func (g *generator) elements(n *node) int {
	if n.kind == nElist {
		return g.args(n)
	}
	g.expr(n)
	return 1
}

// expr generates code for an expression.
func (g *generator) expr(n *node) {
	kids := n.kids
	switch n.kind {
	case nEmpty:
		g.emit("pnull")
	case nId:
		g.emitInt("var", n.val)
	case nInt:
		g.emitInt("int", n.val)
	case nReal:
		g.emitInt("real", n.val)
	case nStr:
		g.emitInt("str", n.val)
	case nCset:
		g.emitInt("cset", n.val)
	case nKey:
		g.setLoc(n)
		g.emitStr("keywd", n.str)

	case nActivat:
		aug := kids[0].val == tokAUGAT
		if aug {
			g.emit("pnull")
		}
		g.expr(kids[2])
		if aug {
			g.emit("sdup")
		}
		g.expr(kids[1])
		g.setLoc(n)
		g.emit("coact")
		if aug {
			g.emit("asgn")
		}
	case nAlt:
		l := g.labels(2)
		g.emitJump("mark", l)
		g.marked(kids[0])
		g.emit("esusp")
		g.emitJump("goto", l+1)
		g.label(l)
		g.expr(kids[1])
		g.label(l + 1)
	case nApply:
		g.expr(kids[0])
		g.expr(kids[1])
		g.emitInt("invoke", -1)
	case nAugop, nBinop:
		g.emit("pnull")
		g.expr(kids[1])
		if n.kind == nAugop {
			g.emit("dup")
		}
		g.expr(kids[2])
		g.setLoc(n)
		g.emit(binaryOps[kids[0].val])
		if n.kind == nAugop {
			g.emit("asgn")
		}
	case nBar:
		l := g.labels(1)
		g.label(l)
		g.emit("mark0")
		g.marked(kids[0])
		g.emitJump("chfail", l)
		g.emit("esusp")
	case nBreak:
		g.breakExpr(n)
	case nCase:
		l := g.labels(1)
		g.cases = append(g.cases, caseState{end: l})
		g.emit("mark0")
		g.marked(kids[0])
		g.emit("eret")
		g.expr(kids[1])
		if def := g.cases[len(g.cases)-1].def; def != nil {
			g.emit("pop")
			g.expr(def)
		} else {
			g.emit("efail")
		}
		g.label(l)
		g.cases = g.cases[:len(g.cases)-1]
	case nClist:
		g.expr(kids[0])
		g.expr(kids[1])
	case nCcls:
		c := &g.cases[len(g.cases)-1]
		if kids[0].kind == nRes && kids[0].val == tokDEFAULT {
			if c.def != nil {
				g.fatal(n, "more than one default clause")
			} else {
				c.def = kids[1]
			}
			break
		}
		end := c.end
		l := g.labels(1)
		g.emitJump("mark", l)
		g.loop().marks++
		g.emit("ccase")
		g.expr(kids[0])
		g.setLoc(n)
		g.emit("eqv")
		g.loop().marks--
		g.emit("unmark")
		g.emit("pop")
		g.expr(kids[1])
		g.emitJump("goto", end)
		g.label(l)
	case nConj:
		aug := kids[0].val == tokAUGAND
		if aug {
			g.emit("pnull")
		}
		g.expr(kids[1])
		if !aug {
			g.emit("pop")
		}
		g.expr(kids[2])
		if aug {
			g.setLoc(n)
			g.emit("asgn")
		}
	case nCreate:
		// The expression can't break out of a loop that it is in.
		saved := *g.loop()
		g.loop().nextLabel, g.loop().breakLabel = 0, 0
		g.creates++
		l := g.labels(3)
		g.emitJump("goto", l+2)
		g.label(l)
		g.emit("pop")
		g.emitJump("mark", l+1)
		g.marked(kids[0])
		g.setLoc(n)
		g.emit("coret")
		g.emit("efail")
		g.label(l + 1)
		g.emit("cofail")
		g.emitJump("goto", l+1)
		g.label(l + 2)
		g.emitJump("create", l)
		g.creates--
		*g.loop() = saved
	case nField:
		g.emit("pnull")
		g.expr(kids[0])
		g.setLoc(n)
		g.emitStr("field", kids[1].str)
	case nIf:
		if kids[2].kind == nEmpty {
			g.emit("mark0")
			g.marked(kids[0])
			g.emit("unmark")
			g.expr(kids[1])
			break
		}
		l := g.labels(2)
		g.emitJump("mark", l)
		g.marked(kids[0])
		g.emit("unmark")
		g.expr(kids[1])
		g.emitJump("goto", l+1)
		g.label(l)
		g.expr(kids[2])
		g.label(l + 1)
	case nInvok:
		if kids[0].kind != nEmpty {
			g.expr(kids[0])
		} else {
			g.emit("pushn1") // (e1, ..., en) means -1(e1, ..., en)
		}
		nargs := g.args(kids[1])
		g.setLoc(n)
		g.emitInt("invoke", nargs)
	case nLimit:
		g.expr(kids[1])
		g.setLoc(n)
		g.emit("limit")
		g.marked(kids[0])
		g.emit("lsusp")
	case nList:
		g.emit("pnull")
		size := g.args(kids[0])
		g.setLoc(n)
		g.emitInt("llist", size)
	case nLoop:
		g.loopExpr(n)
	case nNext:
		l := g.loop()
		if l.nextLabel <= 0 {
			g.fatal(n, "invalid context for next")
			break
		}
		if !l.every {
			for i := 1; i < l.marks; i++ {
				g.emit("unmark")
			}
		}
		g.emitJump("goto", l.nextLabel)
	case nNot:
		l := g.labels(1)
		g.emitJump("mark", l)
		g.marked(kids[0])
		g.emit("unmark")
		g.emit("efail")
		g.label(l)
		g.emit("pnull")
	case nRet:
		if g.creates > 0 {
			g.fatal(n, "invalid context for return or fail")
		}
		if kids[0].val != tokFAIL {
			l := g.labels(1)
			g.emitJump("mark", l)
			g.marked(kids[1])
			g.setLoc(n)
			g.emit("pret")
			g.label(l)
		}
		g.setLoc(n)
		g.emit("pfail")
	case nScan:
		aug := kids[0].val == tokAUGQMARK
		if aug {
			g.emit("pnull")
		}
		g.expr(kids[1])
		if aug {
			g.emit("sdup")
		}
		g.setLoc(n)
		g.emit("bscan")
		g.expr(kids[2])
		g.setLoc(n)
		g.emit("escan")
		if aug {
			g.emit("asgn")
		}
	case nSect:
		op := kids[0].val
		g.emit("pnull")
		g.expr(kids[1])
		g.expr(kids[2])
		if op == tokPCOLON || op == tokMCOLON {
			g.emit("dup")
		}
		g.expr(kids[3])
		g.setLoc(kids[0])
		if op == tokPCOLON {
			g.emit("plus")
		} else if op == tokMCOLON {
			g.emit("minus")
		}
		g.setLoc(n)
		g.emit("sect")
	case nSlist:
		l := g.labels(1)
		g.emitJump("mark", l)
		g.marked(kids[0])
		g.emit("unmark")
		g.label(l)
		g.expr(kids[1])
	case nTo, nToBy:
		g.emit("pnull")
		for _, k := range kids {
			g.expr(k)
		}
		if n.kind == nTo {
			g.emit("push1")
		}
		g.setLoc(n)
		g.emit("toby")
	case nUnop:
		ops := unaryOps[kids[0].val]
		for range ops {
			g.emit("pnull")
		}
		g.expr(kids[1])
		g.setLoc(n)
		for _, op := range ops {
			g.emit(op)
		}
	default:
		panic(fmt.Sprintf("trans: unexpected node type %d", n.kind))
	}
}

func (g *generator) breakExpr(n *node) {
	l := *g.loop()
	if l.breakLabel <= 0 {
		g.fatal(n, "invalid context for break")
		return
	}
	for range l.marks {
		g.emit("unmark")
	}
	// The expression is evaluated outside the loop.
	depth := len(g.loops)
	g.loops = g.loops[:depth-1]
	g.expr(n.kids[0])
	g.loops = append(g.loops, l)
	g.emitJump("goto", l.breakLabel)
}

func (g *generator) loopExpr(n *node) {
	control, body := n.kids[1], n.kids[2]
	push := func(l loop) {
		l.marks = 1
		g.loops = append(g.loops, l)
	}
	op := n.kids[0].val
	switch op {
	case tokEVERY, tokSUSPEND:
		if op == tokSUSPEND && g.creates > 0 {
			g.fatal(n, "invalid context for suspend")
		}
		l := g.labels(2)
		push(loop{nextLabel: l, breakLabel: l + 1, every: true})
		g.emit("mark0")
		g.expr(control)
		if op == tokSUSPEND {
			g.setLoc(n)
			g.emit("psusp")
		}
		g.emit("pop")
		if body.kind != nEmpty {
			g.emit("mark0")
			g.loop().every = false
			g.marked(body)
			g.emit("unmark")
		}
		g.label(l)
		g.emit("efail")
		g.label(l + 1)
	case tokREPEAT:
		l := g.labels(3)
		push(loop{nextLabel: l + 1, breakLabel: l + 2})
		g.label(l)
		g.emitJump("mark", l)
		g.expr(control)
		g.label(l + 1)
		g.emit("unmark")
		g.emitJump("goto", l)
		g.label(l + 2)
	case tokWHILE:
		l := g.labels(3)
		push(loop{nextLabel: l + 1, breakLabel: l + 2})
		g.label(l)
		g.emit("mark0")
		g.expr(control)
		if body.kind != nEmpty {
			g.emit("unmark")
			g.emitJump("mark", l)
			g.expr(body)
		}
		g.label(l + 1)
		g.emit("unmark")
		g.emitJump("goto", l)
		g.label(l + 2)
	case tokUNTIL:
		l := g.labels(4)
		push(loop{nextLabel: l + 2, breakLabel: l + 3})
		g.label(l)
		g.emitJump("mark", l+1)
		g.expr(control)
		g.emit("unmark")
		g.emit("efail")
		g.label(l + 1)
		g.emitJump("mark", l)
		g.expr(body)
		g.label(l + 2)
		g.emit("unmark")
		g.emitJump("goto", l)
		g.label(l + 3)
	}
	g.loops = g.loops[:len(g.loops)-1]
}

// binaryOps gives the instruction for each binary operator, augmented or not.
var binaryOps = map[int]string{
	tokASSIGN: "asgn", tokREVASSIGN: "rasgn", tokSWAP: "swap", tokREVSWAP: "rswap",
	tokLBRACK: "subsc",
	tokCARET:  "power", tokAUGCARET: "power",
	tokCONCAT: "cat", tokAUGCONCAT: "cat",
	tokDIFF: "diff", tokAUGDIFF: "diff",
	tokEQUIV: "eqv", tokAUGEQUIV: "eqv",
	tokINTER: "inter", tokAUGINTER: "inter",
	tokLCONCAT: "lconcat", tokAUGLCONCAT: "lconcat",
	tokSEQ: "lexeq", tokAUGSEQ: "lexeq",
	tokSGE: "lexge", tokAUGSGE: "lexge",
	tokSGT: "lexgt", tokAUGSGT: "lexgt",
	tokSLE: "lexle", tokAUGSLE: "lexle",
	tokSLT: "lexlt", tokAUGSLT: "lexlt",
	tokSNE: "lexne", tokAUGSNE: "lexne",
	tokMINUS: "minus", tokAUGMINUS: "minus",
	tokMOD: "mod", tokAUGMOD: "mod",
	tokNEQUIV: "neqv", tokAUGNEQUIV: "neqv",
	tokNMEQ: "numeq", tokAUGNMEQ: "numeq",
	tokNMGE: "numge", tokAUGNMGE: "numge",
	tokNMGT: "numgt", tokAUGNMGT: "numgt",
	tokNMLE: "numle", tokAUGNMLE: "numle",
	tokNMLT: "numlt", tokAUGNMLT: "numlt",
	tokNMNE: "numne", tokAUGNMNE: "numne",
	tokPLUS: "plus", tokAUGPLUS: "plus",
	tokSLASH: "div", tokAUGSLASH: "div",
	tokSTAR: "mult", tokAUGSTAR: "mult",
	tokUNION: "unions", tokAUGUNION: "unions",
}

// unaryOps gives the instructions for each prefix operator. The lexical
// analyzer takes a sequence of operators like ~=== as a single one, so there can
// be several, in the order in which they apply.
var unaryOps = map[int][]string{
	tokDOT:       {"value"},
	tokBACKSLASH: {"nonnull"},
	tokBANG:      {"bang"},
	tokCARET:     {"refresh"},
	tokPLUS:      {"number"},
	tokUNION:     {"number", "number"},
	tokTILDE:     {"compl"},
	tokNMNE:      {"tabmat", "compl"},
	tokSNE:       {"tabmat", "tabmat", "compl"},
	tokNEQUIV:    {"tabmat", "tabmat", "tabmat", "compl"},
	tokMINUS:     {"neg"},
	tokDIFF:      {"neg", "neg"},
	tokNMEQ:      {"tabmat"},
	tokSEQ:       {"tabmat", "tabmat"},
	tokEQUIV:     {"tabmat", "tabmat", "tabmat"},
	tokSTAR:      {"size"},
	tokINTER:     {"size", "size"},
	tokQMARK:     {"random"},
	tokSLASH:     {"null"},
}
