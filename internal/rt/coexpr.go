package rt

// Coexpr is a co-expression: a separate thread of evaluation with its own
// stacks. The fields from stk on hold its registers while it is not running.
type Coexpr struct {
	id   int64
	size int64   // number of results produced
	busy bool    // it can't be activated, because of a call from or to Go
	host *Coexpr // Interp.host at the time of the activation it is waiting for

	// The environment in which it was created, for making fresh copies.
	origin *frame
	vars   []Value
	entry  int

	activators []activator
	wantsValue bool // waiting for the outcome of an activation

	stk      []Value
	sp       int
	marks    []mark
	efp, gfp int32
	fr       *frame
	pc       int
	nscan    int // number of marks of kind markScan

	compiled goCoexpr // instead of all from origin on, in a compiled program
}

// activator counts consecutive activations by the same co-expression, so that
// a long-running loop does not make the stack of activators grow.
type activator struct {
	c     *Coexpr
	count int
}

func (c *Coexpr) pushActivator(a *Coexpr) {
	if n := len(c.activators); n > 0 && c.activators[n-1].c == a {
		c.activators[n-1].count++
		return
	}
	c.activators = append(c.activators, activator{a, 1})
}

func (c *Coexpr) popActivator() *Coexpr {
	top := &c.activators[len(c.activators)-1]
	a := top.c
	if top.count--; top.count == 0 {
		c.activators = c.activators[:len(c.activators)-1]
	}
	return a
}

func (c *Coexpr) saved(sp int, fr *frame, pc int) { c.sp, c.fr, c.pc = sp, fr, pc }

// grow makes room for need more values, returning nil if the stack would be
// too big.
func (c *Coexpr) grow(sp, need int) []Value {
	stk := c.stk
	n := sp + need + 1
	if n <= len(stk) {
		return stk
	}
	if n > maxStack {
		return nil
	}
	s := make([]Value, max(n, 2*len(stk)))
	copy(s, stk[:sp])
	c.stk = s
	return s
}

// unwind restores the scanning environment for every scan suspended at or
// above c.marks[bottom], which are about to be discarded.
func (c *Coexpr) unwind(in *Interp, bottom int, fr *frame) {
	for i := len(c.marks) - 1; i >= bottom; i-- {
		if m := &c.marks[i]; m.kind == markScan {
			m.gen.(*scanGen).unwind(in, fr)
			m.gen = nil
			c.nscan--
		}
	}
}

// create makes a co-expression that starts at entry in fr's procedure, with
// its own copy of the arguments and locals.
func (in *Interp) create(fr *frame, entry int) *Coexpr {
	origin := *fr
	return in.newCoexpr(&origin, append([]Value(nil), fr.vars...), entry)
}

func (in *Interp) newCoexpr(origin *frame, vars []Value, entry int) *Coexpr {
	in.coexprSer++
	fr := &frame{
		proc: origin.proc,
		vars: append([]Value(nil), vars...),
		ret:  origin.ret,
		// The caller is recorded separately, as it is needed only to report
		// where the procedure was called from.
		callSite: origin.callSite,
		efp:      -1,
		gfp:      -1,
		scan:     origin.scan,
	}
	return &Coexpr{
		id:     in.coexprSer,
		origin: origin,
		vars:   vars,
		entry:  entry,
		stk:    make([]Value, fr.proc.room+16),
		sp:     2,
		efp:    -1,
		gfp:    -1,
		fr:     fr,
		pc:     entry,
	}
}

// transmit makes next the current co-expression, giving it v if it is waiting
// for a value.
func (in *Interp) transmit(from, next *Coexpr, v Value, how string) {
	if from.fr.owns(v) {
		v = in.deref(v)
	}
	if next.wantsValue && next.sp > 0 {
		next.stk[next.sp-1] = v
	}
	if in.trace != 0 {
		in.trace--
		in.traceSwitch(from, next, v, how)
	}
	in.cur = next
}
