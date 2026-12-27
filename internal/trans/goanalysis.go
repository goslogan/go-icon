package trans

import (
	"slices"

	"github.com/goslogan/go-icon/internal/ucode"
)

// This file answers questions about expressions that decide what Go code they
// need. When the answer isn't certain, it errs towards the more general code.

// builtinGenerators lists the functions that can be resumed.
var builtinGenerators = map[string]bool{
	"bal": true, "find": true, "function": true, "key": true, "move": true,
	"seq": true, "tab": true, "upto": true,
}

// keywordGenerators lists the keywords that produce more than one result.
var keywordGenerators = map[string]bool{
	"allocated": true, "collections": true, "features": true, "regions": true, "storage": true,
}

// keywordVars lists the keywords that are variables.
var keywordVars = map[string]string{
	"subject": "kwSubject", "pos": "kwPos", "random": "kwRandom", "progname": "kwProgname", "dump": "kwDump",
	"trace": "kwTrace", "error": "kwError",
	"eventcode": "kwEventcode", "eventsource": "kwEventsource", "eventvalue": "kwEventvalue",
}

// keywordConsts lists the keywords whose values never change.
var keywordConsts = map[string]bool{
	"ascii": true, "cset": true, "digits": true, "e": true, "lcase": true, "letters": true,
	"phi": true, "pi": true, "ucase": true, "version": true,
}

// keywordValues lists the other keywords that always have a value.
var keywordValues = map[string]bool{
	"clock": true, "current": true, "date": true, "dateline": true, "errout": true, "host": true,
	"input": true, "level": true, "main": true, "output": true, "source": true, "time": true,
}

// symbolOf says what an identifier means in the current procedure.
type goSymbol struct {
	goName string // the Go variable
	local  bool   // it is a dynamic local or an argument
	global *goGlobal
}

type goGlobal struct {
	ucode.Global
	varName  string // the Go variable that holds its value
	callName string // the Go function, or for others the variable that holds the *Proc
	varUsed  bool
	callUsed bool
	assigned bool // it might not keep its initial value
}

// callee returns the global that n refers to, if calling n is sure to call
// that procedure, function, or record constructor.
func (g *goGen) callee(n *node) *goGlobal {
	if n.kind != nId {
		return nil
	}
	s := g.symbol(n.str)
	if s.global == nil || s.global.assigned || s.global.Kind == ucode.GlobalVar {
		return nil
	}
	return s.global
}

// argList returns the arguments of a call or the elements of a list.
func argList(n *node) []*node {
	switch n.kind {
	case nEmpty:
		return nil
	case nElist:
		var l []*node
		for _, k := range n.kids {
			if k.kind == nElist {
				l = append(l, argList(k)...)
			} else {
				l = append(l, k)
			}
		}
		return l
	}
	return []*node{n}
}

// alternatives returns the operands of a | b | ...
func alternatives(n *node) []*node {
	if n.kind != nAlt {
		return []*node{n}
	}
	return append(alternatives(n.kids[0]), alternatives(n.kids[1])...)
}

// clauses returns the clauses of a case expression, and the default one.
func clauses(n *node) (list []*node, def *node) {
	switch n.kind {
	case nClist:
		list, def = clauses(n.kids[0])
		l, d := clauses(n.kids[1])
		if d != nil {
			def = d
		}
		list = append(list, l...)
	case nCcls:
		if n.kids[0].kind == nRes && n.kids[0].val == tokDEFAULT {
			return nil, n.kids[1]
		}
		return []*node{n}, nil
	}
	return
}

// selected returns the index of the argument that a call with a constant integer
// in place of a procedure selects, or -1 if that is out of range. ok is false if
// it isn't such a call. (e1, ..., en) selects the last.
func selected(n *node) (i int, ok bool) {
	args := len(argList(n.kids[1]))
	switch f := n.kids[0]; f.kind {
	case nEmpty:
		return args - 1, true
	case nInt:
		c := ucode.IntConst(f.str)
		if c.Kind != ucode.ConstInt || c.Int < 1 || c.Int > int64(args) {
			return -1, c.Kind == ucode.ConstInt
		}
		return int(c.Int) - 1, true
	}
	return 0, false
}

func isAssignment(tok int) bool {
	switch tok {
	case tokASSIGN, tokREVASSIGN, tokSWAP, tokREVSWAP:
		return true
	}
	return false
}

// single reports whether n produces at most one result, and does nothing if it
// is resumed.
func (g *goGen) single(n *node) bool {
	all := func(l ...*node) bool {
		for _, k := range l {
			if !g.single(k) {
				return false
			}
		}
		return true
	}
	switch n.kind {
	case nEmpty, nId, nInt, nReal, nStr, nCset, nNot, nRet, nBreak, nNext, nCreate:
		return true
	case nKey:
		return !keywordGenerators[n.str]
	case nInvok:
		args := argList(n.kids[1])
		if _, ok := selected(n); ok {
			return all(args...)
		}
		f := g.callee(n.kids[0])
		return f != nil && !(f.Kind == ucode.GlobalProc && g.suspends[f.Name]) && !(f.Kind == ucode.GlobalBuiltin && builtinGenerators[f.Name]) && all(args...)
	case nBinop, nAugop:
		op := n.kids[0].val
		return op != tokREVASSIGN && op != tokREVSWAP && all(n.kids[1:]...)
	case nConj, nSect, nScan, nActivat:
		return all(n.kids[1:]...)
	case nUnop:
		switch n.kids[0].val {
		case tokBANG, tokNMEQ, tokSEQ, tokEQUIV, tokNMNE, tokSNE, tokNEQUIV:
			return false
		}
		return g.single(n.kids[1])
	case nField:
		return g.single(n.kids[0])
	case nIf:
		return all(n.kids[1:]...)
	case nList:
		return all(argList(n.kids[0])...)
	case nSlist:
		return g.single(n.kids[1])
	case nCase:
		list, def := clauses(n.kids[1])
		for _, c := range list {
			if !g.single(c.kids[1]) {
				return false
			}
		}
		return def == nil || g.single(def)
	case nLoop:
		return g.breaksSingle(n.kids[1]) && g.breaksSingle(n.kids[2])
	}
	return false
}

// breaksSingle reports whether every break in n has a single result.
func (g *goGen) breaksSingle(n *node) bool {
	if n.kind == nBreak && !g.single(n.kids[0]) {
		return false
	}
	for _, k := range n.kids {
		if !g.breaksSingle(k) {
			return false
		}
	}
	return true
}

// pure reports whether n has at most one result, and evaluating it doesn't
// change anything.
func pure(n *node) bool {
	kids := n.kids
	switch n.kind {
	case nEmpty, nId, nInt, nReal, nStr, nCset:
		return true
	case nKey:
		return !keywordGenerators[n.str]
	case nBinop:
		if isAssignment(kids[0].val) {
			return false
		}
		return pure(kids[1]) && pure(kids[2])
	case nSect:
		return pure(kids[1]) && pure(kids[2]) && pure(kids[3])
	case nField:
		return pure(kids[0])
	case nUnop:
		switch kids[0].val {
		case tokDOT, tokBACKSLASH, tokSLASH, tokPLUS, tokUNION, tokTILDE, tokMINUS, tokDIFF, tokSTAR, tokINTER:
			return pure(kids[1])
		}
	}
	return false
}

func allPure(l []*node) bool {
	for _, n := range l {
		if !pure(n) {
			return false
		}
	}
	return true
}

// variables calls found with each identifier in n that might be assigned to, or
// have part of its value assigned to. asVar says that n itself might be.
func (g *goGen) variables(n *node, asVar bool, found func(*node)) {
	kids := n.kids
	walk := func(k *node, asVar bool) { g.variables(k, asVar, found) }
	switch n.kind {
	case nId:
		if asVar {
			found(n)
		}
	case nBinop:
		switch op := kids[0].val; op {
		case tokASSIGN, tokREVASSIGN:
			walk(kids[1], true)
			walk(kids[2], false)
		case tokSWAP, tokREVSWAP:
			walk(kids[1], true)
			walk(kids[2], true)
		default:
			walk(kids[1], asVar && op == tokLBRACK)
			walk(kids[2], false)
		}
	case nAugop:
		walk(kids[1], true)
		walk(kids[2], false)
	case nActivat:
		walk(kids[1], false)
		walk(kids[2], true)
	case nScan:
		walk(kids[1], kids[0].val == tokAUGQMARK)
		walk(kids[2], asVar && kids[0].val != tokAUGQMARK)
	case nCreate:
		walk(kids[0], true)
	case nConj:
		walk(kids[1], kids[0].val == tokAUGAND)
		walk(kids[2], asVar && kids[0].val != tokAUGAND)
	case nInvok:
		_, sel := selected(n)
		argVar := sel && asVar || !sel && g.callee(kids[0]) == nil
		walk(kids[0], false)
		for _, a := range argList(kids[1]) {
			walk(a, argVar)
		}
	case nUnop:
		switch kids[0].val {
		case tokBACKSLASH, tokSLASH, tokBANG, tokQMARK:
			walk(kids[1], asVar)
		default:
			walk(kids[1], false)
		}
	case nSect:
		walk(kids[1], asVar)
		walk(kids[2], false)
		walk(kids[3], false)
	case nField:
		walk(kids[0], false)
	case nLimit, nCcls, nIf, nAlt, nBar, nSlist, nClist, nCase:
		for _, k := range kids {
			walk(k, asVar)
		}
	case nRet, nBreak:
		for _, k := range kids {
			walk(k, true)
		}
	case nProc:
		for _, k := range kids[1:] {
			walk(k, false)
		}
	case nLoop:
		walk(kids[1], kids[0].val == tokSUSPEND)
		walk(kids[2], false)
	default:
		for _, k := range kids {
			walk(k, false)
		}
	}
}

// changes reports whether the local variable called name might be assigned to in n.
func (g *goGen) changes(n *node, name string) bool {
	key := changeKey{n, name}
	c, ok := g.changed[key]
	if !ok {
		g.variables(n, false, func(id *node) { c = c || id.str == name })
		c = c || g.uses.variable
		g.changed[key] = c
	}
	return c
}

type changeKey struct {
	n    *node
	name string
}

// canSuspend reports whether there is a suspend expression in n.
func canSuspend(n *node) bool {
	return n.kind == nLoop && n.kids[0].val == tokSUSPEND || slices.ContainsFunc(n.kids, canSuspend)
}

// returnsRef reports whether a procedure might return a reference to a variable.
func (g *goGen) returnsRef(n *node) bool {
	if (n.kind == nRet || n.kind == nLoop && n.kids[0].val == tokSUSPEND) && g.maybeRef(n.kids[1]) {
		return true
	}
	for _, k := range n.kids {
		if g.returnsRef(k) {
			return true
		}
	}
	return false
}

// maybeRef reports whether an expression that is returned might be a reference.
func (g *goGen) maybeRef(n *node) bool {
	kids := n.kids
	any := func(l ...*node) bool {
		for _, k := range l {
			if g.maybeRef(k) {
				return true
			}
		}
		return false
	}
	switch n.kind {
	case nEmpty, nInt, nReal, nStr, nCset, nList, nTo, nToBy, nNot, nCreate:
		return false
	case nId:
		return !g.symbol(n.str).local
	case nKey:
		return keywordVars[n.str] != ""
	case nBinop:
		switch op := kids[0].val; {
		case op == tokLBRACK:
			return true
		case isAssignment(op):
			return any(kids[1])
		}
		return false
	case nAugop:
		return any(kids[1])
	case nScan:
		if kids[0].val == tokAUGQMARK {
			return any(kids[1])
		}
		return any(kids[2])
	case nConj:
		return any(kids[1:]...)
	case nSlist:
		return any(kids[1])
	case nAlt, nLimit, nBar:
		return any(kids...)
	case nIf:
		return any(kids[1:]...)
	case nUnop:
		switch kids[0].val {
		case tokBACKSLASH, tokSLASH:
			return any(kids[1])
		case tokBANG, tokQMARK:
			return true
		}
		return false
	case nInvok:
		if _, ok := selected(n); ok {
			return any(argList(kids[1])...)
		}
		f := g.callee(kids[0])
		return f == nil || f.Kind == ucode.GlobalProc && g.refs[f.Name] || f.Kind == ucode.GlobalBuiltin && f.Name == "variable"
	}
	return true
}

// uses says which features a program uses that need extra code everywhere.
type uses struct {
	trace    bool // &trace
	errorKw  bool // &error
	frames   bool // display, name, or variable
	variable bool
}

func (g *goGen) findUses(n *node) {
	switch n.kind {
	case nKey:
		switch n.str {
		case "trace":
			g.uses.trace = true
		case "error":
			g.uses.errorKw = true
		}
	case nStr: // which could be given to variable
		switch n.str {
		case "&trace":
			g.uses.trace = true
		case "&error":
			g.uses.errorKw = true
		}
	case nField:
		g.findUses(n.kids[0])
		return
	case nId:
		if s := g.symbol(n.str); s.global != nil && s.global.Kind == ucode.GlobalBuiltin {
			switch n.str {
			case "variable":
				g.uses.variable, g.uses.frames = true, true
			case "display", "name":
				g.uses.frames = true
			}
		}
	case nProc:
		for _, k := range n.kids[1:] {
			g.findUses(k)
		}
		return
	}
	for _, k := range n.kids {
		g.findUses(k)
	}
}

// hasLocation reports whether n is an operation that sets the position in the
// program. This follows the translator to ucode, which decides what an error
// message says.
func hasLocation(n *node) bool {
	switch n.kind {
	case nKey, nActivat, nApply, nAugop, nBinop, nCreate, nField, nInvok, nLimit, nList, nRet, nScan, nSect, nTo, nToBy, nUnop:
		return true
	case nConj:
		return n.kids[0].val == tokAUGAND
	case nLoop:
		return n.kids[0].val == tokSUSPEND
	}
	return false
}

// elsewhere reports whether any of the expressions has an operation that isn't on
// the current line.
func (g *goGen) elsewhere(l []*node) bool {
	for _, n := range l {
		if hasLocation(n) && !sameLine(n.loc, g.loc) || g.elsewhere(n.kids) {
			return true
		}
	}
	return false
}

// lastOperation returns the operation in n that comes last in the program, or nil.
// That is where a loop has got to when it tries for another result.
func (g *goGen) lastOperation(n *node) *node {
	kids := n.kids
	switch n.kind {
	case nLoop:
		if k := g.lastOperation(kids[2]); k != nil {
			return k
		} else if hasLocation(n) {
			return n
		}
		return g.lastOperation(kids[1])
	case nLimit:
		if k := g.lastOperation(kids[0]); k != nil {
			return k
		}
		return n
	}
	if hasLocation(n) {
		return n
	}
	for _, k := range slices.Backward(kids) {
		if k := g.lastOperation(k); k != nil {
			return k
		}
	}
	return nil
}
