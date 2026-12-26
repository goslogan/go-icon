package rt

import (
	"math/big"
	"strings"
)

// equiv implements x === y.
func equiv(x, y Value) bool {
	switch r := x.ref.(type) {
	case nil:
		return y.ref == nil
	case intTag:
		return y.isInt() && x.n == y.n
	case strPtr:
		s, ok := y.asStr()
		return ok && len(s) == int(x.n) && s == x.str()
	case realTag:
		_, ok := y.ref.(realTag)
		// Identical bits count as equal, even for NaN.
		return ok && (x.n == y.n || x.real() == y.real())
	case *big.Int:
		b, ok := y.ref.(*big.Int)
		return ok && r.Cmp(b) == 0
	case *Cset:
		c, ok := y.ref.(*Cset)
		return ok && r.bits == c.bits
	}
	return x.ref == y.ref
}

// sortOrder gives the collating order of types.
func sortOrder(v Value) int {
	switch v.ref.(type) {
	case nil:
		return 0
	case intTag, *big.Int:
		return 1
	case realTag:
		return 2
	case strPtr:
		return 3
	case *Cset:
		return 4
	case *File:
		return 5
	case *Coexpr:
		return 6
	case *Proc:
		return 7
	case *List:
		return 8
	case *Set:
		return 9
	case *Table:
		return 10
	case *Record:
		return 11
	}
	panic("rt: unknown type in sort")
}

func cmpInt[T int | int64 | float64](a, b T) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// anyCmp compares any two values, for sorting.
func anyCmp(x, y Value) int {
	if c := cmpInt(sortOrder(x), sortOrder(y)); c != 0 {
		return c
	}
	switch a := x.ref.(type) {
	case intTag:
		if y.isInt() {
			return cmpInt(x.n, y.n)
		}
		return toBig(x).Cmp(toBig(y))
	case *big.Int:
		return a.Cmp(toBig(y))
	case realTag:
		return cmpInt(x.real(), y.real())
	case strPtr:
		return strings.Compare(x.str(), y.str())
	case *Cset:
		return strings.Compare(a.str(), y.ref.(*Cset).str())
	case *File:
		return strings.Compare(a.name, y.ref.(*File).name)
	case *Coexpr:
		return cmpInt(a.id, y.ref.(*Coexpr).id)
	case *Proc:
		return strings.Compare(a.name, y.ref.(*Proc).name)
	case *List:
		return cmpInt(a.id, y.ref.(*List).id)
	case *Set:
		return cmpInt(a.id, y.ref.(*Set).id)
	case *Table:
		return cmpInt(a.id, y.ref.(*Table).id)
	case *Record:
		b := y.ref.(*Record)
		if c := strings.Compare(a.con.name, b.con.name); c != 0 {
			return c
		}
		return cmpInt(a.id, b.id)
	}
	return 0
}
