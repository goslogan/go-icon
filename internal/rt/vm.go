package rt

import (
	"github.com/goslogan/go-icon/internal/ucode"
)

// Goal-directed evaluation works as in the C interpreter, with one change of
// representation. The C version keeps values and frame markers on one stack;
// here they are on two, and each mark records the height the value stack had
// when the mark was made. Discarding a mark, and everything above it, is a
// matter of cutting both stacks back.
//
// When an expression suspends, the values that its context will need are
// copied above the new generator mark, so the originals are still there to be
// used again if the generator is resumed.
//
// Built-in generators are objects rather than suspended C calls, so the
// interpreter never calls itself, and a co-expression switch just selects a
// different pair of stacks.

type markKind uint8

const (
	markExpr    markKind = iota // expression frame
	markBuiltin                 // suspended built-in
	markScan                    // suspended bscan or escan, which need cleanup
	markExprGen                 // suspended expression
	markProc                    // suspended procedure
)

const (
	pcFail = -1 // propagate failure to the enclosing expression frame
	pcQuit = -2 // leave the program
)

type mark struct {
	kind     markKind
	sp       int32 // height of the value stack below this mark
	pc       int32 // where to continue on failure or resumption
	efp, gfp int32 // saved registers
	gen      generator
	frame    *frame
}

// scanEnv is a saved scanning environment.
type scanEnv struct {
	subject Value
	pos     int64
}

// scanGen is a suspended bscan (entering a scan) or escan (leaving one).
type scanGen struct {
	env   *scanEnv
	frame *frame
	enter bool
}

func (g *scanGen) resume(in *Interp) (Value, signal) {
	g.unwind(in, g.frame)
	return fail()
}

// unwind restores the scanning environment when the generator is resumed or
// discarded. It does nothing if the procedure it belongs to is not the current
// one, because then the environment was already switched when that procedure
// suspended.
func (g *scanGen) unwind(in *Interp, cur *frame) {
	if g.frame != cur {
		return
	}
	if g.enter {
		in.subject, in.pos = g.env.subject, g.env.pos
		if cur.scan == g.env {
			cur.scan = nil
		}
		return
	}
	in.swapScan(g.env)
	if cur.scan == nil {
		cur.scan = g.env
	}
}

func (in *Interp) swapScan(e *scanEnv) {
	in.subject, e.subject = e.subject, in.subject
	in.pos, e.pos = e.pos, in.pos
}

// maxStack bounds the value stack of a co-expression, so that runaway
// recursion is reported as an error rather than exhausting memory.
const maxStack = 8 << 20

// maxLevel bounds procedure depth for the same reason.
const maxLevel = 2 << 20

type runMode uint8

const (
	runMain   runMode = iota // invoke main, which is on the stack with nargs arguments
	runStart                 // begin a call from Go
	runResume                // get another result from one
)

// run executes the current co-expression, and any that it activates, until the
// program ends or a call from Go has a result.
func (in *Interp) run(mode runMode, nargs int) {
	// These are the registers of the current co-expression. They are written
	// back to c before anything that might look at them there. The rest of its
	// state, which is used less often, stays in c: the more variables are live
	// in the main loop, the slower it is.
	c := in.cur
	stk, sp := c.stk, c.sp
	var fr *frame
	var code []instr
	pc := pcQuit

	var base int // stack index of the operation's result
	var v Value
	var sig signal
	var fn func(*Interp, []Value) (Value, signal)

	var i *instr
	var x, y *Value // operands of a fused instruction
	var dst *Value  // the variable that it assigns to

	op := ucode.OpInvoke
	if mode == runMain {
		goto invoke
	}
	fr, pc = c.fr, c.pc
	code = fr.proc.code
	if mode == runResume {
		goto efail
	}

	// dispatch executes the instruction at pc.
dispatch:
	i = &code[pc]
	pc++
exec:
	op = i.op
	c.pc, c.sp = pc, sp // for error reports and keywords
	switch op {

	// Constants and variables.

	case ucode.OpConst:
		stk[sp] = *i.p
		sp++
	case ucode.OpArg:
		stk[sp] = Value{&fr.vars[i.a], 0}
		sp++
	case ucode.OpGlobal, ucode.OpStatic:
		stk[sp] = Value{i.p, 0}
		sp++
	case ucode.OpLine:
		if in.prof != nil {
			in.prof.visit(i.a)
		}
	case ucode.OpPnull:
		stk[sp] = Null
		sp++
	case ucode.OpPush1:
		stk[sp] = Int(1)
		sp++
	case ucode.OpPushn1:
		stk[sp] = Int(-1)
		sp++
	case ucode.OpPop:
		sp--
	case ucode.OpDup:
		stk[sp] = Null
		stk[sp+1] = stk[sp-1]
		sp += 2
	case ucode.OpSdup:
		stk[sp] = stk[sp-1]
		sp++
	case ucode.OpCcase:
		stk[sp] = Null
		stk[sp+1] = stk[c.marks[c.efp].sp-1]
		sp += 2

	// Operators. The common integer cases are handled here.

	case ucode.OpPlus, ucode.OpMinus, ucode.OpMult,
		ucode.OpNumeq, ucode.OpNumne, ucode.OpNumlt,
		ucode.OpNumle, ucode.OpNumgt, ucode.OpNumge:
		x, y := &stk[sp-2], &stk[sp-1]
		if p, ok := x.ref.(*Value); ok {
			*x = *p
		} else {
			*x = in.deref(*x)
		}
		if p, ok := y.ref.(*Value); ok {
			*y = *p
		} else {
			*y = in.deref(*y)
		}
		base = sp - 3
		if x.isInt() && y.isInt() {
			a, b := x.n, y.n
			var ok bool
			r := b
			switch op {
			case ucode.OpPlus:
				r, ok = addInt(a, b)
			case ucode.OpMinus:
				r, ok = subInt(a, b)
			case ucode.OpMult:
				r, ok = mulInt(a, b)
			default:
				if !compareHolds(op, cmpInt(a, b)) {
					goto efail
				}
				ok = true
			}
			if ok {
				stk[base] = Int(r)
				sp = base + 1
				goto dispatch
			}
		}
		fn = operators[op].fn
		goto call

	case ucode.OpCat, ucode.OpDiff, ucode.OpDiv, ucode.OpInter,
		ucode.OpLconcat, ucode.OpMod, ucode.OpPower, ucode.OpUnions,
		ucode.OpEqv, ucode.OpNeqv, ucode.OpLexeq, ucode.OpLexge,
		ucode.OpLexgt, ucode.OpLexle, ucode.OpLexlt, ucode.OpLexne:
		stk[sp-1] = in.deref(stk[sp-1])
		stk[sp-2] = in.deref(stk[sp-2])
		base = sp - 3
		fn = operators[op].fn
		goto call

	case ucode.OpAsgn:
		base = sp - 3
		if p, ok := stk[sp-2].ref.(*Value); ok {
			*p = in.deref(stk[sp-1])
			stk[base] = stk[sp-2]
			sp = base + 1
			goto dispatch
		}
		fn = operators[op].fn
		goto call

	case ucode.OpRasgn, ucode.OpSubsc, ucode.OpSwap, ucode.OpRswap:
		base = sp - 3
		fn = operators[op].fn
		goto call

	case ucode.OpSect:
		base = sp - 4
		fn = operators[op].fn
		goto call

	case ucode.OpToby:
		stk[sp-1] = in.deref(stk[sp-1])
		stk[sp-2] = in.deref(stk[sp-2])
		stk[sp-3] = in.deref(stk[sp-3])
		base = sp - 4
		fn = operators[op].fn
		goto call

	case ucode.OpCompl, ucode.OpNeg, ucode.OpNumber, ucode.OpRefresh,
		ucode.OpSize, ucode.OpValue, ucode.OpTabmat:
		stk[sp-1] = in.deref(stk[sp-1])
		base = sp - 2
		fn = operators[op].fn
		goto call

	case ucode.OpNonnull, ucode.OpNull, ucode.OpRandom, ucode.OpBang:
		base = sp - 2
		fn = operators[op].fn
		goto call

	case ucode.OpField:
		base = sp - 2
		x := in.deref(stk[sp-1])
		stk[sp-1] = x
		r, ok := x.ref.(*Record)
		if !ok {
			in.err(107, x)
			goto fault
		}
		if i.a < 0 || r.con.fieldAt[i.a] < 0 {
			in.err(207, x)
			goto fault
		}
		stk[base] = Value{fieldRef{r}, int64(r.con.fieldAt[i.a])}
		sp = base + 1

	case ucode.OpLlist:
		base = sp - int(i.a) - 1
		vals := make([]Value, i.a)
		for k := range vals {
			vals[k] = in.deref(stk[base+1+k])
		}
		stk[base] = Value{in.newList(vals), 0}
		sp = base + 1

	case ucode.OpKeywd:
		base = sp
		v, sig = fr.proc.consts[i.a].ref.(*Proc).fn(in, nil)
		goto result

	// Invocation.

	case ucode.OpInvoke:
		nargs = int(i.a)
		goto invoke

	case ucode.OpApply:
		in.applyArg = in.deref(stk[sp-1])
		sp--
		var vals []Value
		switch r := in.applyArg.ref.(type) {
		case *List:
			vals = r.values()
		case *Record:
			vals = r.vals
		default:
			base = sp - 1
			in.err(126, in.applyArg)
			goto fault
		}
		if sp+len(vals)+fr.proc.room >= len(stk) {
			if stk = c.grow(sp, len(vals)+fr.proc.room); stk == nil {
				in.fatal(301)
			}
		}
		copy(stk[sp:], vals)
		sp += len(vals)
		nargs = len(vals)
		goto invoke

	// Expression frames.

	case ucode.OpMark:
		c.marks = append(c.marks, mark{kind: markExpr, sp: int32(sp), pc: i.a, efp: c.efp, gfp: c.gfp})
		c.efp, c.gfp = int32(len(c.marks)-1), -1
	case ucode.OpMark0:
		c.marks = append(c.marks, mark{kind: markExpr, sp: int32(sp), pc: pcFail, efp: c.efp, gfp: c.gfp})
		c.efp, c.gfp = int32(len(c.marks)-1), -1

	case ucode.OpUnmark:
		if c.nscan > 0 {
			c.unwind(in, int(c.efp), fr)
		}
		m := &c.marks[c.efp]
		sp, c.gfp = int(m.sp), m.gfp
		c.marks = c.marks[:c.efp]
		c.efp = m.efp

	case ucode.OpEret:
		if c.nscan > 0 {
			c.unwind(in, int(c.efp), fr)
		}
		m := &c.marks[c.efp]
		stk[m.sp] = stk[sp-1]
		sp, c.gfp = int(m.sp)+1, m.gfp
		c.marks = c.marks[:c.efp]
		c.efp = m.efp

	case ucode.OpChfail:
		c.marks[c.efp].pc = i.a
	case ucode.OpGoto:
		pc = int(i.a)
	case ucode.OpInit:
		// Run what follows this once; from now on, jump past it.
		if code[pc-1].op != opTrap {
			code[pc-1].op = ucode.OpGoto
		}
		fr.proc.plain[pc-1].op = ucode.OpGoto

	// Suspension.

	case ucode.OpEsusp:
		m := c.marks[c.efp]
		v = stk[sp-1]
		from, to := regionStart(c.marks, m.efp, m.gfp), int(m.sp)
		c.marks = append(c.marks, mark{kind: markExprGen, sp: int32(sp), pc: int32(pc), efp: c.efp, gfp: c.gfp})
		c.gfp, c.efp = int32(len(c.marks)-1), m.efp
		if sp+to-from+fr.proc.room >= len(stk) {
			if stk = c.grow(sp, to-from+fr.proc.room); stk == nil {
				in.fatal(301)
			}
		}
		sp += copy(stk[sp:], stk[from:to])
		stk[sp] = v
		sp++

	case ucode.OpLimit:
		base = sp - 1
		x := in.deref(stk[base])
		n, ok := toInt(x)
		if !ok {
			in.err(101, x)
			goto fault
		}
		if n < 0 {
			in.err(205, Int(n))
			goto fault
		}
		if n == 0 {
			goto efail
		}
		stk[base] = Int(n)
		c.marks = append(c.marks, mark{kind: markExpr, sp: int32(sp), pc: pcFail, efp: c.efp, gfp: c.gfp})
		c.efp, c.gfp = int32(len(c.marks)-1), -1

	case ucode.OpLsusp:
		m := c.marks[c.efp]
		limit := &stk[m.sp-1]
		v = stk[sp-1]
		if limit.n--; limit.n > 0 {
			from, to := regionStart(c.marks, m.efp, m.gfp), int(m.sp)-1
			if c.gfp < 0 {
				c.gfp = m.gfp
			}
			c.efp = m.efp
			sp--
			if sp+to-from+fr.proc.room >= len(stk) {
				if stk = c.grow(sp, to-from+fr.proc.room); stk == nil {
					in.fatal(301)
				}
			}
			sp += copy(stk[sp:], stk[from:to])
			stk[sp] = v
			sp++
			goto dispatch
		}
		// That was the last one allowed, so discard the expression and
		// put its result in place of the counter.
		if c.nscan > 0 {
			c.unwind(in, int(c.efp), fr)
		}
		*limit = v
		sp, c.gfp = int(m.sp), m.gfp
		c.marks = c.marks[:c.efp]
		c.efp = m.efp

	case ucode.OpPsusp:
		v = stk[sp-1]
		if fr.owns(v) {
			v = in.deref(v)
		}
		from, to := regionStart(c.marks, fr.efp, fr.gfp), fr.base
		c.marks = append(c.marks, mark{kind: markProc, sp: int32(sp), pc: int32(pc), efp: c.efp, gfp: c.gfp, frame: fr})
		c.gfp = int32(len(c.marks) - 1)
		in.level--
		if in.trace != 0 {
			in.trace--
			in.traceResult(fr.proc, fr.proc, pc-1, "suspended", &v)
		}
		if fr.scan != nil {
			in.swapScan(fr.scan)
		}
		c.efp, pc = fr.efp, fr.ret
		fr = fr.caller
		if fr == nil {
			goto quit
		}
		c.fr = fr
		code = fr.proc.code
		if sp+to-from+fr.proc.room >= len(stk) {
			if stk = c.grow(sp, to-from+fr.proc.room); stk == nil {
				in.fatal(301)
			}
		}
		sp += copy(stk[sp:], stk[from:to])
		stk[sp] = v
		sp++

	// Procedure return.

	case ucode.OpPret:
		v = stk[sp-1]
		if fr.owns(v) {
			v = in.deref(v)
		}
		in.level--
		if in.trace != 0 {
			in.trace--
			in.traceResult(fr.proc, fr.proc, pc-1, "returned", &v)
		}
		bottom := frameMarks(fr)
		if c.nscan > 0 {
			c.unwind(in, bottom, fr)
		}
		c.marks = c.marks[:bottom]
		sp = fr.base
		stk[sp] = v
		sp++
		c.efp, c.gfp, pc = fr.efp, fr.gfp, fr.ret
		old := fr
		fr = fr.caller
		if fr == nil {
			goto quit
		}
		c.fr = fr
		in.freeFrame(old)
		code = fr.proc.code

	case ucode.OpPfail:
		in.level--
		if in.trace != 0 {
			in.trace--
			in.traceResult(fr.proc, fr.proc, pc-1, "failed", nil)
		}
		bottom := frameMarks(fr)
		if c.nscan > 0 {
			c.unwind(in, bottom, fr)
		}
		c.marks = c.marks[:bottom]
		sp = fr.base
		c.efp, c.gfp, pc = fr.efp, fr.gfp, fr.ret
		old := fr
		fr = fr.caller
		if fr == nil {
			goto quit
		}
		c.fr = fr
		in.freeFrame(old)
		code = fr.proc.code
		goto efail

	case ucode.OpEfail:
		goto efail

	// String scanning.

	case ucode.OpBscan:
		base = sp - 1
		x := in.deref(stk[base])
		s, ok := toStr(x)
		if !ok {
			stk[base] = x
			in.err(103, x)
			goto fault
		}
		env := &scanEnv{in.subject, in.pos}
		in.subject, in.pos = Str(s), 1
		if fr.scan == nil {
			fr.scan = env
		}
		c.nscan++
		v, in.gen = Value{env, 0}, &scanGen{env, fr, true}
		goto suspended

	case ucode.OpEscan:
		base = sp - 2
		env := stk[base].ref.(*scanEnv)
		in.swapScan(env)
		if fr.scan == env {
			fr.scan = nil
		}
		c.nscan++
		v, in.gen = stk[sp-1], &scanGen{env, fr, false}
		goto suspended

	// Co-expressions.

	case ucode.OpCreate:
		stk[sp] = Value{in.create(fr, int(i.a)), 0}
		sp++

	case ucode.OpCoact:
		base = sp - 3 // for error reports: the arguments follow it
		x := in.deref(stk[sp-1])
		stk[sp-1] = x
		next, ok := x.ref.(*Coexpr)
		if !ok {
			in.err(118, x)
			goto fault
		}
		if !in.canSwitch(next) {
			in.err(218, x)
			goto fault
		}
		next.pushActivator(c)
		c.host = in.host
		// The outcome will take the place of the transmitted value.
		c.saved(sp-1, fr, pc)
		c.wantsValue = true
		in.transmit(c, next, stk[sp-2], "@")
		goto switched

	case ucode.OpCoret, ucode.OpCofail:
		next := c.popActivator()
		c.saved(sp, fr, pc)
		c.wantsValue = false
		if !in.canSwitch(next) {
			in.fatal(218, Value{next, 0})
		}
		if op == ucode.OpCoret {
			c.size++
			in.transmit(c, next, stk[sp-1], "returned")
		} else {
			in.transmit(c, next, Null, "failed")
		}
		goto switched

	// These are for calls from Go; see host.go.

	case opYield:
		in.result, in.yielded = stk[sp-1], true
		c.saved(sp-1, fr, pc)
		return
	case opDone:
		in.yielded = false
		return
	case opLoop:
		if in.stop.Load() {
			in.checkInterrupt()
		}
		pc = int(i.a)

	// What follows was put there by the optimizer; see optimize.go.

	case opNop:
		pc = int(i.next)
	case opCut:
		sp -= int(i.a)
		pc = int(i.next)
	case opCopy:
		stk[sp] = Null
		stk[sp+1] = stk[sp-1-int(i.a)]
		sp += 2
	case opJumpFail:
		pc, sp = int(i.fail), sp-int(i.cut)
	case opArgVal:
		stk[sp] = fr.vars[i.a]
		sp++
	case opNullNull:
		stk[sp], stk[sp+1] = Null, Null
		sp += 2
		pc = int(i.next)
	case opNullArg:
		stk[sp], stk[sp+1] = Null, Value{&fr.vars[i.a], 0}
		sp += 2
		pc = int(i.next)
	case opNullArgVal:
		stk[sp], stk[sp+1] = Null, fr.vars[i.a]
		sp += 2
		pc = int(i.next)
	case opNullConst:
		stk[sp], stk[sp+1] = Null, *i.p
		sp += 2
		pc = int(i.next)
	case opDupArg:
		v = Value{&fr.vars[i.a], 0}
		stk[sp], stk[sp+1], stk[sp+2], stk[sp+3] = Null, v, Null, v
		sp += 4
		pc = int(i.next)

	case opBinLL:
		base = sp
		x, y = &fr.vars[i.a], &fr.vars[i.b]
		goto arith
	case opBinLP:
		base = sp
		x, y = &fr.vars[i.a], i.q
		goto arith
	case opBinPL:
		base = sp
		x, y = i.p, &fr.vars[i.a]
		goto arith
	case opBinSL:
		base = sp - 2
		x, y = target(&stk[sp-1]), &fr.vars[i.b]
		goto arith
	case opBinSP:
		base = sp - 2
		x, y = target(&stk[sp-1]), i.q
		goto arith
	case opBinSS:
		base = sp - 3
		x, y = target(&stk[sp-2]), target(&stk[sp-1])
		goto arith
	case opAugL:
		base = sp
		x, y = &fr.vars[i.a], &fr.vars[i.b]
		dst = x
		goto arith
	case opAugP:
		base = sp
		x, y = &fr.vars[i.a], i.q
		dst = x
		goto arith
	case opAugS:
		base = sp - 5
		p, ok := stk[sp-4].ref.(*Value)
		if !ok {
			goto unfused
		}
		dst = p
		x, y = target(&stk[sp-2]), target(&stk[sp-1])
		goto arith

	case opAssignL:
		fr.vars[i.a] = fr.vars[i.b]
		sp -= int(i.drop)
		pc = int(i.next)
	case opAssignP:
		fr.vars[i.a] = *i.q
		sp -= int(i.drop)
		pc = int(i.next)
	case opAssign:
		v = stk[sp-1]
		if p, ok := v.ref.(*Value); ok {
			v = *p
		} else if v.isVar() {
			v = in.deref(v)
		}
		switch r := stk[sp-2].ref.(type) {
		case *Value:
			*r = v
		case elemRef:
			r.slots[stk[sp-2].n] = v
		case fieldRef:
			r.vals[stk[sp-2].n] = v
		default:
			goto unfused
		}
		sp -= 3 + int(i.drop)
		pc = int(i.next)

	case opSubscLL:
		base = sp
		x, y = &fr.vars[i.a], &fr.vars[i.b]
		goto subsc
	case opSubscLP:
		base = sp
		x, y = &fr.vars[i.a], i.q
		goto subsc
	case opSubscPL:
		base = sp
		x, y = i.p, &fr.vars[i.a]
		goto subsc
	case opSubscSL:
		base = sp - 2
		x, y = target(&stk[sp-1]), &fr.vars[i.b]
		goto subsc
	case opSubscSP:
		base = sp - 2
		x, y = target(&stk[sp-1]), i.q
		goto subsc
	case opSubscSS:
		base = sp - 3
		x, y = target(&stk[sp-2]), target(&stk[sp-1])
		goto subsc
	case opFieldL:
		base = sp
		x = &fr.vars[i.a]
		goto field
	case opFieldS:
		base = sp - 2
		x = target(&stk[sp-1])
		goto field

	default:
		// As opTrap is rare, it doesn't get a case, which would slow the others.
		if op != opTrap {
			panic("rt: unimplemented opcode")
		}
		in.debug.trap(fr, i)
		goto unfused
	}
	goto dispatch

	// call performs the operation fn, whose arguments follow base.
call:
	v, sig = fn(in, stk[base+1:sp:sp])

	// result disposes of the outcome of a built-in operation.
result:
	switch sig {
	case sigReturn:
		stk[base] = v
		sp = base + 1
		pc = int(i.next)
		goto dispatch
	case sigFail:
		goto efail
	case sigError:
		goto fault
	}

	// suspended leaves in.gen to be resumed after producing v.
suspended:
	{
		kind := markBuiltin
		if _, ok := in.gen.(*scanGen); ok {
			kind = markScan
		}
		from := regionStart(c.marks, c.efp, c.gfp)
		c.marks = append(c.marks, mark{kind: kind, sp: int32(base), pc: int32(pc), efp: c.efp, gfp: c.gfp, gen: in.gen})
		c.gfp = int32(len(c.marks) - 1)
		sp = base
		if sp+base-from+fr.proc.room >= len(stk) {
			if stk = c.grow(sp, base-from+fr.proc.room); stk == nil {
				in.fatal(301)
			}
		}
		sp += copy(stk[sp:], stk[from:base])
		stk[sp] = v
		sp++
		goto dispatch
	}

	// arith performs the operation of a fused instruction on x and y. The
	// result goes at base.
arith:
	if x.isInt() && y.isInt() {
		r, ok := y.n, true
		switch a, b := x.n, y.n; i.sub {
		case ucode.OpPlus:
			r, ok = addInt(a, b)
		case ucode.OpMinus:
			r, ok = subInt(a, b)
		case ucode.OpMult:
			r, ok = mulInt(a, b)
		case ucode.OpDiv:
			if ok = b > 0; ok {
				r = a / b
			}
		case ucode.OpMod:
			if ok = b > 0; ok {
				r = a % b
			}
		case ucode.OpNumeq:
			if a != b {
				goto fusedFail
			}
		case ucode.OpNumne:
			if a == b {
				goto fusedFail
			}
		case ucode.OpNumlt:
			if a >= b {
				goto fusedFail
			}
		case ucode.OpNumle:
			if a > b {
				goto fusedFail
			}
		case ucode.OpNumgt:
			if a <= b {
				goto fusedFail
			}
		case ucode.OpNumge:
			if a < b {
				goto fusedFail
			}
		}
		if !ok {
			goto unfused
		}
		v = Int(r)
	} else {
		a, okx := x.simpleReal()
		b, oky := y.simpleReal()
		if !okx || !oky {
			goto unfused
		}
		switch i.sub {
		case ucode.OpPlus:
			a += b
		case ucode.OpMinus:
			a -= b
		case ucode.OpMult:
			a *= b
		case ucode.OpDiv:
			if b == 0 {
				goto unfused
			}
			a /= b
		case ucode.OpMod:
			goto unfused
		default:
			if a != a || b != b {
				goto unfused
			}
			if !compareHolds(i.sub, cmpInt(a, b)) {
				goto fusedFail
			}
			a = b
		}
		if a-a != 0 { // infinite, or not a number
			goto unfused
		}
		v = Real(a)
	}

	// fusedResult disposes of v.
fusedResult:
	pc = int(i.next)
	switch i.mode {
	case pushResult:
		stk[base] = v
		sp = base + 1
	case dropResult:
		sp = base - int(i.drop)
	case assignDrop:
		*dst = v
		sp = base - int(i.drop)
	case assignPush:
		*dst = v
		stk[base] = Value{dst, 0}
		sp = base + 1
	}
	goto dispatch

	// fusedFail makes a fused instruction fail.
fusedFail:
	if i.fail >= 0 {
		pc, sp = int(i.fail), base-int(i.cut)
		goto dispatch
	}
	pc += int(i.n) - 1
	goto resume

	// unfused executes the plain instructions instead of a fused one.
unfused:
	i = &fr.proc.plain[pc-1]
	goto exec

	// subsc performs a fused x[y].
subsc:
	switch r := x.ref.(type) {
	case *List:
		b := r.head
		if !y.isInt() || y.n <= 0 || y.n > int64(b.used) {
			goto unfused
		}
		k := b.slot(int(y.n - 1))
		if i.value {
			v = b.slots[k]
		} else {
			v = Value{elemRef{b}, int64(k)}
		}
	case strPtr:
		if !i.value || !y.isInt() || y.n <= 0 || y.n > x.n {
			goto unfused
		}
		v = Str(x.str()[y.n-1 : y.n])
	case *Table:
		if !i.value || y.isVar() { // such as an element of a list, from !L
			goto unfused
		}
		if e, _ := r.find(*y, hash(*y)); e != nil {
			v = e.val
		} else {
			v = r.def
		}
	default:
		goto unfused
	}
	goto fusedResult

	// field gets field i.b of x.
field:
	{
		r, ok := x.ref.(*Record)
		if !ok || i.b < 0 {
			goto unfused
		}
		k := r.con.fieldAt[i.b]
		if k < 0 {
			goto unfused
		}
		if i.value {
			v = r.vals[k]
		} else {
			v = Value{fieldRef{r}, int64(k)}
		}
		goto fusedResult
	}

	// efail makes the operation at pc-1 fail.
efail:
	if f := &fr.proc.plain[pc-1]; f.fail >= 0 {
		// There is nothing to resume, and the way on is known.
		pc, sp = int(f.fail), c.sp-int(f.cut)
		goto dispatch
	}

	// resume resumes the newest generator in the current expression frame. If
	// there is none, the expression fails.
resume:
	if in.stop.Load() {
		in.checkInterrupt()
	}
	for {
		if c.gfp < 0 {
			m := &c.marks[c.efp]
			pc, c.gfp, sp = int(m.pc), m.gfp, int(m.sp)
			c.marks = c.marks[:c.efp]
			c.efp = m.efp
			if pc == pcFail {
				continue
			}
			if pc == pcQuit {
				goto quit
			}
			goto dispatch
		}
		m := &c.marks[c.gfp]
		c.marks = c.marks[:c.gfp]
		if m.kind == markProc && in.trace != 0 {
			in.trace--
			in.traceResult(m.frame.proc, fr.proc, pc-1, "resumed", nil)
		}
		pc, sp = int(m.pc), int(m.sp)
		c.efp, c.gfp = m.efp, m.gfp
		switch m.kind {
		case markExprGen:
			continue

		case markProc:
			fr = m.frame
			c.fr = fr
			m.frame = nil
			code = fr.proc.code
			if fr.scan != nil {
				in.swapScan(fr.scan)
			}
			in.level++
			goto dispatch
		}

		// A built-in. Its result goes where the first one did.
		g := m.gen
		if m.kind == markScan {
			c.nscan--
		}
		base = sp
		op = fr.proc.plain[pc-1].op
		c.pc, c.sp = pc, sp
		v, sig = g.resume(in)
		switch sig {
		case sigFail:
			m.gen = nil
			continue
		case sigError:
			goto fault
		}
		in.gen = g
		goto suspended
	}

	// invoke applies stk[sp-1-nargs] to the nargs values above it.
invoke:
	base = sp - 1 - nargs
	{
		x := in.deref(stk[base])
		stk[base] = x
		p, ok := x.ref.(*Proc)
		if !ok {
			if n, isInt := toInt(x); isInt {
				// Integer: select an argument.
				k, inRange := cvPos(n, int64(nargs))
				if !inRange || k > int64(nargs) {
					goto efail
				}
				stk[base] = stk[base+int(k)]
				sp = base + 1
				goto dispatch
			}
			name, isStr := toStr(x)
			if isStr {
				p = in.lookupProc(name, nargs)
			}
			if p == nil {
				if isStr {
					x = Str(name)
				}
				in.err(106, x)
				goto fault
			}
			stk[base] = Value{p, 0}
		}
		if !p.keepVars {
			for k := base + 1; k < sp; k++ {
				if r, ok := stk[k].ref.(*Value); ok {
					stk[k] = *r
				} else {
					stk[k] = in.deref(stk[k])
				}
			}
		}
		if p.kind != kindProcedure {
			// Supply missing arguments, and drop extra ones.
			if p.nparam >= 0 {
				for nargs < p.nparam {
					stk[sp] = Null
					sp++
					nargs++
				}
				sp = base + 1 + p.nparam
			} else {
				for nargs < -p.nparam-1 {
					stk[sp] = Null
					sp++
					nargs++
				}
			}
			fn = p.fn
			goto call
		}

		f := in.newFrame(p)
		f.proc = p
		if p.nparam >= 0 {
			copy(f.vars[:p.nargs], stk[base+1:sp:sp])
		} else {
			// The last parameter gets a list of the remaining arguments.
			fixed := p.nargs - 1
			copy(f.vars[:fixed], stk[base+1:sp:sp])
			var rest []Value
			if nargs > fixed {
				rest = append(rest, stk[base+1+fixed:sp]...)
			}
			f.vars[fixed] = Value{in.newList(rest), 0}
		}
		f.base, f.ret, f.caller = base, pc, fr
		f.efp, f.gfp = c.efp, c.gfp
		if fr != nil {
			f.callSite = fr.proc.src
		}
		if in.trace != 0 {
			in.trace--
			in.traceCall(fr, pc, f)
		}
		sp = base + 1
		fr, code, pc = f, p.code, 0
		c.efp, c.gfp = -1, -1
		in.level++
		if in.stop.Load() {
			in.checkInterrupt()
		}
		if sp+p.room >= len(stk) || in.level > in.maxLevel {
			if stk = c.grow(sp, p.room); stk == nil || in.level > in.maxLevel {
				c.saved(sp, fr, pc)
				in.fatal(301)
			}
		}
		c.fr = fr
		goto dispatch
	}

	// switched continues in the co-expression that transmit made current.
switched:
	{
		failed := op == ucode.OpCofail
		c = in.cur
		stk, sp, fr, pc = c.stk, c.sp, c.fr, c.pc
		code = fr.proc.code
		if c.wantsValue {
			// It was waiting in an activation, which takes this outcome. The
			// transmitted value is already on top of its stack.
			c.wantsValue = false
			if failed {
				goto efail
			}
		}
		goto dispatch
	}

	// fault reports the error in in.pend. If the program has asked for errors
	// to be turned into failure, that is what happens.
fault:
	c.saved(sp, fr, pc)
	in.runtimeError(op, base)
	goto efail

quit:
	c.saved(sp, fr, pc)
}

// regionStart returns the stack index of the first value belonging to the
// innermost of the given frames, of which gfp is the inner one if present.
// There is always at least one, because every statement is a bounded expression.
func regionStart(marks []mark, efp, gfp int32) int {
	if gfp >= 0 {
		return int(marks[gfp].sp)
	}
	return int(marks[efp].sp)
}

// frameMarks returns the number of marks to keep when fr's procedure ends.
// Any marks above its caller's innermost frames are no longer in use.
func frameMarks(fr *frame) int {
	return int(max(fr.efp, fr.gfp)) + 1
}

// target returns the variable that p refers to if it is a named one, or p.
func target(p *Value) *Value {
	if q, ok := p.ref.(*Value); ok {
		return q
	}
	return p
}

func compareHolds(op ucode.Op, c int) bool {
	switch op {
	case ucode.OpNumeq:
		return c == 0
	case ucode.OpNumne:
		return c != 0
	case ucode.OpNumlt:
		return c < 0
	case ucode.OpNumle:
		return c <= 0
	case ucode.OpNumgt:
		return c > 0
	}
	return c >= 0
}
