package trans

import (
	"fmt"
	"slices"
	"strings"

	"github.com/goslogan/go-icon/internal/ucode"
)

// arithmetic gives the runtime's name for each operator that always succeeds.
var arithmetic = map[string]string{
	"plus": "Add", "minus": "Sub", "mult": "Mul", "div": "Div", "mod": "Mod", "power": "Power",
	"cat": "Concat", "lconcat": "ListConcat", "unions": "Union", "inter": "Inter", "diff": "Diff",
	"number": "Number", "neg": "Neg", "compl": "Compl", "size": "Size",
}

var comparisons = map[int]string{
	tokNMEQ: "NumEq", tokNMNE: "NumNe", tokNMLT: "NumLt", tokNMLE: "NumLe", tokNMGT: "NumGt", tokNMGE: "NumGe",
	tokSEQ: "StrEq", tokSNE: "StrNe", tokSLT: "StrLt", tokSLE: "StrLe", tokSGT: "StrGt", tokSGE: "StrGe",
	tokEQUIV: "Same", tokNEQUIV: "NotSame",
	tokAUGNMEQ: "NumEq", tokAUGNMNE: "NumNe", tokAUGNMLT: "NumLt", tokAUGNMLE: "NumLe", tokAUGNMGT: "NumGt", tokAUGNMGE: "NumGe",
	tokAUGSEQ: "StrEq", tokAUGSNE: "StrNe", tokAUGSLT: "StrLt", tokAUGSLE: "StrLe", tokAUGSGT: "StrGt", tokAUGSGE: "StrGe",
	tokAUGEQUIV: "Same", tokAUGNEQUIV: "NotSame",
}

func (g *goGen) identifier(n *node) operand {
	s := g.symbol(n.str)
	if s.global != nil {
		s.global.varUsed = true
	}
	return operand{code: s.goName, variable: true, local: s.local}
}

// expr writes code for n, in which k writes what to do with each result. k is
// called at most once.
func (g *goGen) expr(n *node, w want, k func(operand)) {
	g.inExpr++
	defer func() { g.inExpr-- }()
	kids := n.kids
	if hasLocation(n) {
		// What k writes belongs to the expression that this is part of.
		outer, after := g.loc, k
		g.loc = n.loc
		k = func(o operand) {
			if o.compound && !sameLine(n.loc, outer) {
				o = g.hold(o)
			}
			loc := g.loc
			g.loc = outer
			after(o)
			g.loc = loc
		}
		defer func() { g.loc = outer }()
	}
	asRef := w >= wantLate
	partWant := max(w, wantValue) // of an operand that the result can be part of

	switch n.kind {
	case nEmpty, nInt, nReal, nStr:
		g.result(operand{code: constant(n)}, w, k)
	case nCset:
		g.result(operand{code: g.cset(n.str)}, w, k)
	case nId:
		if w == wantNone {
			k(operand{})
			return
		}
		g.result(g.identifier(n), w, k)
	case nKey:
		g.keywordExpr(n, w, k)

	case nBinop:
		if isAssignment(kids[0].val) {
			k = g.returned(kids[1], w, k)
		}
		switch op := kids[0].val; op {
		case tokASSIGN:
			g.assignment(kids[1], kids[2], w, k)
		case tokREVASSIGN:
			g.operands(kids[1:], []want{wantRef, wantValue}, func(v []operand) {
				if v[0].variable {
					old := g.temp("t")
					g.emit("%s := %s", old, v[0].code)
					g.emit("%s = %s", v[0].code, v[1].value())
					g.result(v[0], w, k)
					g.emit("%s = %s", v[0].code, old)
					return
				}
				g.iterate(fmt.Sprintf("in.AssignUndo(%s, %s)", v[0].code, v[1].value()), true, w, k)
			})
		case tokSWAP, tokREVSWAP:
			g.operands(kids[1:], []want{wantRef, wantRef}, func(v []operand) {
				if v[0].variable && v[1].variable {
					a, b := v[0].code, v[1].code
					if op == tokSWAP {
						g.emit("%s, %s = %s, %s", a, b, b, a)
						g.result(v[0], w, k)
						return
					}
					x, y := g.temp("t"), g.temp("t")
					g.emit("%s := %s", x, a)
					g.emit("%s := %s", y, b)
					g.emit("%s, %s = %s, %s", a, b, y, x)
					g.result(v[0], w, k)
					g.emit("%s, %s = %s, %s", a, b, x, y)
					return
				}
				if op == tokREVSWAP {
					g.iterate(fmt.Sprintf("in.SwapUndo(%s, %s)", v[0].reference(), v[1].reference()), true, w, k)
					return
				}
				v[0] = g.hold(v[0])
				g.open("if in.Swap(%s, %s)", v[0].reference(), v[1].reference())
				v[0].ref = !v[0].variable
				g.result(v[0], w, k)
				g.close("")
			})
		case tokLBRACK:
			g.operands(kids[1:], []want{partWant, wantValue}, func(v []operand) {
				if asRef {
					g.maybe(fmt.Sprintf("in.IndexRef(%s, %s)", g.partOf(v[0], w), v[1].value()), true, w, k)
				} else {
					g.maybe(fmt.Sprintf("in.Index(%s, %s)", v[0].value(), v[1].value()), false, w, k)
				}
			})
		default:
			g.values(func(v []operand) { g.binary(op, v[0], v[1], w, k) }, kids[1:]...)
		}
	case nAugop:
		k = g.returned(kids[1], w, k)
		if w == wantNone && isSubscript(kids[1]) && g.simple(kids[2]) {
			// The value of the element isn't needed after it has been changed.
			target := kids[1]
			g.operands([]*node{target.kids[1], target.kids[2]}, []want{wantRef, wantValue}, func(v []operand) {
				if !v[0].variable {
					v[0] = g.hold(v[0])
				}
				i := g.hold(v[1])
				g.maybe(fmt.Sprintf("in.Index(%s, %s)", v[0].value(), i.value()), false, wantValue, func(x operand) {
					g.expr(kids[2], wantValue, func(y operand) {
						g.binary(kids[0].val, x, y, wantValue, func(x operand) { g.setIndex(v[0], i.value(), x.value(), k) })
					})
				})
			})
			return
		}
		g.operands(kids[1:], []want{wantRef, wantValue}, func(v []operand) {
			target := g.hold(v[0])
			target.ref = !target.variable
			g.binary(kids[0].val, target, v[1], wantValue, func(x operand) {
				g.store(target, x.value(), w, k)
			})
		})
	case nConj:
		if kids[0].val == tokAUGAND {
			k = g.returned(kids[1], w, k)
			g.assignment(kids[1], kids[2], w, k)
			return
		}
		g.expr(kids[1], wantNone, func(operand) { g.expr(kids[2], w, k) })

	case nUnop:
		g.unary(unaryOps[kids[0].val], kids[1], w, k)
	case nSect:
		op := kids[0].val
		g.operands(kids[1:], []want{partWant, wantValue, wantValue}, func(v []operand) {
			i, j := v[1].value(), v[2].value()
			part := func(j string) {
				if asRef {
					g.maybe(fmt.Sprintf("in.SectionRef(%s, %s, %s)", g.partOf(v[0], w), i, j), true, w, k)
				} else {
					g.maybe(fmt.Sprintf("in.Section(%s, %s, %s)", v[0].value(), i, j), false, w, k)
				}
			}
			if op != tokCOLON {
				v[1] = g.hold(v[1])
				i = v[1].value()
				f := "Add"
				if op == tokMCOLON {
					f = "Sub"
				}
				g.give(fmt.Sprintf("in.%s(%s, %s)", f, i, j), false, wantValue, func(o operand) { part(o.code) })
				return
			}
			part(j)
		})
	case nField:
		id, ok := g.fields[kids[1].str]
		field := fmt.Sprintf("%d", id)
		if !ok {
			field = "-1"
		}
		field += " /* " + kids[1].str + " */"
		g.values(func(v []operand) {
			if asRef {
				g.give(fmt.Sprintf("in.FieldRef(%s, %s)", v[0].value(), field), true, w, k)
				return
			}
			g.give(fmt.Sprintf("in.Field(%s, %s)", v[0].value(), field), false, w, k)
		}, kids[0])
	case nTo:
		g.values(func(v []operand) { g.iterate("in.To("+valueList(v)+")", false, w, k) }, kids...)
	case nToBy:
		g.values(func(v []operand) { g.iterate("in.ToBy("+valueList(v)+")", false, w, k) }, kids...)
	case nList:
		list := argList(kids[0])
		g.values(func(v []operand) {
			if w == wantNone {
				g.emit("in.List(%s)", valueList(v)) // lists are numbered
			}
			g.result(operand{code: "in.List(" + valueList(v) + ")", compound: true}, w, k)
		}, list...)

	case nInvok:
		g.invocation(n, w, k)
	case nApply:
		g.values(func(v []operand) {
			g.each("in.InvokeList("+valueList(v)+")", true, w, k)
		}, kids...)

	case nAlt:
		g.alternation(n, w, k)
	case nBar:
		got := g.name("got")
		g.open("for")
		g.emit("%s := false", got)
		g.expr(kids[0], w, func(o operand) {
			g.emit("%s = true", got)
			k(o)
		})
		g.open("if !%s", got)
		g.emit("break")
		g.close("")
		g.close("")
	case nLimit:
		g.expr(kids[1], wantValue, func(o operand) {
			left := g.name("n")
			g.open("if %s := in.Limit(%s); %[1]s > 0", left, o.value())
			end := g.labelled("goto ", g.name("L"))
			g.block(g.capture(func() {
				g.expr(kids[0], w, func(o operand) {
					g.emit("%s--", left)
					k(o)
					g.open("if %s == 0", left)
					g.jump(end)
					g.close("")
				})
			}), end)
			g.close("")
		})
	case nNot:
		g.cond(kids[0], nil, func() { g.result(operand{code: "rt.Null"}, w, k) })
	case nIf:
		if kids[2].kind == nEmpty {
			// One result at most comes from the condition.
			if g.single(kids[0]) {
				g.expr(kids[0], wantNone, func(operand) { g.expr(kids[1], w, k) })
				return
			}
			g.cond(kids[0], func() { g.expr(kids[1], w, k) }, nil)
			return
		}
		g.merge(g.single(n), w, k, func(k func(operand)) {
			g.cond(kids[0], func() { g.expr(kids[1], w, k) }, func() { g.expr(kids[2], w, k) })
		})
	case nCase:
		g.merge(g.single(n), w, k, func(k func(operand)) {
			g.caseOf(n, func(n *node) { g.expr(n, w, k) })
		})
	case nSlist:
		g.stmt(kids[0])
		g.expr(kids[1], w, k)
	case nLoop:
		g.merge(g.single(n), w, k, func(k func(operand)) {
			g.loop(n, func(n *node) { g.expr(n, w, k) })
		})

	case nNext:
		if l := g.loops[len(g.loops)-1]; !l.control {
			g.jump(l.next)
		}
	case nBreak:
		// The operand is evaluated outside the loop.
		l := g.loops[len(g.loops)-1]
		scans := g.scans
		g.endScans(l.brk.scans)
		g.scans = scans[:min(len(scans), l.brk.scans)]
		g.loops = g.loops[:len(g.loops)-1]
		l.result(kids[0])
		g.loops = append(g.loops, l)
		g.jump(l.brk)
		g.scans = scans
	case nRet:
		if kids[0].val == tokFAIL {
			g.ret("rt.Null", "false")
			return
		}
		depth, sure := g.depth, false
		g.first(kids[1], wantRet, true, func(o operand) {
			if len(g.scans) > 0 {
				o = g.hold(o) // its value can depend on &subject and &pos
			}
			sure = sure || g.depth == depth
			g.ret(o.code, "true")
		})
		if !sure {
			g.ret("rt.Null", "false")
		}

	case nActivat:
		g.activation(n, w, k)
	case nCreate:
		g.create(n, w, k)
	case nScan:
		if kids[0].val == tokAUGQMARK {
			k = g.returned(kids[1], w, k)
			g.expr(kids[1], wantRef, func(o operand) {
				target := g.hold(o)
				g.scan(target.value(), kids[2], wantValue, func(x operand) { g.store(target, x.value(), w, k) })
			})
			return
		}
		g.expr(kids[1], wantValue, func(o operand) { g.scan(o.value(), kids[2], w, k) })
	default:
		panic(fmt.Sprintf("trans: unexpected node type %d", n.kind))
	}
}

// returned deals with the result of an assignment that is returned from the
// procedure. If it might refer to a local variable, it has to be dereferenced.
func (g *goGen) returned(target *node, w want, k func(operand)) func(operand) {
	if w != wantRet {
		return k
	}
	if g.uses.variable {
		return derefLocals(g.allLocals(), k) // any of them could be meant
	}
	var locals []string
	g.variables(target, true, func(n *node) {
		if s := g.symbol(n.str); s.local && !slices.Contains(locals, "&"+s.goName) {
			locals = append(locals, "&"+s.goName)
		}
	})
	return derefLocals(locals, k)
}

// allLocals returns references to all the local variables of the procedure.
func (g *goGen) allLocals() []string {
	var list []string
	for _, name := range g.proc.Locals {
		list = append(list, "&"+g.locals[name].goName)
	}
	return list
}

// derefLocals returns a function that dereferences references to local variables
// before it calls k.
func derefLocals(locals []string, k func(operand)) func(operand) {
	if locals == nil {
		return k
	}
	return func(o operand) {
		if o.ref {
			o = operand{code: fmt.Sprintf("in.DerefLocal(%s, %s)", o.code, strings.Join(locals, ", ")), ref: true, compound: true}
		}
		k(o)
	}
}

// assignment writes target := n.
func (g *goGen) assignment(target, n *node, w want, k func(operand)) {
	if w == wantNone && isSubscript(target) && n.kind != nBinop && g.simple(n) {
		// n can't be an operation, which mustn't be tried if there is no such element.
		g.operands([]*node{target.kids[1], target.kids[2], n}, []want{wantRef, wantValue, wantValue}, func(v []operand) {
			g.setIndex(v[0], v[1].value(), v[2].value(), k)
		})
		return
	}
	g.operands([]*node{target, n}, []want{wantRef, wantValue}, func(v []operand) {
		t := v[0]
		if w != wantNone {
			t = g.hold(t)
		}
		g.store(t, v[1].value(), w, k)
	})
}

func isSubscript(n *node) bool { return n.kind == nBinop && n.kids[0].val == tokLBRACK }

// simple reports whether evaluating n has no effect on anything else, always
// succeeds, and doesn't need a statement.
func (g *goGen) simple(n *node) bool {
	switch n.kind {
	case nInt, nReal, nStr, nCset, nId:
		return true
	case nBinop:
		return !g.uses.errorKw && !g.uses.trace && arithmetic[binaryOps[n.kids[0].val]] != "" && sameLine(n.loc, g.loc) &&
			g.simple(n.kids[1]) && g.simple(n.kids[2])
	}
	return false
}

// setIndex writes x[i] := value. That is quicker than making a reference to x[i].
func (g *goGen) setIndex(x operand, i, value string, k func(operand)) {
	call := fmt.Sprintf("in.SetIndex(%s, %s, %s)", x.reference(), i, value)
	if x.variable {
		call = fmt.Sprintf("in.SetIndexVar(&%s, %s, %s)", x.code, i, value)
	}
	g.depth++
	l := g.capture(func() { k(operand{}) })
	g.depth--
	if len(l) == 0 {
		g.emit("%s", call)
		return
	}
	g.open("if %s", call)
	g.out = append(g.out, l...)
	g.close("")
}

// store assigns a value to a variable, which is the result.
func (g *goGen) store(target operand, value string, w want, k func(operand)) {
	if target.variable {
		g.emit("%s = %s", target.code, value)
		g.result(target, w, k)
		return
	}
	target.ref = true
	g.depth++
	l := g.capture(func() { g.result(target, w, k) })
	g.depth--
	if len(l) == 0 {
		g.emit("in.Assign(%s, %s)", target.code, value)
		return
	}
	g.open("if in.Assign(%s, %s)", target.code, value)
	g.out = append(g.out, l...)
	g.close("")
}

// binary writes an operation on two values. op can be an augmented assignment
// operator, which stands for the operator that it is made from.
func (g *goGen) binary(op int, a, b operand, w want, k func(operand)) {
	c := comparisons[op]
	if c == "" {
		f := arithmetic[binaryOps[op]]
		g.give(fmt.Sprintf("in.%s(%s, %s)", f, a.value(), b.value()), false, w, k)
		return
	}
	same := strings.HasSuffix(c, "Same")
	if w == wantNone || same {
		if same && w != wantNone {
			b = g.hold(b)
		}
		g.open("if in.%s(%s, %s)", c, a.value(), b.value())
		g.result(operand{code: b.value(), compound: true}, w, k)
		g.close("")
		return
	}
	g.maybe(fmt.Sprintf("in.Compare(%s, rt.%s, %s)", a.value(), c, b.value()), false, w, k)
}

// unary writes the operations ops, in order, on n.
func (g *goGen) unary(ops []string, n *node, w want, k func(operand)) {
	last := len(ops) - 1
	op := ops[last]
	arg := func(w want, k func(operand)) {
		if last == 0 {
			g.expr(n, w, k)
		} else {
			g.unary(ops[:last], n, w, k)
		}
	}
	switch op {
	case "nonnull", "null":
		not := ""
		if op == "nonnull" {
			not = "!"
		}
		if w == wantNone {
			arg(wantValue, func(o operand) {
				g.open("if %s%s.IsNull()", not, o.value())
				k(operand{})
				g.close("")
			})
			return
		}
		arg(w, func(o operand) {
			o = g.hold(o)
			g.open("if %s%s.IsNull()", not, o.value())
			g.result(o, w, k)
			g.close("")
		})
	case "bang":
		pw := w
		if w == wantNone || w == wantValue {
			pw = wantLate // assigning to a string changes what is generated
		}
		arg(pw, func(o operand) {
			if o.variable && w <= wantValue {
				g.iterate("in.ValuesVar(&"+o.code+")", false, w, k)
			} else if w <= wantValue {
				g.iterate("in.Values("+g.partOf(o, pw)+")", false, w, k)
			} else {
				g.iterate("in.Elements("+g.partOf(o, pw)+")", true, w, k)
			}
		})
	case "random":
		if w < wantLate {
			arg(wantValue, func(o operand) { g.maybe("in.Random("+o.value()+")", true, w, k) })
			return
		}
		arg(w, func(o operand) { g.maybe("in.Random("+g.partOf(o, w)+")", true, w, k) })
	case "tabmat":
		arg(wantValue, func(o operand) { g.iterate("in.TabMatch("+o.value()+")", false, w, k) })
	case "value":
		arg(wantValue, func(o operand) { g.result(operand{code: o.value(), compound: true}, w, k) })
	case "refresh":
		arg(wantValue, func(o operand) { g.give("in.Refresh("+o.value()+")", false, w, k) })
	default:
		arg(wantValue, func(o operand) {
			g.give(fmt.Sprintf("in.%s(%s)", arithmetic[op], o.value()), false, w, k)
		})
	}
}

func (g *goGen) keywordExpr(n *node, w want, k func(operand)) {
	name := n.str
	switch {
	case name == "fail":
	case name == "null":
		g.result(operand{code: "rt.Null"}, w, k)
	case name == "line":
		g.result(operand{code: fmt.Sprintf("rt.Int(%d)", n.loc.line)}, w, k)
	case name == "file":
		g.result(operand{code: fmt.Sprintf("rt.Str(%q)", n.loc.file)}, w, k)
	case w == wantNone && (keywordVars[name] != "" || keywordConsts[name] || keywordValues[name]):
		k(operand{})
	case keywordVars[name] != "":
		g.result(operand{code: g.keyword(name, "KeywordVar"), ref: true}, w, k)
	case keywordConsts[name]:
		g.result(operand{code: g.keyword(name, "KeywordConst")}, w, k)
	case keywordValues[name]:
		g.result(operand{code: fmt.Sprintf("in.KeywordValue(%q)", name), compound: true}, w, k)
	case keywordGenerators[name]:
		g.each(fmt.Sprintf("in.KeywordResults(%q)", name), false, w, k)
	default:
		g.maybe(fmt.Sprintf("in.Keyword(%q)", name), true, w, k)
	}
}

// scanFunctions gives the runtime's name for functions that have a special version
// for examining &subject, or changing &pos.
var scanFunctions = map[string]string{
	"any": "Any", "find": "Find", "many": "Many", "match": "Match", "move": "Move", "tab": "Tab", "upto": "Upto",
}

func (g *goGen) invocation(n *node, w want, k func(operand)) {
	f, args := n.kids[0], argList(n.kids[1])
	if i, ok := selected(n); ok {
		wants := make([]want, len(args))
		if i >= 0 {
			wants[i] = w
		}
		g.operands(args, wants, func(v []operand) {
			if i >= 0 {
				g.result(v[i], w, k)
			}
		})
		return
	}

	p := g.callee(f)
	if p == nil {
		// It might be an integer, or a function that needs references.
		if w == wantRet && g.uses.variable {
			k = derefLocals(g.allLocals(), k)
		}
		wants := make([]want, len(args)+1)
		wants[0] = wantValue
		for i := range args {
			wants[i+1] = wantRef
			if w == wantRet {
				wants[i+1] = wantRet
			}
		}
		g.operands(append([]*node{f}, args...), wants, func(v []operand) {
			s := v[0].value()
			for _, o := range v[1:] {
				s += ", " + o.reference()
			}
			g.each("in.Invoke("+s+")", true, w, k)
		})
		return
	}

	p.callUsed = true
	if p.Kind == ucode.GlobalBuiltin && (p.Name == "name" || p.Name == "variable") {
		wants := make([]want, len(args))
		for i := range wants {
			if i == 0 {
				wants[i] = wantValue
				if p.Name == "name" {
					wants[i] = wantRef
				}
			}
		}
		if p.Name == "variable" && w == wantRet {
			k = derefLocals(g.allLocals(), k)
		}
		g.operands(args, wants, func(v []operand) {
			s := ""
			if len(v) > 0 && p.Name == "name" {
				s = ", " + v[0].reference()
			} else if len(v) > 0 {
				s = ", " + v[0].value()
			}
			g.maybe("in.Call("+p.callName+s+")", p.Name == "variable", w, k)
		})
		return
	}
	if p.Kind != ucode.GlobalProc {
		g.values(func(v []operand) {
			if name := scanFunctions[p.Name]; name != "" && p.Kind == ucode.GlobalBuiltin && len(v) == 1 {
				call := "in." + name + "(" + v[0].value() + ")"
				if builtinGenerators[p.Name] {
					g.iterate(call, false, w, k)
				} else {
					g.maybe(call, false, w, k)
				}
				return
			}
			call := "in.Call"
			if builtinGenerators[p.Name] && p.Kind == ucode.GlobalBuiltin {
				call = "in.CallAll"
			}
			call += "(" + p.callName
			if len(v) > 0 {
				call += ", " + valueList(v)
			}
			call += ")"
			if strings.HasPrefix(call, "in.CallAll") {
				g.iterate(call, false, w, k)
			} else {
				g.maybe(call, false, w, k)
			}
		}, args...)
		return
	}

	// Supply missing arguments, and evaluate extra ones.
	nparam := g.params[p.Name]
	fixed := nparam
	if nparam < 0 {
		fixed = -nparam - 1
	}
	wants := make([]want, len(args))
	for i := range wants {
		if i < fixed || nparam < 0 {
			wants[i] = wantValue
		}
	}
	g.operands(args, wants, func(v []operand) {
		s := []string{"in"}
		for i := range fixed {
			if i < len(v) {
				s = append(s, v[i].value())
			} else {
				s = append(s, "rt.Null")
			}
		}
		if nparam < 0 {
			var rest []operand
			if len(v) > fixed {
				rest = v[fixed:]
			}
			s = append(s, "in.List("+valueList(rest)+")")
		}
		call := fmt.Sprintf("%s(%s)", p.callName, strings.Join(s, ", "))
		if g.suspends[p.Name] {
			g.each(call, g.refs[p.Name], w, k)
		} else {
			g.maybe(call, g.refs[p.Name], w, k)
		}
	})
}

// scan writes subject ? n.
func (g *goGen) scan(subject string, n *node, w want, k func(operand)) {
	env := g.name("scan")
	g.emit("%s := in.Scan(%s)", env, subject)
	if g.uses.errorKw {
		g.open("if _, ok := in.Check(rt.Null); ok")
		defer g.close("")
	}
	inner := w
	if w == wantValue {
		inner = wantLate // it might be &subject itself, which means the outer one
	}
	outside := g.scans
	g.scans = append(slices.Clip(outside), env)
	g.expr(n, inner, func(o operand) {
		o = g.hold(o)
		// The result is used in the outer environment.
		inside := g.scans
		g.scans = outside
		l := g.capture(func() { g.result(o, w, k) })
		g.scans = inside
		if len(l) > 0 {
			g.emit("in.SwitchScan(&%s)", env)
			g.out = append(g.out, l...)
			g.emit("in.SwitchScan(&%s)", env)
		}
	})
	g.scans = outside
	g.emit("in.EndScan(&%s)", env)
}

// activation writes v @ c or v @:= c.
func (g *goGen) activation(n *node, w want, k func(operand)) {
	aug := n.kids[0].val == tokAUGAT
	wants := []want{wantRet, wantValue}
	if aug {
		wants[0] = wantRef
		k = g.returned(n.kids[2], w, k)
	}
	g.operands([]*node{n.kids[2], n.kids[1]}, wants, func(v []operand) {
		if !aug {
			g.maybe(fmt.Sprintf("in.Activate(%s, %s)", v[0].code, v[1].value()), true, w, k)
			return
		}
		target := g.hold(v[0])
		target.ref = !target.variable
		g.maybe(fmt.Sprintf("in.Activate(%s, %s)", target.value(), v[1].value()), true, wantValue, func(x operand) {
			g.store(target, x.value(), w, k)
		})
	})
}

// create writes a create expression. It has its own copy of the local variables
// that it mentions.
func (g *goGen) create(n *node, w want, k func(operand)) {
	var vars []string
	var mentions func(n *node)
	mentions = func(n *node) {
		if n.kind == nId {
			if s := g.symbol(n.str); s.local && !slices.Contains(vars, s.goName) {
				vars = append(vars, s.goName)
			}
		}
		kids := n.kids
		if n.kind == nField {
			kids = kids[:len(kids)-1] // the last is the field's name
		}
		for _, k := range kids {
			mentions(k)
		}
	}
	mentions(n.kids[0])
	nargs := g.proc.NArgs()
	for i, name := range g.proc.Locals {
		// The arguments are needed for tracebacks.
		if s := g.locals[name].goName; (i < nargs || g.uses.frames) && !slices.Contains(vars, s) {
			vars = append(vars, s)
		}
	}

	lits, loops, scans, root := g.lits, g.loops, g.scans, g.root
	g.lits, g.loops, g.scans, g.root = nil, nil, nil, n
	g.depth += 2
	l := g.capture(func() {
		g.expr(n.kids[0], wantRet, func(o operand) {
			g.open("if !yield(%s)", o.code)
			g.emit("return")
			g.close("")
		})
		if g.uses.trace {
			g.at()
		}
	})
	g.depth -= 2
	g.lits, g.loops, g.scans, g.root = lits, loops, scans, root

	param := "saved"
	if vars == nil {
		param = "_"
	}
	t := ""
	if w != wantNone {
		t = g.temp("t")
		t += " := "
	}
	g.open("%sin.Create(func(%s []rt.Value) rt.Results", t, param)
	if vars != nil {
		from := make([]string, len(vars))
		for i := range vars {
			from[i] = fmt.Sprintf("saved[%d]", i)
		}
		g.emit("%s := %s", strings.Join(vars, ", "), strings.Join(from, ", "))
		for _, v := range vars {
			g.emit("_ = %s", v)
		}
	}
	g.open("return func(yield func(rt.Value) bool)")
	if nargs > 0 {
		var args []string
		for _, name := range g.proc.Locals[:nargs] {
			args = append(args, g.locals[name].goName)
		}
		g.open("defer func()")
		g.open("if in.Unwinding()")
		g.emit("in.Args(%s)", strings.Join(args, ", "))
		g.close("")
		g.close("()")
	}
	if g.uses.frames {
		g.emit("%s", g.frame(func(name string) string { return g.locals[name].goName }))
	}
	g.out = append(g.out, l...)
	g.close("")
	t = strings.TrimSuffix(t, " := ")
	g.close(strings.Join(append([]string{""}, vars...), ", ") + ")" + litEnd + t)
	g.result(operand{code: t}, w, k)
}

func (g *goGen) alternation(n *node, w want, k func(operand)) {
	alts := alternatives(n)
	var consts []string
	one := true
	for _, a := range alts {
		if c := constant(a); c != "" {
			consts = append(consts, c)
		}
		one = one && g.single(a)
	}
	switch {
	case len(consts) == len(alts) && w != wantNone:
		t := g.temp("t")
		g.open("for _, %s := range [...]rt.Value{%s}", t, strings.Join(consts, ", "))
		g.result(operand{code: t}, w, k)
		g.close("")
	case one:
		// Try each in turn.
		alt := g.name("alt")
		g.open("for %s := range %d", alt, len(alts))
		g.merge(true, w, k, func(k func(operand)) {
			g.emit("switch %s {", alt)
			for i, a := range alts {
				g.clause(fmt.Sprintf("case %d", i), func() { g.expr(a, w, k) })
			}
			g.emit("}")
		})
		g.close("")
	default:
		g.merge(false, w, k, func(k func(operand)) {
			for _, a := range alts {
				g.expr(a, w, k)
			}
		})
	}
}
