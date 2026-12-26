package rt

import (
	"slices"

	"github.com/goslogan/go-icon/internal/ucode"
)

// When a procedure is loaded, its code is optimized in two steps.
//
// The first removes expression frames. Every expression whose failure must be
// contained is evaluated in a frame, which costs a good deal more than most of
// the operations inside. But a frame is needed only to discard suspended
// generators, and to say where to go on failure. If nothing in the expression
// can suspend, then the height of the stack is known at each instruction, and
// so is the place to go. elideMarks finds such frames by following the code
// with an abstract stack. It replaces mark by nothing, unmark by a cut of
// known depth, and records in each instruction where failure leads.
//
// The second fuses common sequences of instructions into one. This doesn't
// disturb the code from the first step, which is kept in Proc.plain. A fused
// instruction takes the place of the first one of its sequence in Proc.code,
// and the rest are still there, though they are skipped. That means that jumps
// into the middle are not a problem, and that positions in the code, which
// line numbers depend on, don't change. A fused instruction handles only the
// common types of operands. If it finds something else it leaves everything
// as it was, and the plain instructions are executed instead.

// instr is a loaded instruction.
type instr struct {
	op  ucode.Op
	sub ucode.Op // the operation that a fused instruction ends with

	// These are for fused instructions.
	mode  resultMode
	value bool  // the result is needed only as a value, not as a variable
	n     uint8 // the number of code positions that it covers

	a, b int32
	// On failure, go to instruction fail after removing cut values. For a
	// plain instruction, that is from the stack as it was before; for a fused
	// one, it is counted from where the result would go. If fail is negative,
	// the current expression frame says what to do.
	fail, cut int32
	drop      int32 // values to remove after the result has been discarded
	next      int32 // what to execute next

	p, q *Value // constants, globals, and statics
}

// resultMode says what a fused instruction does with its result.
type resultMode uint8

const (
	pushResult resultMode = iota
	dropResult
	assignDrop // assign it to a variable, and drop that
	assignPush // assign it to a variable, and leave the variable
)

// Instructions that only the optimizer produces. In the names of fused ones, L
// means an argument or local, whose index is in a or b; P is anything else that
// p or q points to; and S is a value on the stack, above the slot for the result.
const (
	opNop      ucode.Op = ucode.NumOps + iota
	opCut               // remove a values
	opCopy              // push null, and a copy of the value under the top a ones
	opJumpFail          // fail, when the destination is known
	opArgVal            // push the value of argument or local a

	opNullNull
	opNullArg    // push null and a reference to argument or local a
	opNullArgVal // push null and the value of argument or local a
	opNullConst  // push null and *p
	opDupArg     // begin an augmented assignment to a

	opBinLL
	opBinLP
	opBinPL
	opBinSL
	opBinSP
	opBinSS
	opAugL // a op:= b
	opAugP // a op:= *q
	opAugS // a variable, null, and both operands are on the stack

	opAssign  // assign the top of the stack, and drop it
	opAssignL // a := b
	opAssignP // a := *q

	opSubscLL
	opSubscLP
	opSubscPL
	opSubscSL
	opSubscSP
	opSubscSS
	opFieldL // the field of argument or local a
	opFieldS
)

// generatorKeywords are the keywords that can produce more than one result.
var generatorKeywords = map[string]bool{
	"allocated": true, "collections": true, "features": true, "regions": true, "storage": true,
}

// absStack describes the stack during elideMarks: the innermost expression
// frame, and the number of values in it.
type absStack struct {
	top   *absMark
	depth int
}

// absMark is an expression frame: the instruction that made it, or -1 for what
// is outside of all frames, and the stack before.
type absMark struct {
	pc    int
	below absStack
}

// effects gives the change in the height of the stack that instructions make,
// or noEffect for those that take more than that to describe.
var effects = func() (e [ucode.NumOps]int8) {
	for i := range e {
		e[i] = noEffect
	}
	for op := ucode.OpNone + 1; op < ucode.NumOperators; op++ {
		e[op] = -2
	}
	for effect, ops := range map[int8][]ucode.Op{
		-3: {ucode.OpToby, ucode.OpSect},
		-1: {
			ucode.OpValue, ucode.OpNumber, ucode.OpNeg, ucode.OpCompl, ucode.OpSize,
			ucode.OpTabmat, ucode.OpRefresh, ucode.OpBang, ucode.OpRandom,
			ucode.OpNonnull, ucode.OpNull, ucode.OpPop, ucode.OpField,
		},
		0: {ucode.OpLine},
		1: {
			ucode.OpConst, ucode.OpArg, ucode.OpGlobal, ucode.OpStatic,
			ucode.OpPnull, ucode.OpPush1, ucode.OpPushn1, ucode.OpSdup,
		},
		2: {ucode.OpDup, ucode.OpCcase},
	} {
		for _, op := range ops {
			e[op] = effect
		}
	}
	return
}()

const noEffect = 100

// suspends reports whether an operator can leave a generator behind.
func suspends(op ucode.Op) bool {
	switch op {
	case ucode.OpBang, ucode.OpToby, ucode.OpTabmat, ucode.OpRasgn, ucode.OpRswap:
		return true
	}
	return false
}

// elideMarks removes expression frames from code where it can. It returns the
// new code, which can be longer but is otherwise laid out like the old one. If
// it finds anything unusual, it returns the code unchanged.
func elideMarks(code []instr) []instr {
	states := make([]absStack, len(code))
	needed := make([]bool, len(code))
	todo := []int{0}
	outside := &absMark{pc: -1}
	states[0] = absStack{top: outside}
	ok := true

	// reach notes that control can get to pc with the given stack.
	reach := func(pc int, s absStack) {
		switch {
		case pc >= len(code):
			ok = false
		case states[pc].top == nil:
			states[pc] = s
			todo = append(todo, pc)
		case states[pc] != s:
			ok = false
		}
	}
	for len(todo) > 0 && ok {
		pc := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		s := states[pc]
		i := code[pc]
		// need says that the current frame can't be removed.
		need := func() {
			if s.top.pc < 0 {
				ok = false
			} else {
				needed[s.top.pc] = true
			}
		}
		pop := func() {
			if s.top.pc < 0 {
				ok = false
			} else {
				s = s.top.below
			}
		}
		falls := true // to the next instruction
		if e := effects[i.op]; e != noEffect {
			s.depth += int(e)
			if suspends(i.op) {
				need()
			}
		} else {
			switch i.op {
			case ucode.OpLlist:
				s.depth -= int(i.a)
			case ucode.OpInvoke:
				s.depth -= int(i.a)
				need()
			case ucode.OpApply, ucode.OpEscan, ucode.OpCoact:
				s.depth--
				need()
			case ucode.OpKeywd:
				s.depth++
				if generatorKeywords[i.p.ref.(*Proc).name] {
					need()
				}
			case ucode.OpBscan, ucode.OpPsusp, ucode.OpCoret:
				need()
			case ucode.OpCofail:
			case ucode.OpMark:
				reach(int(i.a), s)
				s = absStack{top: &absMark{pc, s}}
			case ucode.OpMark0:
				s = absStack{top: &absMark{pc, s}}
			case ucode.OpLimit:
				need()
				s = absStack{top: &absMark{pc, s}}
				needed[pc] = true
			case ucode.OpUnmark:
				pop()
			case ucode.OpEret:
				pop()
				s.depth++
			case ucode.OpEsusp:
				need()
				pop()
				need()
				s.depth++
			case ucode.OpLsusp:
				// The value takes the place of the limit.
				pop()
				need()
			case ucode.OpChfail:
				need()
				reach(int(i.a), s.top.below)
			case ucode.OpGoto:
				reach(int(i.a), s)
				falls = false
			case ucode.OpInit:
				reach(int(i.a), s)
			case ucode.OpCreate:
				// The value transmitted by the first activation is there.
				reach(int(i.a), absStack{outside, 1})
				s.depth++
			case ucode.OpPret, ucode.OpPfail, ucode.OpEfail:
				falls = false
			default:
				ok = false
			}
		}
		if falls && ok {
			reach(pc+1, s)
		}
	}
	if !ok {
		return code
	}

	// onFailure returns the destination, and how many values to remove, when an
	// expression fails with the stack s and nothing to resume. The destination
	// is -1 if there is a real frame.
	onFailure := func(s absStack) (pc, cut int) {
		for {
			m := s.top
			if m.pc < 0 {
				ok = false
				return -1, 0
			}
			if needed[m.pc] {
				return -1, 0
			}
			cut += s.depth
			if code[m.pc].op == ucode.OpMark {
				return int(code[m.pc].a), cut
			}
			s = m.below
		}
	}
	out := slices.Clone(code)
	for pc, s := range states {
		if s.top == nil {
			continue // it can't be reached
		}
		i := &out[pc]
		removed := s.top.pc >= 0 && !needed[s.top.pc]
		if removed {
			to, cut := onFailure(s)
			i.fail, i.cut = int32(to), int32(cut)
		}
		switch i.op {
		case ucode.OpMark:
			if !needed[pc] {
				i.op = opNop
			}
		case ucode.OpMark0:
			if !needed[pc] {
				i.op = opNop
			} else if removed {
				if i.fail >= 0 {
					// When this frame's expression fails, so does one that
					// has no frame. Go to an instruction that sees to that.
					out = append(out, instr{op: opJumpFail, fail: i.fail, cut: i.cut, next: int32(len(out)) + 1})
					i = &out[pc]
					i.op, i.a = ucode.OpMark, int32(len(out)-1)
				}
			}
		case ucode.OpUnmark:
			if removed {
				i.op, i.a = opCut, int32(s.depth)
				if s.depth == 0 {
					i.op = opNop
				}
			}
		case ucode.OpEret:
			if removed && s.depth != 1 {
				return code // it never is
			} else if removed {
				i.op = opNop
			}
		case ucode.OpCcase:
			if removed {
				i.op, i.a = opCopy, int32(s.depth)
			}
		case ucode.OpEfail:
			if i.fail >= 0 {
				i.op = opJumpFail
			}
		}
	}
	if !ok {
		return code
	}
	return out
}

// checkLoops replaces every way of going backwards, other than by resuming a
// generator, with opLoop.
func checkLoops(code []instr) []instr {
	checks := map[int32]int32{} // for failure, by destination
	n := len(code)
	for pc := range n {
		i := &code[pc]
		if i.op == ucode.OpGoto && int(i.a) <= pc {
			i.op = opLoop
		}
		if to := i.fail; to >= 0 && int(to) <= pc {
			at, ok := checks[to]
			if !ok {
				at = int32(len(code))
				checks[to] = at
			}
			i.fail = at
			if !ok {
				code = append(code, instr{op: opLoop, a: to, fail: -1, next: at + 1})
			}
		}
	}
	return code
}

// thread makes each instruction skip those after it that do nothing but pass
// control on.
func thread(code []instr) {
	for pc := range code {
		next := code[pc].next
		for range 10 { // there can be empty loops
			if int(next) >= len(code) {
				break
			}
			if i := &code[next]; i.op == opNop {
				next++
			} else if i.op == ucode.OpGoto {
				next = i.a
			} else {
				break
			}
		}
		code[pc].next = next
	}
}

func isArith(op ucode.Op) bool {
	switch op {
	case ucode.OpPlus, ucode.OpMinus, ucode.OpMult, ucode.OpDiv, ucode.OpMod:
		return true
	}
	return isCompare(op)
}

func isCompare(op ucode.Op) bool {
	switch op {
	case ucode.OpNumeq, ucode.OpNumne, ucode.OpNumlt, ucode.OpNumle, ucode.OpNumgt, ucode.OpNumge:
		return true
	}
	return false
}

// pushes reports whether i pushes one value and has no other effect. The value
// of a variable is taken when it is used.
func (i *instr) pushes() bool {
	switch i.op {
	case ucode.OpConst, ucode.OpArg, ucode.OpGlobal, ucode.OpStatic, opArgVal:
		return true
	}
	return false
}

// operand describes an instruction that pushes an operand of a fused one.
func (i *instr) operand() (kind byte, a int32, p *Value) {
	switch i.op {
	case ucode.OpArg, opArgVal:
		return 'L', i.a, nil
	case ucode.OpConst, ucode.OpGlobal, ucode.OpStatic:
		return 'P', 0, i.p
	}
	return 'S', 0, nil
}

// needsOnlyValue reports whether what the instruction at pc pushes is used at
// once, or after evaluating only things that can't change a variable, by an
// operation that wants its value. A variable can then be dereferenced early.
func needsOnlyValue(code []instr, pc int) bool {
	above := 0 // number of values on top of the one in question
	at := int(code[pc].next)
	for range 20 {
		if at >= len(code) {
			return false
		}
		i := &code[at]
		used := 0
		switch op := i.op; {
		case i.pushes(), op == ucode.OpPnull, op == ucode.OpPush1, op == ucode.OpPushn1:
			above++
			at = int(i.next)
			continue
		case op == opCut || op == ucode.OpPop:
			return above == 0
		case op == ucode.OpPret:
			return code[pc].op == ucode.OpArg
		case isArith(op):
			used = 2
		case op == ucode.OpField, op == ucode.OpSize, op == ucode.OpNeg, op == ucode.OpNumber:
			used = 1
		case op == ucode.OpCat, op == ucode.OpEqv, op == ucode.OpNeqv, op == ucode.OpLexeq,
			op == ucode.OpLexne, op == ucode.OpLexlt, op == ucode.OpLexle, op == ucode.OpLexgt,
			op == ucode.OpLexge, op == ucode.OpLconcat, op == ucode.OpPower:
			used = 2
		case op == ucode.OpSubsc:
			// The first operand can be a string variable.
			if above == 1 {
				return false
			}
			used = 2
		case op == ucode.OpAsgn:
			return above == 0
		case op == ucode.OpLlist:
			used = int(i.a)
		default:
			return false
		}
		if above < used {
			return true
		}
		above -= used // and a slot for the result, which it then fills
		at = int(i.next)
	}
	return false
}

// optimize sets p.plain and p.code, given the code as it was linked.
// If the program can be interrupted, there is a check in each loop.
func (p *Proc) optimize(code []instr, interruptible bool) {
	for pc := range code {
		code[pc].next = int32(pc) + 1
		code[pc].fail = -1
	}
	code = elideMarks(code)
	if interruptible {
		code = checkLoops(code)
	}
	thread(code)
	for pc := range code {
		switch i := &code[pc]; i.op {
		case ucode.OpArg:
			if needsOnlyValue(code, pc) {
				i.op = opArgVal
			}
		case ucode.OpGlobal, ucode.OpStatic:
			if needsOnlyValue(code, pc) {
				i.op = ucode.OpConst
			}
		case ucode.OpSubsc, ucode.OpField:
			i.value = needsOnlyValue(code, pc)
		}
	}
	p.plain = code
	p.code = slices.Clone(code)
	for pc := range code {
		p.code[pc] = fuse(code, pc)
	}
}

// fuse returns the instruction that does the work of the longest sequence at pc
// that there is one for, or else the one at pc.
func fuse(code []instr, pc int) instr {
	var seq [7]*instr
	var at [7]int
	end := instr{op: ucode.OpNone}
	for k, q := 0, pc; k < len(seq); k++ {
		seq[k] = &end
		if q < len(code) {
			seq[k], at[k] = &code[q], q
			q = int(code[q].next)
		}
	}
	// covers makes an instruction for the first n of the sequence.
	covers := func(op ucode.Op, n int) instr {
		last := seq[n-1]
		f := instr{op: op, sub: last.op, fail: last.fail, cut: last.cut, next: last.next, value: last.value, a: last.a}
		if length := at[n-1] + 1 - pc; length > 0 && length < 256 {
			f.n = uint8(length)
		} else {
			f.op = ucode.OpNone // it isn't contiguous
		}
		return f
	}
	plain := *seq[0]
	try := func(f instr) instr {
		if f.op == ucode.OpNone {
			return plain
		}
		return f
	}
	// binary finishes an instruction for the operation at position n-1.
	binary := func(op ucode.Op, n int) instr {
		f := covers(op, n)
		f.cut -= 3 // the stack holds that much more when it is evaluated
		if cut := seq[n]; cut.op == opCut && f.op != ucode.OpNone {
			f.mode, f.drop, f.next = dropResult, cut.a-1, cut.next
		}
		return f
	}

	switch seq[0].op {
	case ucode.OpPnull:
		x, y := seq[1], seq[2]
		kx, ax, px := x.operand()
		ky, ay, py := y.operand()

		// x op:= y
		if x.op == ucode.OpArg && seq[2].op == ucode.OpDup {
			y := seq[3]
			ky, ay, py := y.operand()
			if ky != 'S' && isArith(seq[4].op) && seq[5].op == ucode.OpAsgn {
				op := opAugL
				if ky == 'P' {
					op = opAugP
				}
				f := covers(op, 5)
				f.cut -= 5
				f.mode, f.next = assignPush, seq[5].next
				if cut := seq[6]; cut.op == opCut {
					f.mode, f.drop, f.next = assignDrop, cut.a-1, cut.next
				}
				f.a, f.b, f.q = ax, ay, py
				return try(f)
			}
			f := covers(opDupArg, 3)
			f.a = ax
			return try(f)
		}
		if kx != 'S' && ky != 'S' {
			op := ucode.OpNone
			switch kinds := string([]byte{kx, ky}); {
			case isArith(seq[3].op):
				op = map[string]ucode.Op{"LL": opBinLL, "LP": opBinLP, "PL": opBinPL}[kinds]
			case seq[3].op == ucode.OpSubsc:
				op = map[string]ucode.Op{"LL": opSubscLL, "LP": opSubscLP, "PL": opSubscPL}[kinds]
			}
			if op != ucode.OpNone {
				f := binary(op, 4)
				f.a, f.b, f.p, f.q = ax, ay, px, py
				if kx == 'P' {
					f.a = ay
				}
				return try(f)
			}
			// x := y
			if x.op == ucode.OpArg && seq[3].op == ucode.OpAsgn && seq[4].op == opCut {
				op := opAssignL
				if ky == 'P' {
					op = opAssignP
				}
				f := covers(op, 4)
				f.a, f.b, f.q = ax, ay, py
				f.drop, f.next = seq[4].a-1, seq[4].next
				return try(f)
			}
		}
		if seq[1].op == opArgVal && seq[2].op == ucode.OpField {
			f := covers(opFieldL, 3)
			f.b = f.a
			f.a = ax
			return try(f)
		}
		switch x.op {
		case ucode.OpPnull:
			if fuse(code, at[1]).n > 2 {
				return plain // that is better
			}
			return try(covers(opNullNull, 2))
		case ucode.OpArg:
			return try(covers(opNullArg, 2))
		case opArgVal:
			return try(covers(opNullArgVal, 2))
		case ucode.OpConst:
			f := covers(opNullConst, 2)
			f.p = x.p
			return try(f)
		}

	case ucode.OpArg, opArgVal, ucode.OpConst, ucode.OpGlobal, ucode.OpStatic:
		kind, a, p := seq[0].operand()
		var local, other ucode.Op
		switch {
		case isArith(seq[1].op):
			if seq[2].op == ucode.OpAsgn {
				return plain // opAugS is better
			}
			local, other = opBinSL, opBinSP
		case seq[1].op == ucode.OpSubsc:
			local, other = opSubscSL, opSubscSP
		default:
			return plain
		}
		if kind == 'P' {
			local = other
		}
		f := binary(local, 2)
		f.b, f.q = a, p
		return try(f)

	case ucode.OpSubsc:
		return try(binary(opSubscSS, 1))
	case ucode.OpField:
		f := covers(opFieldS, 1)
		f.b = f.a
		return try(f)
	case ucode.OpAsgn:
		if seq[1].op == opCut {
			f := covers(opAssign, 1)
			f.drop, f.next = seq[1].a-1, seq[1].next
			return try(f)
		}
	default:
		if isArith(plain.op) {
			if seq[1].op == ucode.OpAsgn {
				f := covers(opAugS, 1)
				f.cut -= 5
				f.mode, f.next = assignPush, seq[1].next
				if cut := seq[2]; cut.op == opCut {
					f.mode, f.drop, f.next = assignDrop, cut.a-1, cut.next
				}
				return try(f)
			}
			return try(binary(opBinSS, 1))
		}
	}
	return plain
}
