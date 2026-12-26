package rt

import "strings"

// advance moves &pos to p, producing the substring passed over, and puts
// &pos back when resumed.
func (in *Interp) advance(p int64) (Value, signal) {
	old := in.pos
	in.pos = p
	return in.suspend(Str(in.subject.str()[min(old, p)-1:max(old, p)-1]), posGen(old))
}

// posGen restores &pos.
type posGen int64

func (old posGen) resume(in *Interp) (Value, signal) {
	if int64(old) > in.subject.n+1 {
		return in.err(205, Int(in.pos))
	}
	in.pos = int64(old)
	return fail()
}

func opTabmat(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	if !strings.HasPrefix(in.subject.str()[in.pos-1:], s) {
		return fail()
	}
	return in.advance(in.pos + int64(len(s)))
}

func fnMove(in *Interp, a []Value) (Value, signal) {
	n, ok := toInt(a[0])
	if !ok {
		return in.err(101, a[0])
	}
	p, ok := addInt(in.pos, n)
	if !ok || p < 1 || p > in.subject.n+1 {
		return fail()
	}
	return in.advance(p)
}

func fnTab(in *Interp, a []Value) (Value, signal) {
	n, ok := toInt(a[0])
	if !ok {
		return in.err(101, a[0])
	}
	p, ok := cvPos(n, in.subject.n)
	if !ok {
		return fail()
	}
	return in.advance(p)
}

func fnPos(in *Interp, a []Value) (Value, signal) {
	n, ok := toInt(a[0])
	if !ok {
		return in.err(101, a[0])
	}
	p, ok := cvPos(n, in.subject.n)
	return holds(ok && p == in.pos, Int(p))
}

// analysisArgs interprets the last three arguments of the string analysis
// functions, giving the string and the positions i and j with i <= j. On
// failure sig is not sigReturn.
func (in *Interp) analysisArgs(a []Value) (s string, i, j int64, sig signal) {
	from := int64(1)
	if a[0].isNull() {
		s = in.subject.str()
		from = in.pos
	} else {
		var ok bool
		if s, ok = toStr(a[0]); !ok {
			_, sig = in.err(103, a[0])
			return
		}
	}
	n := int64(len(s))
	i, j = from, n+1
	for k, p := range []*int64{&i, &j} {
		arg := a[k+1]
		if arg.isNull() {
			continue
		}
		x, ok := toInt(arg)
		if !ok {
			_, sig = in.err(101, arg)
			return
		}
		if *p, ok = cvPos(x, n); !ok {
			sig = sigFail
			return
		}
	}
	if i > j {
		i, j = j, i
	}
	return
}

func fnAny(in *Interp, a []Value) (Value, signal) {
	s, i, j, sig := in.analysisArgs(a[1:])
	if sig != sigReturn {
		return Null, sig
	}
	c, ok := toCset(a[0])
	if !ok {
		return in.err(104, a[0])
	}
	return holds(i < j && c.has(s[i-1]), Int(i+1))
}

func fnMany(in *Interp, a []Value) (Value, signal) {
	s, i, j, sig := in.analysisArgs(a[1:])
	if sig != sigReturn {
		return Null, sig
	}
	c, ok := toCset(a[0])
	if !ok {
		return in.err(104, a[0])
	}
	start := i
	for i < j && c.has(s[i-1]) {
		i++
	}
	return holds(i > start, Int(i))
}

func fnMatch(in *Interp, a []Value) (Value, signal) {
	s, i, j, sig := in.analysisArgs(a[1:])
	if sig != sigReturn {
		return Null, sig
	}
	x, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	return holds(strings.HasPrefix(s[i-1:j-1], x), Int(i+int64(len(x))))
}

func fnFind(in *Interp, a []Value) (Value, signal) {
	s, i, j, sig := in.analysisArgs(a[1:])
	if sig != sigReturn {
		return Null, sig
	}
	x, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	return in.generate(&findGen{x, s, i, j})
}

// findGen generates the positions of x in s[i:j].
type findGen struct {
	x, s string
	i, j int64
}

func (g *findGen) resume(*Interp) (Value, signal) {
	if g.i > g.j {
		return fail()
	}
	k := strings.Index(g.s[g.i-1:g.j-1], g.x)
	if k < 0 {
		g.i = g.j + 1
		return fail()
	}
	g.i += int64(k) + 1
	return ret(Int(g.i - 1))
}

func fnUpto(in *Interp, a []Value) (Value, signal) {
	s, i, j, sig := in.analysisArgs(a[1:])
	if sig != sigReturn {
		return Null, sig
	}
	c, ok := toCset(a[0])
	if !ok {
		return in.err(104, a[0])
	}
	return in.generate(&uptoGen{c, s, i, j})
}

// uptoGen generates the positions of members of c in s[i:j].
type uptoGen struct {
	c    *Cset
	s    string
	i, j int64
}

func (g *uptoGen) resume(*Interp) (Value, signal) {
	for g.i < g.j {
		if g.i++; g.c.has(g.s[g.i-2]) {
			return ret(Int(g.i - 1))
		}
	}
	return fail()
}

func fnBal(in *Interp, a []Value) (Value, signal) {
	s, i, j, sig := in.analysisArgs(a[3:])
	if sig != sigReturn {
		return Null, sig
	}
	var c [3]*Cset
	for k, def := range []*Cset{csAll, newCset("("), newCset(")")} {
		c[k] = def
		if !a[k].isNull() {
			var ok bool
			if c[k], ok = toCset(a[k]); !ok {
				return in.err(104, a[k])
			}
		}
	}
	depth := 0
	started := false
	return in.generate(genFunc(func(*Interp) (Value, signal) {
		for i < j {
			ch := s[i-1]
			if !started && depth == 0 && c[0].has(ch) {
				started = true // continue from here when resumed
				return ret(Int(i))
			}
			started = false
			if c[1].has(ch) {
				depth++
			} else if c[2].has(ch) {
				depth--
			}
			if depth < 0 {
				return fail()
			}
			i++
		}
		return fail()
	}))
}
