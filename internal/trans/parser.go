package trans

import (
	"fmt"
	"strings"
)

// parser is the engine that yacc puts in tparse.c, in Go. It keeps yacc's error
// recovery, so the messages for a program with several mistakes are the same
// as those of the C translator.
type parser struct {
	*lexer
	syms symbols
	gen  *generator

	idFlag  int // what the identifiers of a declaration are
	idCount int
}

const (
	yyFlag    = -1000 // marks a state with only a default action
	yyErrCode = 256
)

// yyGoto returns the state to enter after reducing to nonterminal nt in state.
func yyGoto(state, nt int) int {
	if i := int(yypgo[nt]) + state + 1; i < len(yyact) {
		if next := int(yyact[i]); int(yychk[next]) == -nt {
			return next
		}
	}
	return int(yyact[yypgo[nt]])
}

// yyShift returns the state to enter after shifting tok in state, or -1.
func yyShift(state, tok int) int {
	i := int(yypact[state])
	if i <= yyFlag {
		return -1
	}
	if i += tok; i < 0 || i >= len(yyact) {
		return -1
	}
	if next := int(yyact[i]); int(yychk[next]) == tok {
		return next
	}
	return -1
}

// parse reads the whole program, generating code for each declaration.
func (p *parser) parse() {
	states := []int{0}
	vals := []*node{nil}
	errFlag := 0 // tokens still to be shifted before another error is reported
	tok := -1    // the lookahead token, or -1 if it hasn't been read
	var val *node

	push := func(state int) {
		states = append(states, state)
		vals = append(vals, val)
	}
	for {
		state := states[len(states)-1]
		if yypact[state] > yyFlag {
			if tok < 0 {
				tok = p.token()
			}
			if next := yyShift(state, tok); next >= 0 {
				tok = -1
				val = p.val
				push(next)
				if errFlag > 0 {
					errFlag--
				}
				continue
			}
		}
		rule := int(yydef[state])
		if rule == -2 {
			if tok < 0 {
				tok = p.token()
			}
			i := 0
			for yyexca[i] != -1 || int(yyexca[i+1]) != state {
				i += 2
			}
			for i += 2; yyexca[i] >= 0 && int(yyexca[i]) != tok; i += 2 {
			}
			if rule = int(yyexca[i+1]); rule < 0 {
				return // accept
			}
		}
		if rule == 0 {
			if errFlag == 3 { // nothing shifted since the last error
				if tok == 0 {
					return
				}
				tok = -1
				continue
			}
			if errFlag == 0 {
				p.syntaxError(tok, state)
			}
			errFlag = 3
			// Go back to a state in which an error is allowed for.
			for {
				if len(states) == 0 {
					return
				}
				if next := yyShift(states[len(states)-1], yyErrCode); next >= 0 {
					push(next)
					break
				}
				states = states[:len(states)-1]
				vals = vals[:len(vals)-1]
			}
			continue
		}

		// Reduce.
		n := int(yyr2[rule]) >> 1
		args := vals[len(vals)-n:]
		val = nil
		if n > 0 {
			val = args[0]
		}
		if yyr2[rule]&1 != 0 {
			val = p.reduce(rule, args, val)
		}
		states = states[:len(states)-n]
		vals = vals[:len(vals)-n]
		push(yyGoto(states[len(states)-1], int(yyr1[rule])))
	}
}

func (p *parser) syntaxError(tok, state int) {
	if tok == tokEOFX || p.val == nil {
		p.printf("File %s; unexpected end of file\n", p.loc.file)
		p.errors++
		p.noCode = true
		return
	}
	msg := syntaxErrors[state]
	if msg == "" {
		msg = "syntax error"
	}
	if p.val.loc.col != 0 {
		what := tokenWords[tok]
		switch tok {
		case tokIDENT, tokINTLIT, tokREALLIT, tokSTRINGLIT, tokCSETLIT:
			what, _, _ = strings.Cut(p.val.str, "\x00")
		}
		// Say what the token is even if it is an empty string.
		msg = fmt.Sprintf("\"%s\": %s", what, msg)
	}
	p.errorAt(p.loc.file, p.val.loc.line, "", msg)
}

// finish ends a procedure or record declaration.
func (p *parser) finish(emit func()) {
	if !p.noCode {
		emit()
	}
	p.noCode = false
	p.syms.locals.clear()
	p.syms.consts.clear()
}

// reduce carries out the action for a rule of the grammar. The rules are
// numbered as in tparse.c; x holds the values of the symbols, and val is the
// default value. See src/h/grammar.h and src/icont/tgrammar.c.
func (p *parser) reduce(rule int, x []*node, val *node) *node {
	empty := func() *node { return &node{kind: nEmpty} }
	switch rule {
	case 1: // program
		p.gen.globals(&p.syms)
	case 4: // record declaration
		p.finish(func() { p.gen.record(x[0].str, &p.syms) })
	case 5: // procedure declaration
		p.finish(func() { p.gen.procedure(x[0], &p.syms) })
	case 12: // invocable all
		if x[0].str != "all" {
			p.fatal("invalid operand to invocable", x[0].str)
		} else {
			p.syms.addInvocable("0")
		}
	case 13, 14: // invocable "name" [: n]
		// Operators are always invocable.
		if c := at(x[0].str, 0); isAlpha(c) || c == '_' {
			p.syms.addInvocable(x[0].str)
		}
	case 18, 19: // link
		p.syms.links = append(p.syms.links, x[0].str)
	case 20:
		p.idFlag = flagGlobal
	case 22, 27:
		p.idFlag = flagArgument
	case 36:
		p.idFlag = flagDynamic
	case 37:
		p.idFlag = flagStatic
	case 23: // record name(fields)
		p.declareGlobal(x[1].str, flagRecord|flagGlobal, p.idCount)
		return x[1]
	case 28: // procedure name(args)
		p.declareGlobal(x[1].str, flagProc|flagGlobal, p.idCount)
		return x[1]
	case 24, 29:
		p.idCount = 0
	case 31: // args[]
		p.idCount = -p.idCount
	case 32: // the first identifier of a list
		p.declare(x[0].str)
		p.idCount = 1
	case 33: // another one
		p.declare(x[2].str)
		p.idCount++
	case 26: // prochead ; locals initial procbody end
		return tree(nProc, x[0], x[0], x[3], x[4], x[5])
	case 38, 40, 42:
		return empty()
	case 39, 159: // initial e ;  { e }
		return x[1]
	case 41, 199: // e1 ; e2
		return tree(nSlist, x[1], x[0], x[2])

	case 45, 79: // e1 & e2
		return tree(nConj, x[1], x[1], x[0], x[2])
	case 47, 78: // e1 ? e2
		return tree(nScan, x[1], x[1], x[0], x[2])
	case 49, 50, 51, 52, // assignment
		87, 88, 89, 90, 91, 92, 93, 94, 95, 96, 97, 98, 99, 100, // comparison
		102, 103, // concatenation
		105, 106, 107, 108, 110, 111, 112, 113, 115: // arithmetic, etc.
		return tree(nBinop, x[1], x[1], x[0], x[2])
	case 53, 54, 55, 56, 57, 58, 59, 60, 61, 62, 63, 64, 65, 66, 67, 68, 69, 70,
		71, 72, 73, 74, 75, 76, 77:
		return tree(nAugop, x[1], x[1], x[0], x[2])
	case 80, 118: // e1 @ e2
		return tree(nActivat, x[1], x[1], x[2], x[0])
	case 82: // e1 to e2
		return tree(nTo, x[1], x[0], x[2])
	case 83: // e1 to e2 by e3
		return tree(nToBy, x[1], x[0], x[2], x[4])
	case 85: // e1 | e2
		return tree(nAlt, x[1], x[0], x[2])
	case 117: // e1 \ e2
		return tree(nLimit, x[0], x[0], x[2])
	case 119: // e1 ! e2
		return tree(nApply, x[1], x[0], x[2])
	case 121: // @e
		return tree(nActivat, x[0], x[0], x[1], empty())
	case 122: // not e
		return tree(nNot, x[1], x[1])
	case 123, 124, 125: // |e  ||e  |||e
		return tree(nBar, x[1], x[1])
	case 126, 127, 128, 129, 130, 131, 132, 133, 134, 135, 136, 137, 138, 139,
		140, 141, 142, 143, 144:
		return tree(nUnop, x[0], x[0], x[1])

	case 154:
		return tree(nCreate, x[0], x[1])
	case 155: // an identifier
		x[0].val = p.syms.locals.add(x[0].str, 0)
	case 156:
		return tree(nNext, x[0])
	case 157:
		return tree(nBreak, x[0], x[1])
	case 158: // (e1, ..., en)
		if x[1] != nil && x[1].kind == nElist {
			return tree(nInvok, x[0], empty(), x[1])
		}
		return x[1]
	case 160: // [e1, ..., en]
		return tree(nList, x[0], x[1])
	case 161: // e[e1, ..., en]
		return subscript(x[0], x[1], x[2])
	case 162: // e{}
		return tree(nInvok, x[1], x[0], tree(nList, x[1], empty()))
	case 163: // e{e1, ..., en}
		return tree(nInvok, x[1], x[0], tree(nList, x[1], x[2]))
	case 164: // e(e1, ..., en)
		return tree(nInvok, x[1], x[0], x[2])
	case 165: // e.name
		return tree(nField, x[1], x[0], x[2])
	case 166: // &fail
		return &node{kind: nKey, loc: x[0].loc, str: "fail"}
	case 167: // &name
		if !keywords[x[1].str] {
			p.fatal("invalid keyword", x[1].str)
		}
		return &node{kind: nKey, loc: x[0].loc, str: x[1].str}

	case 168, 170, 172, 174, 177: // while, until, every, suspend; repeat
		return tree(nLoop, x[0], x[0], x[1], empty())
	case 169, 171, 173, 178: // the same with do
		return tree(nLoop, x[0], x[0], x[1], x[3])
	case 175: // fail
		return tree(nRet, x[0], x[0], empty())
	case 176: // return e
		return tree(nRet, x[0], x[0], x[1])
	case 179: // if e1 then e2
		return tree(nIf, x[0], x[1], x[3], empty())
	case 180: // if e1 then e2 else e3
		return tree(nIf, x[0], x[1], x[3], x[5])
	case 181: // case e of { ... }
		return tree(nCase, x[0], x[1], x[4])
	case 183: // clause ; clause
		return tree(nClist, x[1], x[0], x[2])
	case 184, 185: // default : e  e1 : e2
		return tree(nCcls, x[1], x[0], x[2])
	case 187: // e1 , e2
		return tree(nElist, x[1], x[0], x[2])
	case 188: // the first argument in e{...}
		return tree(nCreate, x[0], x[0])
	case 189: // another one
		return tree(nElist, x[1], x[0], tree(nCreate, x[1], x[2]))

	case 190:
		x[0].val = p.syms.consts.add(x[0].str, flagInt)
	case 191:
		x[0].val = p.syms.consts.add(x[0].str, flagReal)
	case 192:
		x[0].val = p.syms.consts.add(x[0].str, flagStr)
	case 193:
		x[0].val = p.syms.consts.add(x[0].str, flagCset)
	case 194: // e1[e2:e3], etc.
		return tree(nSect, x[3], x[3], x[0], x[2], x[4])
	}
	return val
}

// subscript makes the tree for a[e1, ..., en], which means a[e1]...[en].
func subscript(a, bracket, e *node) *node {
	if e != nil && e.kind == nElist {
		return tree(nBinop, bracket, bracket, subscript(a, bracket, e.kids[0]), e.kids[1])
	}
	return tree(nBinop, bracket, bracket, a, e)
}

func (p *parser) declareGlobal(name string, flag, nargs int) {
	i, ok := p.syms.globals.index[symbolKey{name, 0}]
	if !ok {
		i = p.syms.globals.add(name, 0)
	} else if p.syms.globals.list[i].flag&^flagGlobal != 0 {
		p.fatal("inconsistent redeclaration", name)
		return
	}
	g := &p.syms.globals.list[i]
	g.flag |= flag
	g.nargs = nargs
}

// declare adds an identifier to the declaration that is being parsed.
func (p *parser) declare(name string) {
	if p.idFlag == flagGlobal {
		p.syms.globals.list[p.syms.globals.add(name, 0)].flag |= flagGlobal
		return
	}
	if i, ok := p.syms.locals.index[symbolKey{name, 0}]; !ok {
		p.syms.locals.list[p.syms.locals.add(name, 0)].flag = p.idFlag
	} else if p.syms.locals.list[i].flag == p.idFlag {
		p.fatal("redeclared identifier", name)
	} else {
		p.fatal("inconsistent redeclaration", name)
	}
}
