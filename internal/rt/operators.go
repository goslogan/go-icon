package rt

import (
	"math"
	"math/big"
	"math/bits"
	"strings"

	"github.com/goslogan/go-icon/internal/ucode"
)

type builtinFn = func(in *Interp, a []Value) (Value, signal)

// operators is indexed by opcode. Unless keepVars is set, an operator's
// arguments have been dereferenced before it is called.
var operators [ucode.NumOperators]*Proc

func init() {
	def := func(op ucode.Op, name string, nparam int, fn builtinFn) {
		operators[op] = &Proc{name: name, nparam: nparam, fn: fn}
	}
	ref := func(op ucode.Op, name string, nparam int, fn builtinFn) {
		def(op, name, nparam, fn)
		operators[op].keepVars = true
	}
	ref(ucode.OpAsgn, ":=", 2, opAsgn)
	ref(ucode.OpRasgn, "<-", 2, opRasgn)
	ref(ucode.OpSwap, ":=:", 2, opSwap)
	ref(ucode.OpRswap, "<->", 2, opRswap)
	ref(ucode.OpSubsc, "[]", 2, opSubsc)
	ref(ucode.OpSect, "[:]", 3, opSect)
	ref(ucode.OpBang, "!", 1, opBang)
	ref(ucode.OpRandom, "?", 1, opRandom)
	ref(ucode.OpNonnull, "\\", 1, opNonnull)
	ref(ucode.OpNull, "/", 1, opNull)
	def(ucode.OpValue, ".", 1, func(_ *Interp, a []Value) (Value, signal) { return ret(a[0]) })
	def(ucode.OpNumber, "+", 1, opNumber)
	def(ucode.OpNeg, "-", 1, opNeg)
	def(ucode.OpCompl, "~", 1, opCompl)
	def(ucode.OpSize, "*", 1, opSize)
	def(ucode.OpTabmat, "=", 1, opTabmat)
	def(ucode.OpRefresh, "^", 1, opRefresh)
	def(ucode.OpToby, "...", 3, opToby)
	def(ucode.OpCat, "||", 2, opCat)
	def(ucode.OpLconcat, "|||", 2, opLconcat)
	def(ucode.OpEqv, "===", 2, func(_ *Interp, a []Value) (Value, signal) { return holds(equiv(a[0], a[1]), a[1]) })
	def(ucode.OpNeqv, "~===", 2, func(_ *Interp, a []Value) (Value, signal) { return holds(!equiv(a[0], a[1]), a[1]) })
	def(ucode.OpPlus, "+", 2, func(in *Interp, a []Value) (Value, signal) {
		return in.arith(a, addInt, (*big.Int).Add, func(x, y float64) float64 { return x + y })
	})
	def(ucode.OpMinus, "-", 2, func(in *Interp, a []Value) (Value, signal) {
		return in.arith(a, subInt, (*big.Int).Sub, func(x, y float64) float64 { return x - y })
	})
	def(ucode.OpMult, "*", 2, func(in *Interp, a []Value) (Value, signal) {
		return in.arith(a, mulInt, (*big.Int).Mul, func(x, y float64) float64 { return x * y })
	})
	def(ucode.OpDiv, "/", 2, opDiv)
	def(ucode.OpMod, "%", 2, opMod)
	def(ucode.OpPower, "^", 2, opPower)
	def(ucode.OpDiff, "--", 2, opDiff)
	def(ucode.OpInter, "**", 2, opInter)
	def(ucode.OpUnions, "++", 2, opUnion)

	for op, name := range map[ucode.Op]string{
		ucode.OpNumeq: "=", ucode.OpNumne: "~=", ucode.OpNumlt: "<",
		ucode.OpNumle: "<=", ucode.OpNumgt: ">", ucode.OpNumge: ">=",
	} {
		def(op, name, 2, numCompare(op))
	}
	for op, l := range map[ucode.Op]struct {
		name string
		as   ucode.Op
	}{
		ucode.OpLexeq: {"==", ucode.OpNumeq}, ucode.OpLexne: {"~==", ucode.OpNumne},
		ucode.OpLexlt: {"<<", ucode.OpNumlt}, ucode.OpLexle: {"<<=", ucode.OpNumle},
		ucode.OpLexgt: {">>", ucode.OpNumgt}, ucode.OpLexge: {">>=", ucode.OpNumge},
	} {
		def(op, l.name, 2, lexCompare(l.as))
	}
}

// stackArgs returns the number of stack slots an operator's arguments take.
func (p *Proc) stackArgs() int { return p.nparam }

func holds(ok bool, v Value) (Value, signal) {
	if ok {
		return ret(v)
	}
	return fail()
}

// Arithmetic.

func addInt(a, b int64) (int64, bool) {
	c := a + b
	return c, (a^c)&(b^c) >= 0
}

func subInt(a, b int64) (int64, bool) {
	c := a - b
	return c, (a^b)&(a^c) >= 0
}

func mulInt(a, b int64) (int64, bool) {
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	h := int64(hi)
	if a < 0 {
		h -= b
	}
	if b < 0 {
		h -= a
	}
	return int64(lo), h == int64(lo)>>63
}

// numbers converts both operands to a common numeric type. If isReal is not
// set they are integers, and v and w hold them.
func (in *Interp) numbers(a []Value) (v, w Value, x, y float64, isReal, ok bool) {
	v, ok = toNumeric(a[0])
	if !ok {
		in.err(102, a[0])
		return
	}
	a[0] = v // so that an error report shows the converted value
	w, ok = toNumeric(a[1])
	if !ok {
		in.err(102, a[1])
		return
	}
	_, r1 := v.ref.(realTag)
	_, r2 := w.ref.(realTag)
	if r1 || r2 {
		isReal = true
		if x, ok = toReal(v); !ok {
			in.err(102, a[0])
			return
		}
		if y, ok = toReal(w); !ok {
			in.err(102, a[1])
		}
	}
	return
}

func (in *Interp) realResult(f float64) (Value, signal) {
	if math.IsInf(f, 0) {
		return in.errn(204)
	}
	return ret(Real(f))
}

func (in *Interp) arith(a []Value, small func(x, y int64) (int64, bool),
	large func(z, x, y *big.Int) *big.Int, float func(x, y float64) float64) (Value, signal) {
	v, w, x, y, isReal, ok := in.numbers(a)
	if !ok {
		return Null, sigError
	}
	if isReal {
		return in.realResult(float(x, y))
	}
	if v.isInt() && w.isInt() {
		if n, ok := small(v.n, w.n); ok {
			return ret(Int(n))
		}
	}
	return in.bigResult(large(new(big.Int), toBig(v), toBig(w)))
}

func opDiv(in *Interp, a []Value) (Value, signal) {
	v, w, x, y, isReal, ok := in.numbers(a)
	switch {
	case !ok:
		return Null, sigError
	case isReal:
		if y == 0 {
			return in.errn(204)
		}
		return in.realResult(x / y)
	case w.isInt() && w.n == 0:
		return in.errn(201)
	case v.isInt() && w.isInt() && w.n != -1:
		return ret(Int(v.n / w.n))
	}
	return in.bigResult(new(big.Int).Quo(toBig(v), toBig(w)))
}

func opMod(in *Interp, a []Value) (Value, signal) {
	v, w, x, y, isReal, ok := in.numbers(a)
	switch {
	case !ok:
		return Null, sigError
	case isReal:
		if y == 0 {
			return in.errn(204)
		}
		return ret(Real(math.Mod(x, y)))
	case w.isInt() && w.n == 0:
		return in.err(202, w)
	case v.isInt() && w.isInt():
		return ret(Int(v.n % w.n))
	}
	return in.bigResult(new(big.Int).Rem(toBig(v), toBig(w)))
}

func opPower(in *Interp, a []Value) (Value, signal) {
	v, ok := toNumeric(a[0])
	if !ok {
		return in.err(102, a[0])
	}
	w, ok := toNumeric(a[1])
	if !ok {
		return in.err(102, a[1])
	}
	_, r1 := v.ref.(realTag)
	_, r2 := w.ref.(realTag)
	if !r1 && !r2 {
		return in.intPower(v, w)
	}
	if r1 && w.isInt() {
		return in.realIntPower(v.real(), w.n)
	}
	x, ok := toReal(v)
	if !ok {
		return in.err(102, a[0])
	}
	y, ok := toReal(w)
	if !ok {
		return in.err(102, a[1])
	}
	if x == 0 && y <= 0 {
		return in.errn(204)
	}
	if x < 0 && r2 {
		return in.errn(206)
	}
	return in.realResult(math.Pow(x, y))
}

func (in *Interp) intPower(x, y Value) (Value, signal) {
	e := toBig(y)
	if x.isInt() && x.n >= -1 && x.n <= 1 || e.Sign() <= 0 {
		// The base is trivial, or else the result is.
		switch {
		case x.isInt() && x.n == 0 && e.Sign() <= 0:
			return in.errn(204)
		case x.isInt() && x.n == 0:
			return ret(Int(0))
		case e.Sign() == 0 || x.isInt() && x.n == 1:
			return ret(Int(1))
		case x.isInt() && x.n == -1:
			if e.Bit(0) == 0 {
				return ret(Int(1))
			}
			return ret(x)
		}
		return ret(Int(0))
	}
	const maxBits = 1 << 33
	if !y.isInt() || y.n > maxBits/int64(toBig(x).BitLen()) {
		return in.errn(307)
	}
	return in.bigResult(new(big.Int).Exp(toBig(x), e, nil))
}

func (in *Interp) realIntPower(x float64, n int64) (Value, signal) {
	if x == 0 && n <= 0 {
		return in.errn(204)
	}
	r := 1.0
	if n < 0 {
		n = -1 - n
		x = 1 / x
		r = x
	}
	for ; n > 0; n >>= 1 {
		if n&1 != 0 {
			r *= x
		}
		x *= x
	}
	return in.realResult(r)
}

func opNumber(in *Interp, a []Value) (Value, signal) {
	if v, ok := toNumeric(a[0]); ok {
		return ret(v)
	}
	return in.err(102, a[0])
}

func opNeg(in *Interp, a []Value) (Value, signal) {
	v, ok := toNumeric(a[0])
	if !ok {
		return in.err(102, a[0])
	}
	if _, isReal := v.ref.(realTag); isReal {
		return ret(Real(-v.real()))
	}
	if v.isInt() && v.n != math.MinInt64 {
		return ret(Int(-v.n))
	}
	return in.bigResult(new(big.Int).Neg(toBig(v)))
}

func numCompare(op ucode.Op) builtinFn {
	return func(in *Interp, a []Value) (Value, signal) {
		v, w, x, y, isReal, ok := in.numbers(a)
		if !ok {
			return Null, sigError
		}
		if isReal {
			if x != x || y != y { // NaN
				return holds(op == ucode.OpNumne, Real(y))
			}
			return holds(compareHolds(op, cmpInt(x, y)), Real(y))
		}
		if v.isInt() && w.isInt() {
			return holds(compareHolds(op, cmpInt(v.n, w.n)), w)
		}
		return holds(compareHolds(op, toBig(v).Cmp(toBig(w))), w)
	}
}

func lexCompare(op ucode.Op) builtinFn {
	return func(in *Interp, a []Value) (Value, signal) {
		x, ok := toStr(a[0])
		if !ok {
			return in.err(103, a[0])
		}
		y, ok := toStr(a[1])
		if !ok {
			return in.err(103, a[1])
		}
		return holds(compareHolds(op, strings.Compare(x, y)), Str(y))
	}
}

// Strings, csets, and structures.

func opCat(in *Interp, a []Value) (Value, signal) {
	x, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	y, ok := toStr(a[1])
	if !ok {
		return in.err(103, a[1])
	}
	return ret(Str(in.strs.concat(x, y)))
}

func opLconcat(in *Interp, a []Value) (Value, signal) {
	x, ok := a[0].ref.(*List)
	if !ok {
		return in.err(108, a[0])
	}
	y, ok := a[1].ref.(*List)
	if !ok {
		return in.err(108, a[1])
	}
	vals := make([]Value, 0, x.size+y.size)
	vals = append(append(vals, x.values()...), y.values()...)
	return ret(Value{in.newList(vals), 0})
}

func opCompl(in *Interp, a []Value) (Value, signal) {
	c, ok := toCset(a[0])
	if !ok {
		return in.err(104, a[0])
	}
	return ret(combine(c, c, func(x, _ uint32) uint32 { return ^x }))
}

// twoSets handles the operators on csets and sets. onSets gets two sets.
func (in *Interp) twoSets(a []Value, onSets func(x, y *Set) *Set, onBits func(x, y uint32) uint32) (Value, signal) {
	x, ok1 := a[0].ref.(*Set)
	y, ok2 := a[1].ref.(*Set)
	if ok1 && ok2 {
		return ret(Value{onSets(x, y), 0})
	}
	c, ok := toCset(a[0])
	if !ok {
		return in.err(120, a[0])
	}
	d, ok := toCset(a[1])
	if !ok {
		return in.err(120, a[1])
	}
	return ret(combine(c, d, onBits))
}

// selectFrom makes a set of the members of src whose presence in other is as
// given by want.
func (in *Interp) selectFrom(src, other *Set, want bool) *Set {
	s := in.newSet(src.size)
	src.each(func(e *hashElem) bool {
		if found, _ := other.find(e.key, e.hash); (found != nil) == want {
			_, lp := s.find(e.key, e.hash)
			s.add(lp, &hashElem{hash: e.hash, key: e.key})
		}
		return true
	})
	if s.sparse() {
		s.shrink()
	}
	return s
}

func opDiff(in *Interp, a []Value) (Value, signal) {
	return in.twoSets(a, func(x, y *Set) *Set { return in.selectFrom(x, y, false) },
		func(x, y uint32) uint32 { return x &^ y })
}

func opInter(in *Interp, a []Value) (Value, signal) {
	return in.twoSets(a, func(x, y *Set) *Set {
		if x.size > y.size {
			x, y = y, x
		}
		return in.selectFrom(x, y, true)
	}, func(x, y uint32) uint32 { return x & y })
}

func (in *Interp) copySet(x *Set) *Set {
	in.setSer++
	s := &Set{}
	s.id = in.setSer
	s.copyFrom(&x.hashTable)
	return s
}

func opUnion(in *Interp, a []Value) (Value, signal) {
	return in.twoSets(a, func(x, y *Set) *Set {
		if x.size < y.size {
			x, y = y, x
		}
		s := in.copySet(x)
		y.each(func(e *hashElem) bool {
			if found, lp := s.find(e.key, e.hash); found == nil {
				s.add(lp, &hashElem{hash: e.hash, key: e.key})
				if s.crowded() {
					s.grow()
				}
			}
			return true
		})
		return s
	}, func(x, y uint32) uint32 { return x | y })
}

func opSize(in *Interp, a []Value) (Value, signal) {
	switch r := a[0].ref.(type) {
	case strPtr:
		return ret(Int(a[0].n))
	case *List:
		return ret(Int(r.size))
	case *Table:
		return ret(Int(r.size))
	case *Set:
		return ret(Int(r.size))
	case *Cset:
		return ret(Int(int64(r.count())))
	case *Record:
		return ret(Int(int64(len(r.vals))))
	case *Coexpr:
		return ret(Int(r.size))
	}
	if s, ok := toStr(a[0]); ok {
		return ret(Int(int64(len(s))))
	}
	return in.err(112, a[0])
}

func opNonnull(in *Interp, a []Value) (Value, signal) { return holds(!in.deref(a[0]).isNull(), a[0]) }

func opNull(in *Interp, a []Value) (Value, signal) { return holds(in.deref(a[0]).isNull(), a[0]) }

func opRefresh(in *Interp, a []Value) (Value, signal) {
	c, ok := a[0].ref.(*Coexpr)
	if !ok {
		return in.err(118, a[0])
	}
	if c.compiled.body != nil {
		return ret(in.Create(c.compiled.body, c.compiled.vars...))
	}
	if c.origin == nil {
		return in.err(215, a[0])
	}
	return ret(Value{in.newCoexpr(c.origin, c.vars, c.entry), 0})
}

// Generators.

// genFunc is a generator that needs no state beyond what it closes over.
type genFunc func(in *Interp) (Value, signal)

func (f genFunc) resume(in *Interp) (Value, signal) { return f(in) }

// generate starts a generator by asking for its first result.
func (in *Interp) generate(g generator) (Value, signal) {
	v, sig := g.resume(in)
	if sig == sigReturn || sig == sigSuspend {
		return in.suspend(v, g)
	}
	return v, sig
}

type tobyGen struct{ i, to, by int64 }

func (g *tobyGen) resume(*Interp) (Value, signal) {
	next, ok := addInt(g.i, g.by)
	if !ok || g.by > 0 && next > g.to || g.by < 0 && next < g.to {
		return fail()
	}
	g.i = next
	return ret(Int(next))
}

func opToby(in *Interp, a []Value) (Value, signal) {
	var n [3]int64
	for i := range n {
		var ok bool
		if n[i], ok = toInt(a[i]); !ok {
			return in.err(101, a[i])
		}
	}
	if n[2] == 0 {
		return in.err(211, Int(0))
	}
	if n[2] > 0 && n[0] > n[1] || n[2] < 0 && n[0] < n[1] {
		return fail()
	}
	return in.suspend(Int(n[0]), &tobyGen{n[0], n[1], n[2]})
}

// substring returns a reference to part of the string variable v.
func substring(v Value, pos, length int64) Value {
	if s, ok := v.ref.(*subsRef); ok {
		v, pos = s.v, s.pos+pos-1
	}
	return Value{&subsRef{v, pos, length}, 0}
}

func opBang(in *Interp, a []Value) (Value, signal) {
	v := a[0]
	x := in.deref(v)
	i := int64(0)
	if v.isVar() && x.isStr() {
		return in.generate(genFunc(func(in *Interp) (Value, signal) {
			cur := in.deref(v)
			s, ok := cur.asStr()
			if !ok {
				return in.err(103, cur)
			}
			if i++; i > int64(len(s)) {
				return fail()
			}
			return ret(substring(v, i, 1))
		}))
	}
	switch r := x.ref.(type) {
	case *List:
		b, k := r.head, -1
		return in.generate(genFunc(func(*Interp) (Value, signal) {
			for k++; b != nil; b, k = b.next, 0 {
				if k < b.used {
					return ret(Value{elemRef{b}, int64(b.slot(k))})
				}
			}
			return fail()
		}))
	case *File:
		if r.mode&modeRead == 0 {
			return in.err(212, x)
		}
		return in.generate(genFunc(func(in *Interp) (Value, signal) {
			s, ok := r.readLine(in)
			return holds(ok, Str(s))
		}))
	case *Table:
		g := newHashGen(&r.hashTable)
		return in.generate(genFunc(func(*Interp) (Value, signal) {
			e := g.next()
			if e == nil {
				return fail()
			}
			return ret(Value{&tableRef{r, e.key, e.hash}, 0})
		}))
	case *Set:
		g := newHashGen(&r.hashTable)
		return in.generate(genFunc(func(*Interp) (Value, signal) {
			e := g.next()
			if e == nil {
				return fail()
			}
			return ret(e.key)
		}))
	case *Record:
		return in.generate(genFunc(func(*Interp) (Value, signal) {
			if i++; i > int64(len(r.vals)) {
				return fail()
			}
			return ret(Value{fieldRef{r}, i - 1})
		}))
	}
	s, ok := toStr(x)
	if !ok {
		return in.err(116, x)
	}
	return in.generate(genFunc(func(*Interp) (Value, signal) {
		if i++; i > int64(len(s)) {
			return fail()
		}
		return ret(Str(s[i-1 : i]))
	}))
}

// rand returns the next pseudo-random number, in the range 0 to 1.
func (in *Interp) rand() float64 {
	in.random = (1103515245*in.random + 453816694) & 0x7FFFFFFF
	return float64(in.random) * 4.65661286e-10
}

// randTo returns a random integer from 1 to n.
func (in *Interp) randTo(n int64) int64 { return int64(in.rand()*float64(n)) + 1 }

// randToBig is like randTo for big integers. It uses the magnitude of n. Each
// 32 bits come from a new random number, so that, as elsewhere, a program gets
// the same sequence as with the C implementation.
func (in *Interp) randToBig(n *big.Int) Value {
	r, d := new(big.Int), new(big.Int)
	digits := uint(n.BitLen()+31) / 32
	for i := uint(0); i <= digits; i++ {
		d.SetInt64(int64(in.rand() * (1 << 32)))
		r.Or(r, d.Lsh(d, 32*i))
	}
	r.Mod(r, d.Abs(n))
	return bigInt(r.Add(r, big.NewInt(1)))
}

func opRandom(in *Interp, a []Value) (Value, signal) {
	v := a[0]
	x := in.deref(v)
	if x.isStr() && v.isVar() {
		if x.n == 0 {
			return fail()
		}
		return ret(substring(v, in.randTo(x.n), 1))
	}
	pick := func(h *hashTable) *hashElem {
		if h.size == 0 {
			return nil
		}
		n := in.randTo(h.size)
		var found *hashElem
		h.each(func(e *hashElem) bool {
			if n--; n == 0 {
				found = e
			}
			return n > 0
		})
		return found
	}
	switch r := x.ref.(type) {
	case *List:
		if r.size == 0 {
			return fail()
		}
		return ret(r.at(in.randTo(r.size)))
	case *Record:
		if len(r.vals) == 0 {
			return fail()
		}
		return ret(Value{fieldRef{r}, in.randTo(int64(len(r.vals))) - 1})
	case *Table:
		if e := pick(&r.hashTable); e != nil {
			return ret(Value{&tableRef{r, e.key, e.hash}, 0})
		}
		return fail()
	case *Set:
		if e := pick(&r.hashTable); e != nil {
			return ret(e.key)
		}
		return fail()
	case strPtr, *Cset:
		s, _ := toStr(x)
		if len(s) == 0 {
			return fail()
		}
		n := in.randTo(int64(len(s)))
		return ret(Str(s[n-1 : n]))
	}
	n, ok := toInt(x)
	switch {
	case !ok:
		if v, isInt := toInteger(x); isInt {
			return ret(in.randToBig(v.ref.(*big.Int)))
		}
		return in.err(113, x)
	case n < 0:
		return in.err(205, Int(n))
	case n == 0:
		return ret(Real(in.rand()))
	}
	return ret(Int(in.randTo(n)))
}

// Subscripting.

func opSubsc(in *Interp, a []Value) (Value, signal) {
	v := a[0]
	x := in.deref(v)
	y := in.deref(a[1])
	a[1] = y
	switch r := x.ref.(type) {
	case *Table:
		return ret(Value{&tableRef{r, y, hash(y)}, 0})
	case *List:
		i, ok := toInt(y)
		if !ok {
			return in.badIndex(y)
		}
		p, ok := cvPos(i, r.size)
		if !ok || p > r.size {
			return fail()
		}
		return ret(r.at(p))
	case *Record:
		n := int64(len(r.vals))
		if i, ok := toInt(y); ok {
			p, ok := cvPos(i, n)
			if !ok || p > n {
				return fail()
			}
			return ret(Value{fieldRef{r}, p - 1})
		}
		if name, ok := y.asStr(); ok {
			for i, f := range r.con.fields {
				if f == name {
					return ret(Value{fieldRef{r}, int64(i)})
				}
			}
			return fail()
		}
		return in.badIndex(y)
	}
	s, ok := toStr(x)
	if !ok {
		return in.err(114, x)
	}
	i, ok := toInt(y)
	if !ok {
		return in.badIndex(y)
	}
	p, ok := cvPos(i, int64(len(s)))
	if !ok || p > int64(len(s)) {
		return fail()
	}
	if v.isVar() && x.isStr() {
		return ret(substring(v, p, 1))
	}
	return ret(Str(s[p-1 : p]))
}

// badIndex deals with a subscript that is not a 64-bit integer: one that is
// merely too big is out of range, but anything else is an error.
func (in *Interp) badIndex(y Value) (Value, signal) {
	if _, ok := toInteger(y); ok {
		return fail()
	}
	return in.err(101, y)
}

func opSect(in *Interp, a []Value) (Value, signal) {
	v := a[0]
	x := in.deref(v)
	l, isList := x.ref.(*List)
	var s string
	var size int64
	if isList {
		size = l.size
	} else {
		var ok bool
		if s, ok = toStr(x); !ok {
			return in.err(110, x)
		}
		size = int64(len(s))
	}
	var p [2]int64
	for k := range p {
		y := in.deref(a[k+1])
		i, ok := toInt(y)
		if !ok {
			return in.badIndex(y)
		}
		p[k] = i
	}
	for k := range p {
		var ok bool
		if p[k], ok = cvPos(p[k], size); !ok {
			return fail()
		}
	}
	i, j := min(p[0], p[1]), max(p[0], p[1])
	switch {
	case isList:
		return ret(Value{in.newList(l.section(i, j)), 0})
	case v.isVar() && x.isStr():
		return ret(substring(v, i, j-i))
	}
	return ret(Str(s[i-1 : j-1]))
}

// Assignment.

// assign stores x, which must be dereferenced, in the variable v.
func (in *Interp) assign(v, x Value) signal {
	switch r := v.ref.(type) {
	case *Value:
		*r = x
	case elemRef:
		r.slots[v.n] = x
	case fieldRef:
		r.vals[v.n] = x
	case *tableRef:
		r.t.assign(r.key, r.hash, x)
	case *subsRef:
		s, ok := toStr(x)
		if !ok {
			_, sig := in.err(103, x)
			return sig
		}
		whole := in.deref(r.v)
		w, ok := whole.asStr()
		if !ok {
			_, sig := in.err(103, whole)
			return sig
		}
		end := r.pos - 1 + r.len
		if end > int64(len(w)) {
			_, sig := in.errn(205)
			return sig
		}
		n := Str(w[:r.pos-1] + s + w[end:])
		r.len = int64(len(s))
		return in.assign(r.v, n)
	case kwTag:
		return in.assignKeyword(v.n, x)
	default:
		_, sig := in.err(111, v)
		return sig
	}
	return sigReturn
}

func (in *Interp) assignKeyword(k int64, x Value) signal {
	switch k {
	case kwSubject:
		s, ok := toStr(x)
		if !ok {
			_, sig := in.err(103, x)
			return sig
		}
		in.subject, in.pos = Str(s), 1
		return sigReturn
	case kwProgname:
		s, ok := toStr(x)
		if !ok {
			_, sig := in.err(103, x)
			return sig
		}
		in.progname = Str(s)
		return sigReturn
	case kwEventCode, kwEventSource, kwEventValue:
		in.events[k-kwEventCode] = x
		return sigReturn
	}
	n, ok := toInt(x)
	if !ok {
		_, sig := in.err(101, x)
		return sig
	}
	switch k {
	case kwPos:
		p, ok := cvPos(n, in.subject.n)
		if !ok {
			return sigFail
		}
		in.pos = p
	case kwRandom:
		in.random = n
	case kwTrace:
		in.trace = n
	case kwDump:
		in.dump = n
	case kwError:
		in.errorKw = n
	}
	return sigReturn
}

func opAsgn(in *Interp, a []Value) (Value, signal) {
	if !a[0].isVar() {
		return in.err(111, a[0])
	}
	a[1] = in.deref(a[1])
	return a[0], in.assign(a[0], a[1])
}

func opRasgn(in *Interp, a []Value) (Value, signal) {
	v := a[0]
	if !v.isVar() {
		return in.err(111, v)
	}
	old := in.deref(v)
	if sig := in.assign(v, in.deref(a[1])); sig != sigReturn {
		return Null, sig
	}
	return in.suspend(v, genFunc(func(in *Interp) (Value, signal) {
		if sig := in.assign(v, old); sig != sigReturn {
			return Null, sig
		}
		return fail()
	}))
}

// swapper holds what is needed to exchange the values of two variables, and
// to put them back.
type swapper struct {
	v, w Value // the variables
	x, y Value // their original values

	// If v and w are substrings of the same variable then assigning to one
	// can move the other. These are the distances that v and w will move.
	moveV, moveW int64
}

func (in *Interp) newSwapper(v, w Value) *swapper {
	p := &swapper{v: v, w: w, x: in.deref(v), y: in.deref(w)}
	s, ok1 := v.ref.(*subsRef)
	t, ok2 := w.ref.(*subsRef)
	if ok1 && ok2 && s.v == t.v {
		if s.pos > t.pos {
			p.moveV = s.len - t.len
		} else if t.pos > s.pos {
			p.moveW = t.len - s.len
		}
	}
	return p
}

// store assigns a to v and b to w. dir is 1 when swapping, -1 when undoing.
func (p *swapper) store(in *Interp, a, b Value, dir int64) signal {
	if sig := in.assign(p.v, a); sig != sigReturn {
		return sig
	}
	if p.moveW != 0 {
		p.w.ref.(*subsRef).pos += dir * p.moveW
	}
	if sig := in.assign(p.w, b); sig != sigReturn {
		return sig
	}
	if p.moveV != 0 {
		p.v.ref.(*subsRef).pos += dir * p.moveV
	}
	return sigReturn
}

func (p *swapper) resume(in *Interp) (Value, signal) {
	if sig := p.store(in, p.x, p.y, -1); sig != sigReturn {
		return Null, sig
	}
	return fail()
}

// swap exchanges the operands, returning the means of undoing it.
func (in *Interp) swap(a []Value) (*swapper, signal) {
	for _, v := range a[:2] {
		if !v.isVar() {
			_, sig := in.err(111, v)
			return nil, sig
		}
	}
	p := in.newSwapper(a[0], a[1])
	return p, p.store(in, p.y, p.x, 1)
}

func opSwap(in *Interp, a []Value) (Value, signal) {
	_, sig := in.swap(a)
	return a[0], sig
}

func opRswap(in *Interp, a []Value) (Value, signal) {
	p, sig := in.swap(a)
	if sig != sigReturn {
		return Null, sig
	}
	return in.suspend(a[0], p)
}
