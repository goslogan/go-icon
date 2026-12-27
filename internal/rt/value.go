// Package rt is the Icon runtime: values, operators, built-in functions, and
// the virtual machine that runs linked ucode. All state hangs off an Interp,
// so interpreters are independent of one another.
package rt

import (
	"math"
	"math/big"
	"unsafe"
)

// Value is an Icon value or a reference to a variable. It plays the role of
// the C implementation's descriptor. The zero Value is &null.
//
// ref determines the type:
//
//	nil         null
//	intTag      integer, in n
//	realTag     real, as IEEE bits in n
//	strPtr      string, with its length in n
//	*big.Int    integer that does not fit in 64 bits
//	*Cset, *File, *Proc, *Record, *List, *Set, *Table, *Coexpr
//
// and, for variables only:
//
//	*Value      named variable
//	elemRef     list element, slot n
//	fieldRef    record field n
//	*subsRef    substring of a variable
//	*tableRef   table element
//	kwTag       keyword variable n
//
// Using empty structs for the scalar tags means that making a scalar Value
// does not allocate.
type Value struct {
	ref any
	n   int64
}

type (
	intTag   struct{}
	realTag  struct{}
	kwTag    struct{}
	strPtr   *byte
	elemRef  struct{ *listBlock }
	fieldRef struct{ *Record }
)

// subsRef is a substring trapped variable: assigning to it replaces part of
// the string held by v.
type subsRef struct {
	v        Value
	pos, len int64
}

// tableRef is a table element trapped variable. The element is looked up only
// when the reference is used.
type tableRef struct {
	t    *Table
	key  Value
	hash uint64
}

// Null is the null value.
var Null Value

// Int returns an Icon integer.
func Int(i int64) Value { return Value{intTag{}, i} }

// Real returns an Icon real.
func Real(f float64) Value { return Value{realTag{}, int64(math.Float64bits(f))} }

// Str returns an Icon string. Icon strings are sequences of bytes.
func Str(s string) Value { return Value{strPtr(unsafe.StringData(s)), int64(len(s))} }

// bigInt returns an integer value, using the small form when b fits.
func bigInt(b *big.Int) Value {
	if b.IsInt64() {
		return Int(b.Int64())
	}
	return Value{b, 0}
}

func (v Value) isNull() bool { return v.ref == nil }

func (v Value) isInt() bool { _, ok := v.ref.(intTag); return ok }

func (v Value) isStr() bool { _, ok := v.ref.(strPtr); return ok }

func (v Value) real() float64 { return math.Float64frombits(uint64(v.n)) }

// simpleReal returns the value of a real, or of an integer that isn't big.
func (v *Value) simpleReal() (float64, bool) {
	switch v.ref.(type) {
	case realTag:
		return math.Float64frombits(uint64(v.n)), true
	case intTag:
		return float64(v.n), true
	}
	return 0, false
}

// str returns the contents of a string value.
func (v Value) str() string { return unsafe.String((*byte)(v.ref.(strPtr)), int(v.n)) }

// asStr returns the contents of v if it is a string.
func (v Value) asStr() (string, bool) {
	if p, ok := v.ref.(strPtr); ok {
		return unsafe.String((*byte)(p), int(v.n)), true
	}
	return "", false
}

// isVar reports whether v is a reference to a variable.
func (v Value) isVar() bool {
	switch v.ref.(type) {
	case *Value, elemRef, fieldRef, *subsRef, *tableRef, kwTag:
		return true
	}
	return false
}

// Keyword variables.
const (
	kwSubject = iota
	kwPos
	kwRandom
	kwTrace
	kwDump
	kwError
	kwProgname
	kwEventCode
	kwEventSource
	kwEventValue
)

func kwVar(k int64) Value { return Value{kwTag{}, k} }

// deref returns the value of a variable, or v itself if it is not one.
func (in *Interp) deref(v Value) Value {
	switch r := v.ref.(type) {
	case *Value:
		return *r
	case elemRef:
		return r.slots[v.n]
	case fieldRef:
		return r.vals[v.n]
	case *tableRef:
		if e, _ := r.t.find(r.key, r.hash); e != nil {
			return e.val
		}
		return r.t.def
	case *subsRef:
		s, ok := in.deref(r.v).asStr()
		if !ok {
			in.fatal(103, in.deref(r.v))
		}
		if r.pos+r.len-1 > int64(len(s)) {
			in.fatal(205)
		}
		return Str(s[r.pos-1 : r.pos-1+r.len])
	case kwTag:
		return in.kwValue(v.n)
	}
	return v
}

func (in *Interp) kwValue(k int64) Value {
	switch k {
	case kwSubject:
		return in.subject
	case kwPos:
		return Int(in.pos)
	case kwRandom:
		return Int(in.random)
	case kwTrace:
		return Int(in.trace)
	case kwDump:
		return Int(in.dump)
	case kwError:
		return Int(in.errorKw)
	case kwProgname:
		return in.progname
	default:
		return in.events[k-kwEventCode]
	}
}

// Proc is a procedure, built-in function, operator, or record constructor.
type Proc struct {
	name     string
	nparam   int // negative for a variable number of arguments
	keepVars bool
	kind     procKind
	fn       func(in *Interp, a []Value) (Value, signal)

	// Icon procedures only.
	code    []instr // optimized
	plain   []instr // the same without fused instructions
	consts  []Value
	src     *procSource
	nargs   int // number of formal parameters
	nlocals int // arguments and dynamic locals
	fstatic int
	room    int  // stack space to have ready
	stub    bool // for a call from Go; hidden from the program

	// In a program compiled to Go, a procedure has one of these instead of code.
	goProc GoProc
	goGen  GoGenerator

	// Record constructors only.
	fields  []string
	fieldAt []int32 // indexed by field id; -1 if there is no such field
	serial  int64
}

type procKind uint8

const (
	kindFunction procKind = iota
	kindProcedure
	kindRecord
)

// Record is a record instance.
type Record struct {
	id   int64
	con  *Proc
	vals []Value
}

func (p *Proc) newRecord() *Record {
	p.serial++
	return &Record{id: p.serial, con: p, vals: make([]Value, len(p.fields))}
}

// Cset is an immutable set of byte values.
type Cset struct {
	bits  [8]uint32
	chars string // the members in order, once they have been asked for
}

func newCset(s string) *Cset {
	c := &Cset{}
	for i := 0; i < len(s); i++ {
		c.bits[s[i]>>5] |= 1 << (s[i] & 31)
	}
	return c
}

func (c *Cset) has(b byte) bool { return c.bits[b>>5]>>(b&31)&1 != 0 }

func (c *Cset) count() int {
	return len(c.str())
}

func (c *Cset) str() string {
	if c.chars != "" {
		return c.chars
	}
	var buf [256]byte
	n := 0
	for i := range 256 {
		if c.has(byte(i)) {
			buf[n] = byte(i)
			n++
		}
	}
	c.chars = string(buf[:n])
	return c.chars
}

func combine(a, b *Cset, f func(x, y uint32) uint32) Value {
	c := &Cset{}
	for i := range c.bits {
		c.bits[i] = f(a.bits[i], b.bits[i])
	}
	return Value{c, 0}
}
