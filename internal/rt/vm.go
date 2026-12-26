package rt

import (
	"go-icon/internal/ucode"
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

// run executes from the invocation of main until the program ends. The main
// procedure and its nargs arguments are already on the stack.
func (in *Interp) run(nargs int) {
	// These are the registers of the current co-expression. They are written
	// back to c before anything that might look at them there.
	c := in.cur
	stk, sp := c.stk, c.sp
	marks := c.marks
	efp, gfp := c.efp, c.gfp
	var fr *frame
	var code []instr
	pc := pcQuit

	var base int // stack index of the operation's result
	var v Value
	var sig signal
	var fn func(*Interp, []Value) (Value, signal)

	op := ucode.OpInvoke
	goto invoke

	// dispatch is the main loop.
dispatch:
	for {
		i := code[pc]
		op = i.op
		pc++
		c.pc, c.sp = pc, sp // for error reports and keywords
		switch op {

		// Constants and variables.

		case ucode.OpConst:
			stk[sp] = fr.proc.consts[i.a]
			sp++
		case ucode.OpArg:
			stk[sp] = Value{&fr.vars[i.a], 0}
			sp++
		case ucode.OpGlobal:
			stk[sp] = Value{&in.globals[i.a], 0}
			sp++
		case ucode.OpStatic:
			stk[sp] = Value{&in.statics[i.a], 0}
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
			stk[sp+1] = stk[marks[efp].sp-1]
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
					continue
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
				continue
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
				if stk = c.grow(stk, sp, len(vals)+fr.proc.room); stk == nil {
					in.fatal(301)
				}
			}
			copy(stk[sp:], vals)
			sp += len(vals)
			nargs = len(vals)
			goto invoke

		// Expression frames.

		case ucode.OpMark:
			marks = append(marks, mark{kind: markExpr, sp: int32(sp), pc: i.a, efp: efp, gfp: gfp})
			efp, gfp = int32(len(marks)-1), -1
		case ucode.OpMark0:
			marks = append(marks, mark{kind: markExpr, sp: int32(sp), pc: pcFail, efp: efp, gfp: gfp})
			efp, gfp = int32(len(marks)-1), -1

		case ucode.OpUnmark:
			if c.nscan > 0 {
				c.unwind(in, marks, int(efp), fr)
			}
			m := &marks[efp]
			sp, gfp = int(m.sp), m.gfp
			marks = marks[:efp]
			efp = m.efp

		case ucode.OpEret:
			if c.nscan > 0 {
				c.unwind(in, marks, int(efp), fr)
			}
			m := &marks[efp]
			stk[m.sp] = stk[sp-1]
			sp, gfp = int(m.sp)+1, m.gfp
			marks = marks[:efp]
			efp = m.efp

		case ucode.OpChfail:
			marks[efp].pc = i.a
		case ucode.OpGoto:
			pc = int(i.a)
		case ucode.OpInit:
			// Run what follows this once; from now on, jump past it.
			code[pc-1].op = ucode.OpGoto

		// Suspension.

		case ucode.OpEsusp:
			m := marks[efp]
			v = stk[sp-1]
			from, to := regionStart(marks, m.efp, m.gfp), int(m.sp)
			marks = append(marks, mark{kind: markExprGen, sp: int32(sp), pc: int32(pc), efp: efp, gfp: gfp})
			gfp, efp = int32(len(marks)-1), m.efp
			if sp+to-from+fr.proc.room >= len(stk) {
				if stk = c.grow(stk, sp, to-from+fr.proc.room); stk == nil {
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
			marks = append(marks, mark{kind: markExpr, sp: int32(sp), pc: pcFail, efp: efp, gfp: gfp})
			efp, gfp = int32(len(marks)-1), -1

		case ucode.OpLsusp:
			m := marks[efp]
			limit := &stk[m.sp-1]
			v = stk[sp-1]
			if limit.n--; limit.n > 0 {
				from, to := regionStart(marks, m.efp, m.gfp), int(m.sp)-1
				if gfp < 0 {
					gfp = m.gfp
				}
				efp = m.efp
				sp--
				if sp+to-from+fr.proc.room >= len(stk) {
					if stk = c.grow(stk, sp, to-from+fr.proc.room); stk == nil {
						in.fatal(301)
					}
				}
				sp += copy(stk[sp:], stk[from:to])
				stk[sp] = v
				sp++
				continue
			}
			// That was the last one allowed, so discard the expression and
			// put its result in place of the counter.
			if c.nscan > 0 {
				c.unwind(in, marks, int(efp), fr)
			}
			*limit = v
			sp, gfp = int(m.sp), m.gfp
			marks = marks[:efp]
			efp = m.efp

		case ucode.OpPsusp:
			v = stk[sp-1]
			if fr.owns(v) {
				v = in.deref(v)
			}
			from, to := regionStart(marks, fr.efp, fr.gfp), fr.base
			marks = append(marks, mark{kind: markProc, sp: int32(sp), pc: int32(pc), efp: efp, gfp: gfp, frame: fr})
			gfp = int32(len(marks) - 1)
			in.level--
			if in.trace != 0 {
				in.trace--
				in.traceResult(fr.proc, fr.proc, pc-1, "suspended", &v)
			}
			if fr.scan != nil {
				in.swapScan(fr.scan)
			}
			efp, pc = fr.efp, fr.ret
			fr = fr.caller
			if fr == nil {
				goto quit
			}
			c.fr = fr
			code = fr.proc.code
			if sp+to-from+fr.proc.room >= len(stk) {
				if stk = c.grow(stk, sp, to-from+fr.proc.room); stk == nil {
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
				c.unwind(in, marks, bottom, fr)
			}
			marks = marks[:bottom]
			sp = fr.base
			stk[sp] = v
			sp++
			efp, gfp, pc = fr.efp, fr.gfp, fr.ret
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
				c.unwind(in, marks, bottom, fr)
			}
			marks = marks[:bottom]
			sp = fr.base
			efp, gfp, pc = fr.efp, fr.gfp, fr.ret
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
			next.pushActivator(c)
			// The outcome will take the place of the transmitted value.
			c.saved(stk, sp-1, marks, efp, gfp, fr, pc)
			c.wantsValue = true
			in.transmit(c, next, stk[sp-2], "@")
			goto switched

		case ucode.OpCoret, ucode.OpCofail:
			next := c.popActivator()
			c.saved(stk, sp, marks, efp, gfp, fr, pc)
			c.wantsValue = false
			if op == ucode.OpCoret {
				c.size++
				in.transmit(c, next, stk[sp-1], "returned")
			} else {
				in.transmit(c, next, Null, "failed")
			}
			goto switched

		default:
			panic("rt: unimplemented opcode")
		}
	}

	// call performs the operation fn, whose arguments follow base.
call:
	v, sig = fn(in, stk[base+1:sp])

	// result disposes of the outcome of a built-in operation.
result:
	switch sig {
	case sigReturn:
		stk[base] = v
		sp = base + 1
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
		from := regionStart(marks, efp, gfp)
		marks = append(marks, mark{kind: kind, sp: int32(base), pc: int32(pc), efp: efp, gfp: gfp, gen: in.gen})
		gfp = int32(len(marks) - 1)
		sp = base
		if sp+base-from+fr.proc.room >= len(stk) {
			if stk = c.grow(stk, sp, base-from+fr.proc.room); stk == nil {
				in.fatal(301)
			}
		}
		sp += copy(stk[sp:], stk[from:base])
		stk[sp] = v
		sp++
		goto dispatch
	}

	// efail makes the current expression fail, resuming the newest generator
	// if there is one.
efail:
	for {
		if gfp < 0 {
			m := &marks[efp]
			pc, gfp, sp = int(m.pc), m.gfp, int(m.sp)
			marks = marks[:efp]
			efp = m.efp
			if pc == pcFail {
				continue
			}
			if pc == pcQuit {
				goto quit
			}
			goto dispatch
		}
		m := &marks[gfp]
		marks = marks[:gfp]
		if m.kind == markProc && in.trace != 0 {
			in.trace--
			in.traceResult(m.frame.proc, fr.proc, pc-1, "resumed", nil)
		}
		pc, sp = int(m.pc), int(m.sp)
		efp, gfp = m.efp, m.gfp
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
		op = code[pc-1].op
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
			copy(f.vars[:p.nargs], stk[base+1:sp])
		} else {
			// The last parameter gets a list of the remaining arguments.
			fixed := p.nargs - 1
			copy(f.vars[:fixed], stk[base+1:sp])
			var rest []Value
			if nargs > fixed {
				rest = append(rest, stk[base+1+fixed:sp]...)
			}
			f.vars[fixed] = Value{in.newList(rest), 0}
		}
		f.base, f.ret, f.caller = base, pc, fr
		f.efp, f.gfp = efp, gfp
		if fr != nil {
			f.callSite = fr.proc.src
		}
		if in.trace != 0 {
			in.trace--
			in.traceCall(fr, pc, f)
		}
		sp = base + 1
		fr, code, pc = f, p.code, 0
		efp, gfp = -1, -1
		in.level++
		if sp+p.room >= len(stk) || in.level > maxLevel {
			if stk = c.grow(stk, sp, p.room); stk == nil || in.level > maxLevel {
				c.saved(nil, sp, marks, efp, gfp, fr, pc)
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
		stk, sp, marks = c.stk, c.sp, c.marks
		efp, gfp, fr, pc = c.efp, c.gfp, c.fr, c.pc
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
	c.saved(stk, sp, marks, efp, gfp, fr, pc)
	in.runtimeError(op, base)
	goto efail

quit:
	c.saved(stk, sp, marks, efp, gfp, fr, pc)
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
