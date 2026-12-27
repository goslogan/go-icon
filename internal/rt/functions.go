package rt

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"
)

// builtins holds the built-in functions.
var builtins = map[string]*Proc{}

// IsBuiltin reports whether name is a built-in function, for the linker.
func IsBuiltin(name string) bool { return builtins[name] != nil }

func init() {
	def := func(name string, nparam int, fn builtinFn) {
		builtins[name] = &Proc{name: name, nparam: nparam, fn: fn}
	}

	// String scanning and analysis.
	def("any", 4, fnAny)
	def("bal", 6, fnBal)
	def("find", 4, fnFind)
	def("many", 4, fnMany)
	def("match", 4, fnMatch)
	def("move", 1, fnMove)
	def("pos", 1, fnPos)
	def("tab", 1, fnTab)
	def("upto", 4, fnUpto)

	// Strings.
	def("center", 3, pad(center))
	def("left", 3, pad(left))
	def("right", 3, pad(right))
	def("char", 1, fnChar)
	def("ord", 1, fnOrd)
	def("detab", -2, fnDetab)
	def("entab", -2, fnEntab)
	def("map", 3, fnMap)
	def("repl", 2, fnRepl)
	def("reverse", 1, fnReverse)
	def("trim", 2, fnTrim)

	// Types and conversion.
	def("copy", 1, fnCopy)
	def("cset", 1, func(_ *Interp, a []Value) (Value, signal) {
		c, ok := toCset(a[0])
		return holds(ok, Value{c, 0})
	})
	def("image", 1, func(_ *Interp, a []Value) (Value, signal) { return ret(Str(image(a[0]))) })
	def("integer", 1, func(_ *Interp, a []Value) (Value, signal) {
		v, ok := toInteger(a[0])
		return holds(ok, v)
	})
	def("numeric", 1, func(_ *Interp, a []Value) (Value, signal) {
		v, ok := toNumeric(a[0])
		return holds(ok, v)
	})
	def("real", 1, func(_ *Interp, a []Value) (Value, signal) {
		f, ok := toReal(a[0])
		return holds(ok, Real(f))
	})
	def("string", 1, func(_ *Interp, a []Value) (Value, signal) {
		s, ok := toStr(a[0])
		return holds(ok, Str(s))
	})
	def("type", 1, func(_ *Interp, a []Value) (Value, signal) { return ret(Str(typeName(a[0]))) })
	def("proc", 2, fnProc)
	def("args", 1, fnArgs)
	def("serial", 1, fnSerial)

	// Structures.
	def("delete", 2, fnDelete)
	def("get", 1, removeElem((*List).get))
	def("pop", 1, removeElem((*List).get))
	def("pull", 1, removeElem((*List).pull))
	def("insert", 3, fnInsert)
	def("key", 1, fnKey)
	def("list", 2, fnList)
	def("member", 2, fnMember)
	def("push", -2, addElems((*List).push))
	def("put", -2, addElems((*List).put))
	def("set", 1, fnSet)
	def("sort", 2, fnSort)
	def("sortf", 2, fnSortf)
	def("table", 1, func(in *Interp, a []Value) (Value, signal) { return ret(Value{in.newTable(a[0]), 0}) })

	// Arithmetic.
	def("abs", 1, fnAbs)
	def("iand", 2, bitOp((*big.Int).And))
	def("ior", 2, bitOp((*big.Int).Or))
	def("ixor", 2, bitOp((*big.Int).Xor))
	def("icom", 1, fnIcom)
	def("ishift", 2, fnIshift)
	def("seq", 2, fnSeq)
	def("atan", 2, fnAtan)
	def("log", 2, fnLog)
	def("sin", 1, mathOp(math.Sin, 0))
	def("cos", 1, mathOp(math.Cos, 0))
	def("tan", 1, mathOp(math.Tan, 204))
	def("exp", 1, mathOp(math.Exp, 204))
	def("asin", 1, mathOp(math.Asin, 205))
	def("acos", 1, mathOp(math.Acos, 205))
	def("sqrt", 1, mathOp(math.Sqrt, 205))
	def("dtor", 1, mathOp(func(x float64) float64 { return x * math.Pi / 180 }, 0))
	def("rtod", 1, mathOp(func(x float64) float64 { return x * 180 / math.Pi }, 0))

	// Input, output, and the system.
	def("chdir", 1, fnChdir)
	def("close", 1, fnClose)
	def("flush", 1, fnFlush)
	def("open", 3, fnOpen)
	def("read", 1, fnRead)
	def("reads", 2, fnReads)
	def("remove", 1, fnRemove)
	def("rename", 2, fnRename)
	def("seek", 2, fnSeek)
	def("stop", -1, fnStop)
	def("system", 1, fnSystem)
	def("where", 1, fnWhere)
	def("write", -1, fnWrite)
	def("writes", -1, fnWrites)
	def("delay", 1, fnDelay)
	def("exit", 1, fnExit)
	def("getenv", 1, fnGetenv)

	// Debugging and errors.
	def("collect", 2, fnCollect)
	def("display", 2, fnDisplay)
	def("errorclear", 0, func(in *Interp, _ []Value) (Value, signal) {
		in.errNum, in.errText, in.errValue, in.haveErrVal = 0, "", Null, false
		return ret(Null)
	})
	def("function", 0, fnFunction)
	def("name", 1, fnName)
	builtins["name"].keepVars = true
	def("runerr", -2, fnRunerr)
	def("variable", 1, fnVariable)

	for _, name := range []string{"loadfunc", "fattrib", "getch", "getche", "kbhit"} {
		def(name, -1, func(in *Interp, _ []Value) (Value, signal) { return in.errn(121) })
	}
}

// lookupProc finds a procedure given its name: a global procedure, or an
// operator with the given number of arguments, or a function.
func (in *Interp) lookupProc(name string, arity int) *Proc {
	for i, n := range in.globalNames {
		if n == name {
			if in.compiled {
				p, _ := in.globalVars[i].ref.(*Proc)
				return p
			}
			p, _ := in.globals[i].ref.(*Proc)
			return p
		}
	}
	return in.lookupBuiltin(name, arity)
}

func (in *Interp) lookupBuiltin(name string, arity int) *Proc {
	if name == "" {
		return nil
	}
	if !isAlpha(name[0]) {
		for _, p := range operators {
			if p != nil && p.name == name && p.nparam == arity {
				return p
			}
		}
		return nil
	}
	return in.builtins[name]
}

// intArg converts an argument to an integer, with a default if it is null.
func (in *Interp) intArg(v Value, def int64) (int64, signal) {
	if v.isNull() {
		return def, sigReturn
	}
	n, ok := toInt(v)
	if !ok {
		_, sig := in.err(101, v)
		return 0, sig
	}
	return n, sigReturn
}

// Strings.

// pad makes a function that fits a string to a width. If the string is the
// longer, put must return a part of it.
func pad(put func(s string, n int, fill string) string) builtinFn {
	return func(in *Interp, a []Value) (Value, signal) {
		s, ok := toStr(a[0])
		if !ok {
			return in.err(103, a[0])
		}
		n, sig := in.intArg(a[1], 1)
		if sig != sigReturn {
			return Null, sig
		}
		fill := " "
		if !a[2].isNull() {
			if fill, ok = toStr(a[2]); !ok {
				return in.err(103, a[2])
			}
		}
		a[1], a[2] = Int(n), Str(fill)
		if n < 0 || n > maxRepl {
			return in.err(205, a[1])
		}
		if fill == "" {
			fill = " "
		}
		return ret(Str(put(s, int(n), fill)))
	}
}

// maxRepl limits the length of a new string.
const maxRepl = 1 << 40

func left(s string, n int, fill string) string {
	if n <= len(s) {
		return s[:n]
	}
	b := make([]byte, n)
	fillFromRight(b, fill)
	copy(b, s)
	return unsafeStr(b)
}

func right(s string, n int, fill string) string {
	if n <= len(s) {
		return s[len(s)-n:]
	}
	b := make([]byte, n)
	fillFromLeft(b, fill)
	copy(b[n-len(s):], s)
	return unsafeStr(b)
}

func center(s string, n int, fill string) string {
	if n <= len(s) {
		k := (len(s) - n + 1) >> 1
		return s[k : k+n]
	}
	b := make([]byte, n)
	half := n / 2
	fillFromRight(b[half:], fill)
	fillFromLeft(b[:half], fill)
	k := half - len(s)/2
	if n%2 == 0 && len(s)%2 == 1 {
		k--
	}
	copy(b[k:], s)
	return unsafeStr(b)
}

func fillFromLeft(b []byte, fill string) {
	for i := 0; i < len(b); {
		i += copy(b[i:], fill)
	}
}

func fillFromRight(b []byte, fill string) {
	for n := len(b); n > 0; {
		k := min(n, len(fill))
		copy(b[n-k:n], fill[len(fill)-k:])
		n -= k
	}
}

func fnChar(in *Interp, a []Value) (Value, signal) {
	n, ok := toInt(a[0])
	if !ok {
		return in.err(101, a[0])
	}
	if n < 0 || n > 255 {
		return in.err(205, Int(n))
	}
	return ret(Str(string([]byte{byte(n)})))
}

func fnOrd(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	if len(s) != 1 {
		return in.err(205, Str(s))
	}
	return ret(Int(int64(s[0])))
}

// tabStops works out columns for detab and entab.
type tabStops struct {
	stops          []int64
	next           int
	last, interval int64
}

func (in *Interp) tabStops(a []Value) (*tabStops, signal) {
	t := &tabStops{last: 1, interval: 8}
	for i, v := range a {
		n, ok := toInt(v)
		if !ok {
			_, sig := in.err(101, v)
			return nil, sig
		}
		if i == 0 && n <= 1 || i > 0 && n <= t.stops[i-1] {
			_, sig := in.err(210, Int(n))
			return nil, sig
		}
		t.stops = append(t.stops, n)
	}
	return t, sigReturn
}

func (t *tabStops) reset() { t.next, t.last = 0, 1 }

// after returns the first tab stop beyond col. Past the last stop given, the
// interval between the last two is repeated.
func (t *tabStops) after(col int64) int64 {
	for t.next < len(t.stops) && col >= t.stops[t.next] {
		t.next++
		if t.next == len(t.stops) {
			t.interval = t.stops[t.next-1] - t.last
		} else {
			t.last = t.stops[t.next-1]
		}
	}
	if t.next >= len(t.stops) {
		return col + t.interval - (col-t.last)%t.interval
	}
	return t.stops[t.next]
}

func isPrint(c byte) bool { return c >= ' ' && c < 0x7f }

func fnDetab(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	t, sig := in.tabStops(a[1:])
	if sig != sigReturn {
		return Null, sig
	}
	out := make([]byte, 0, len(s)+16)
	col := int64(1)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\t' {
			for target := t.after(col); col < target; col++ {
				out = append(out, ' ')
			}
			continue
		}
		out = append(out, c)
		switch {
		case c == '\b':
			col--
			t.reset()
		case c == '\n' || c == '\r':
			col = 1
			t.reset()
		case isPrint(c):
			col++
		}
	}
	return ret(Str(string(out)))
}

func fnEntab(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	t, sig := in.tabStops(a[1:])
	if sig != sigReturn {
		return Null, sig
	}
	out := make([]byte, 0, len(s))
	inserted := false
	col := int64(1)
	for i := 0; i < len(s); {
		c := s[i]
		i++
		out = append(out, c)
		switch {
		case c == '\b':
			col--
			t.reset()
		case c == '\n' || c == '\r':
			col = 1
			t.reset()
		case c == '\t':
			col = t.after(col)
		case c == ' ':
			target := col + 1
			for i < len(s) && s[i] == ' ' {
				target++
				i++
			}
			if target-col > 1 {
				nt := t.after(col)
				drop := true
				if nt == col+1 {
					// Don't use a tab in place of a single space, unless
					// more tabs follow.
					if nt1 := t.after(nt); nt1 > target {
						col++
						nt = nt1
						drop = false
					}
				}
				if drop {
					out = out[:len(out)-1]
				}
				for nt <= target {
					inserted = true
					out = append(out, '\t')
					col = nt
					nt = t.after(nt)
				}
				for ; col < target; col++ {
					out = append(out, ' ')
				}
			}
			col = target
		case isPrint(c):
			col++
		}
	}
	if !inserted {
		return ret(Str(s))
	}
	return ret(Str(string(out)))
}

func fnMap(in *Interp, a []Value) (Value, signal) {
	s := [3]string{1: csUcase.str(), 2: csLcase.str()}
	for i := range s {
		if i > 0 && a[i].isNull() {
			continue
		}
		var ok bool
		if s[i], ok = toStr(a[i]); !ok {
			return in.err(103, a[i])
		}
	}
	if len(s[1]) != len(s[2]) {
		return in.errn(208)
	}
	var tab [256]byte
	for i := range tab {
		tab[i] = byte(i)
	}
	for i := 0; i < len(s[1]); i++ {
		tab[s[1][i]] = s[2][i]
	}
	b := []byte(s[0])
	for i, c := range b {
		b[i] = tab[c]
	}
	return ret(Str(unsafeStr(b)))
}

func fnRepl(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	n, ok := toInt(a[1])
	if !ok {
		return in.err(101, a[1])
	}
	if n < 0 || len(s) > 0 && n > maxRepl/int64(len(s)) {
		return in.err(205, Int(n))
	}
	if len(s) == 0 {
		return ret(Str(""))
	}
	return ret(Str(strings.Repeat(s, int(n))))
}

func fnReverse(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	b := []byte(s)
	slices.Reverse(b)
	return ret(Str(unsafeStr(b)))
}

func fnTrim(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	c := newCset(" ")
	if !a[1].isNull() {
		if c, ok = toCset(a[1]); !ok {
			return in.err(104, a[1])
		}
	}
	n := len(s)
	for n > 0 && c.has(s[n-1]) {
		n--
	}
	return ret(Str(s[:n]))
}

// Types.

func typeName(v Value) string {
	switch r := v.ref.(type) {
	case nil:
		return "null"
	case intTag, *big.Int:
		return "integer"
	case realTag:
		return "real"
	case strPtr:
		return "string"
	case *Cset:
		return "cset"
	case *File:
		return "file"
	case *Proc:
		return "procedure"
	case *List:
		return "list"
	case *Set:
		return "set"
	case *Table:
		return "table"
	case *Coexpr:
		return "co-expression"
	case *Record:
		return r.con.name
	}
	panic("rt: type of a variable")
}

func fnCopy(in *Interp, a []Value) (Value, signal) {
	switch r := a[0].ref.(type) {
	case *List:
		return ret(Value{in.newList(r.values()), 0})
	case *Table:
		in.tableSer++
		t := &Table{def: r.def}
		t.id = in.tableSer
		t.copyFrom(&r.hashTable)
		return ret(Value{t, 0})
	case *Set:
		return ret(Value{in.copySet(r), 0})
	case *Record:
		c := r.con.newRecord()
		copy(c.vals, r.vals)
		return ret(Value{c, 0})
	}
	return ret(a[0])
}

func makeRecord(con *Proc) builtinFn {
	return func(_ *Interp, a []Value) (Value, signal) {
		r := con.newRecord()
		copy(r.vals, a)
		return ret(Value{r, 0})
	}
}

func fnProc(in *Interp, a []Value) (Value, signal) {
	if _, ok := a[0].ref.(*Proc); ok {
		return ret(a[0])
	}
	name, ok := toStr(a[0])
	if !ok {
		return fail()
	}
	n, sig := in.intArg(a[1], 1)
	if sig != sigReturn {
		return Null, sig
	}
	if n < 0 || n > 3 {
		return in.err(205, Int(n))
	}
	var p *Proc
	if n == 0 {
		p = in.lookupBuiltin(name, 0)
	} else {
		p = in.lookupProc(name, int(n))
	}
	return holds(p != nil, Value{p, 0})
}

func fnArgs(in *Interp, a []Value) (Value, signal) {
	p, ok := a[0].ref.(*Proc)
	if !ok {
		return in.err(106, a[0])
	}
	return ret(Int(int64(p.nparam)))
}

func fnSerial(_ *Interp, a []Value) (Value, signal) {
	switch r := a[0].ref.(type) {
	case *List:
		return ret(Int(r.id))
	case *Set:
		return ret(Int(r.id))
	case *Table:
		return ret(Int(r.id))
	case *Record:
		return ret(Int(r.id))
	case *Coexpr:
		return ret(Int(r.id))
	}
	return fail()
}

// Structures.

func addElems(add func(*List, Value)) builtinFn {
	return func(in *Interp, a []Value) (Value, signal) {
		l, ok := a[0].ref.(*List)
		if !ok {
			return in.err(108, a[0])
		}
		if len(a) == 1 {
			add(l, Null)
		}
		for _, v := range a[1:] {
			add(l, v)
		}
		return ret(a[0])
	}
}

func removeElem(take func(*List) (Value, bool)) builtinFn {
	return func(in *Interp, a []Value) (Value, signal) {
		l, ok := a[0].ref.(*List)
		if !ok {
			return in.err(108, a[0])
		}
		v, ok := take(l)
		return holds(ok, v)
	}
}

func fnDelete(in *Interp, a []Value) (Value, signal) {
	switch r := a[0].ref.(type) {
	case *Set:
		r.delete(a[1])
	case *Table:
		r.delete(a[1])
	default:
		return in.err(122, a[0])
	}
	return ret(a[0])
}

func fnInsert(in *Interp, a []Value) (Value, signal) {
	switch r := a[0].ref.(type) {
	case *Set:
		r.insert(a[1])
	case *Table:
		r.assign(a[1], hash(a[1]), a[2])
	default:
		return in.err(122, a[0])
	}
	return ret(a[0])
}

func fnMember(in *Interp, a []Value) (Value, signal) {
	var h *hashTable
	switch r := a[0].ref.(type) {
	case *Set:
		h = &r.hashTable
	case *Table:
		h = &r.hashTable
	default:
		return in.err(122, a[0])
	}
	e, _ := h.find(a[1], hash(a[1]))
	return holds(e != nil, a[1])
}

func fnKey(in *Interp, a []Value) (Value, signal) {
	t, ok := a[0].ref.(*Table)
	if !ok {
		return in.err(124, a[0])
	}
	g := newHashGen(&t.hashTable)
	return in.generate(genFunc(func(*Interp) (Value, signal) {
		e := g.next()
		if e == nil {
			return fail()
		}
		return ret(e.key)
	}))
}

func fnList(in *Interp, a []Value) (Value, signal) {
	n, sig := in.intArg(a[0], 0)
	if sig != sigReturn {
		return Null, sig
	}
	if n < 0 {
		return in.err(205, Int(n))
	}
	if n > 1<<32 {
		return in.errn(307)
	}
	vals := make([]Value, n)
	if !a[1].isNull() {
		for i := range vals {
			vals[i] = a[1]
		}
	}
	return ret(Value{in.newList(vals), 0})
}

func fnSet(in *Interp, a []Value) (Value, signal) {
	if a[0].isNull() {
		return ret(Value{in.newSet(0), 0})
	}
	l, ok := a[0].ref.(*List)
	if !ok {
		return in.err(108, a[0])
	}
	s := in.newSet(l.size)
	for _, v := range l.values() {
		hn := hash(v)
		if e, lp := s.find(v, hn); e == nil {
			s.add(lp, &hashElem{hash: hn, key: v})
		}
	}
	return ret(Value{s, 0})
}

// elements returns the members of a set, a list, or a record, as a new slice.
func elements(v Value) ([]Value, bool) {
	switch r := v.ref.(type) {
	case *List:
		return r.values(), true
	case *Record:
		return slices.Clone(r.vals), true
	case *Set:
		vals := make([]Value, 0, r.size)
		r.each(func(e *hashElem) bool {
			vals = append(vals, e.key)
			return true
		})
		return vals, true
	}
	return nil, false
}

func fnSort(in *Interp, a []Value) (Value, signal) {
	if vals, ok := elements(a[0]); ok {
		slices.SortStableFunc(vals, anyCmp)
		return ret(Value{in.newList(vals), 0})
	}
	t, ok := a[0].ref.(*Table)
	if !ok {
		return in.err(115, a[0])
	}
	n, sig := in.intArg(a[1], 1)
	if sig != sigReturn {
		return Null, sig
	}
	if n < 1 || n > 4 {
		return in.err(205, Int(n))
	}
	type pair struct{ key, val, list Value }
	var pairs []pair
	out := in.newList(nil)
	t.each(func(e *hashElem) bool {
		p := pair{key: e.key, val: e.val}
		if n <= 2 {
			p.list = Value{in.newList([]Value{e.key, e.val}), 0}
		}
		pairs = append(pairs, p)
		return true
	})
	slices.SortStableFunc(pairs, func(x, y pair) int {
		if n%2 == 1 {
			return anyCmp(x.key, y.key)
		}
		return anyCmp(x.val, y.val)
	})
	vals := make([]Value, 0, 2*len(pairs))
	for _, p := range pairs {
		if n <= 2 {
			vals = append(vals, p.list)
		} else {
			vals = append(vals, p.key, p.val)
		}
	}
	if len(vals) > 0 {
		out.head.slots, out.head.used, out.size = vals, len(vals), int64(len(vals))
	}
	return ret(Value{out, 0})
}

func fnSortf(in *Interp, a []Value) (Value, signal) {
	vals, ok := elements(a[0])
	if !ok {
		return in.err(125, a[0])
	}
	n, sig := in.intArg(a[1], 1)
	if sig != sigReturn {
		return Null, sig
	}
	if n == 0 {
		return in.err(205, Int(n))
	}
	field := func(v Value) (Value, bool) {
		switch r := v.ref.(type) {
		case *Record:
			if p, ok := cvPos(n, int64(len(r.vals))); ok && p <= int64(len(r.vals)) {
				return r.vals[p-1], true
			}
		case *List:
			if p, ok := cvPos(n, r.size); ok && p <= r.size {
				return in.deref(r.at(p)), true
			}
		}
		return Null, false
	}
	slices.SortStableFunc(vals, func(x, y Value) int {
		if k := sortOrder(x); k == sortOrder(y) && (k == sortOrder(Value{(*List)(nil), 0}) || k == sortOrder(Value{(*Record)(nil), 0})) {
			f, ok1 := field(x)
			g, ok2 := field(y)
			switch {
			case ok1 && ok2:
				if c := anyCmp(f, g); c != 0 {
					return c
				}
			case ok1:
				return 1
			case ok2:
				return -1
			}
		}
		return anyCmp(x, y)
	})
	return ret(Value{in.newList(vals), 0})
}

func sortedIndexes(names []string) []int {
	idx := make([]int, len(names))
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(a, b int) int { return strings.Compare(names[a], names[b]) })
	return idx
}

// Arithmetic.

func fnAbs(in *Interp, a []Value) (Value, signal) {
	v, ok := toNumeric(a[0])
	if !ok {
		return in.err(102, a[0])
	}
	if _, isReal := v.ref.(realTag); isReal {
		return ret(Real(math.Abs(v.real())))
	}
	if v.isInt() && v.n >= 0 {
		return ret(v)
	}
	return in.bigResult(new(big.Int).Abs(toBig(v)))
}

func bitOp(op func(z, x, y *big.Int) *big.Int) builtinFn {
	return func(in *Interp, a []Value) (Value, signal) {
		var x [2]Value
		for i := range x {
			var ok bool
			if x[i], ok = toInteger(a[i]); !ok {
				return in.err(101, a[i])
			}
		}
		return in.bigResult(op(new(big.Int), toBig(x[0]), toBig(x[1])))
	}
}

func fnIcom(in *Interp, a []Value) (Value, signal) {
	v, ok := toInteger(a[0])
	if !ok {
		return in.err(101, a[0])
	}
	return in.bigResult(new(big.Int).Not(toBig(v)))
}

func fnIshift(in *Interp, a []Value) (Value, signal) {
	v, ok := toInteger(a[0])
	if !ok {
		return in.err(101, a[0])
	}
	n, ok := toInt(a[1])
	if !ok {
		return in.err(101, a[1])
	}
	b := toBig(v)
	if n > 1<<33 {
		return in.errn(307)
	}
	if n >= 0 {
		return in.bigResult(new(big.Int).Lsh(b, uint(n)))
	}
	if n < -int64(b.BitLen()) {
		n = -int64(b.BitLen()) - 1
	}
	return in.bigResult(new(big.Int).Rsh(b, uint(-n)))
}

func fnSeq(in *Interp, a []Value) (Value, signal) {
	from, sig := in.intArg(a[0], 1)
	if sig != sigReturn {
		return Null, sig
	}
	by, sig := in.intArg(a[1], 1)
	if sig != sigReturn {
		return Null, sig
	}
	if by == 0 {
		return in.err(211, Int(0))
	}
	return in.suspend(Int(from), genFunc(func(in *Interp) (Value, signal) {
		var ok bool
		if from, ok = addInt(from, by); !ok {
			return in.errn(203)
		}
		return ret(Int(from))
	}))
}

// mathOp makes a function of a real. If the result is not finite, errNum is
// the error to report, unless it is 0.
func mathOp(f func(float64) float64, errNum int) builtinFn {
	return func(in *Interp, a []Value) (Value, signal) {
		x, ok := toReal(a[0])
		if !ok {
			return in.err(102, a[0])
		}
		y := f(x)
		if errNum == 204 && math.IsInf(y, 0) {
			return in.errn(204)
		}
		if errNum == 205 && math.IsNaN(y) {
			return in.err(205, Real(x))
		}
		return ret(Real(y))
	}
}

func fnAtan(in *Interp, a []Value) (Value, signal) {
	x, ok := toReal(a[0])
	if !ok {
		return in.err(102, a[0])
	}
	if a[1].isNull() {
		return ret(Real(math.Atan(x)))
	}
	y, ok := toReal(a[1])
	if !ok {
		return in.err(102, a[1])
	}
	return ret(Real(math.Atan2(x, y)))
}

func fnLog(in *Interp, a []Value) (Value, signal) {
	x, ok := toReal(a[0])
	if !ok {
		return in.err(102, a[0])
	}
	if x <= 0 {
		return in.err(205, Real(x))
	}
	if a[1].isNull() {
		return ret(Real(math.Log(x)))
	}
	b, ok := toReal(a[1])
	if !ok {
		return in.err(102, a[1])
	}
	if b <= 1 {
		return in.err(205, Real(b))
	}
	return ret(Real(math.Log(x) / math.Log(b)))
}

// The system.

func fnDelay(in *Interp, a []Value) (Value, signal) {
	n, ok := toInt(a[0])
	if !ok {
		return in.err(101, a[0])
	}
	t := time.NewTimer(time.Duration(n) * time.Millisecond)
	defer t.Stop()
	select {
	case <-t.C:
	case <-in.Context().Done():
		in.stop.Store(true)
		in.checkInterrupt()
	}
	return ret(Null)
}

func fnExit(in *Interp, a []Value) (Value, signal) {
	n, sig := in.intArg(a[0], 0)
	if sig != sigReturn {
		return Null, sig
	}
	in.exit(int(n))
	return fail()
}

func fnGetenv(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	v, ok := in.sys.Getenv(s)
	return holds(ok, Str(v))
}

// Debugging and errors.

// fnCollect only counts the request, leaving collection to Go.
func fnCollect(in *Interp, a []Value) (Value, signal) {
	region, sig := in.intArg(a[0], 0)
	if sig != sigReturn {
		return Null, sig
	}
	need, sig := in.intArg(a[1], 0)
	if sig != sigReturn {
		return Null, sig
	}
	if need < 0 {
		return in.err(205, Int(need))
	}
	if region < 0 || region >= int64(len(in.collections)) {
		return in.err(205, Int(region))
	}
	in.collections[0]++
	if region > 0 {
		in.collections[region]++
	}
	return ret(Null)
}

func fnDisplay(in *Interp, a []Value) (Value, signal) {
	n, sig := in.intArg(a[0], in.level)
	if sig != sigReturn {
		return Null, sig
	}
	f := in.errout
	if !a[1].isNull() {
		var ok bool
		if f, ok = a[1].ref.(*File); !ok {
			return in.err(105, a[1])
		}
	}
	if f.mode&modeWrite == 0 {
		return in.err(213, a[1])
	}
	if n < 0 {
		return in.err(205, Int(n))
	}
	in.display(f, n)
	return ret(Null)
}

func fnFunction(in *Interp, _ []Value) (Value, signal) {
	var names []string
	for n := range in.builtins {
		names = append(names, n)
	}
	slices.Sort(names)
	return in.generate(genFunc(func(*Interp) (Value, signal) {
		if len(names) == 0 {
			return fail()
		}
		n := names[0]
		names = names[1:]
		return ret(Str(n))
	}))
}

func fnRunerr(in *Interp, a []Value) (Value, signal) {
	n, ok := toInt(a[0])
	if !ok {
		return in.err(101, a[0])
	}
	if n <= 0 {
		return in.err(205, Int(n))
	}
	if len(a) > 1 {
		return in.err(int(n), a[1])
	}
	return in.errn(int(n))
}

func (in *Interp) global(i int) *Value {
	if in.compiled {
		return in.globalVars[i]
	}
	return &in.globals[i]
}

func (in *Interp) varName(v Value) string {
	switch r := v.ref.(type) {
	case *subsRef:
		return fmt.Sprintf("%s[%d:%d]", in.varName(r.v), r.pos, r.pos+r.len)
	case *tableRef:
		return "T[" + image(r.key) + "]"
	case kwTag:
		return "&" + [...]string{"subject", "pos", "random", "trace", "dump",
			"error", "progname", "eventcode", "eventsource", "eventvalue"}[v.n]
	case elemRef:
		i := int(v.n) - r.first
		if i < 0 {
			i += len(r.slots)
		}
		for b := r.prev; b != nil; b = b.prev {
			i += b.used
		}
		return fmt.Sprintf("L[%d]", i+1)
	case fieldRef:
		return r.con.name + "." + r.con.fields[v.n]
	case *Value:
		if in.compiled {
			if in.frame != nil {
				if i := slices.Index(in.frame.vars, r); i >= 0 {
					return in.frame.names[i]
				}
			}
			if i := slices.Index(in.globalVars, r); i >= 0 {
				return in.globalNames[i]
			}
			return "(unknown)"
		}
		fr := in.cur.fr
		p := fr.proc
		if i := indexOf(r, fr.vars); i >= 0 {
			return p.src.names[i]
		}
		if i := indexOf(r, in.globals); i >= 0 {
			return in.globalNames[i]
		}
		if i := indexOf(r, in.statics) - p.fstatic + p.nlocals; i >= p.nlocals && i < len(p.src.names) {
			return p.src.names[i]
		}
	}
	return "(unknown)"
}

func fnName(in *Interp, a []Value) (Value, signal) {
	if !a[0].isVar() {
		return in.err(111, a[0])
	}
	return ret(Str(in.varName(a[0])))
}

func fnVariable(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	if s != "" && s[0] == '&' {
		switch s {
		case "&error", "&pos", "&progname", "&random", "&subject", "&trace", "&dump":
			return keywords[s[1:]].fn(in, nil)
		}
		return fail()
	}
	if in.frame != nil {
		if i := slices.Index(in.frame.names, s); i >= 0 {
			return ret(Value{in.frame.vars[i], 0})
		}
	} else if fr := in.cur.fr; fr != nil {
		p := fr.proc
		for i, n := range p.src.names {
			if n == s {
				if i < p.nlocals {
					return ret(Value{&fr.vars[i], 0})
				}
				return ret(Value{&in.statics[p.fstatic+i-p.nlocals], 0})
			}
		}
	}
	for i, n := range in.globalNames {
		if n == s {
			return ret(Value{in.global(i), 0})
		}
	}
	return fail()
}
