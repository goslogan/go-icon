package rt

import (
	"math/big"
	"math/bits"
	"unsafe"
)

// Sets and tables share one hashed structure. The order in which elements are
// generated is visible to programs, so the hash functions, the growth policy,
// and the chain order all follow the C implementation exactly.
const (
	logHSlots = 4
	hSlots    = 1 << logHSlots
	hSegs     = 20
	maxHLoad  = 5
	minHLoad  = 1
)

type hashElem struct {
	next *hashElem
	hash uint64
	key  Value
	val  Value
}

type hashTable struct {
	id   int64
	size int64
	mask uint64
	dir  [][]*hashElem // segments; segment 0 has hSlots chains
}

// Set is an Icon set.
type Set struct{ hashTable }

// Table is an Icon table.
type Table struct {
	hashTable
	def Value
}

func segSize(i int) int {
	if i == 0 {
		return hSlots
	}
	return hSlots << (i - 1)
}

func (h *hashTable) init(nslots, nelem int64) {
	if nslots == 0 {
		nslots = (nelem + maxHLoad - 1) / maxHLoad
	}
	seg := 0
	for t := int64(0); seg < hSegs-1; seg++ {
		if t += int64(segSize(seg)); t >= nslots {
			break
		}
	}
	for i := 0; i <= seg; i++ {
		h.dir = append(h.dir, make([]*hashElem, segSize(i)))
	}
	h.mask = uint64(hSlots)<<seg - 1
}

func (in *Interp) newSet(nelem int64) *Set {
	in.setSer++
	s := &Set{}
	s.id = in.setSer
	s.init(0, nelem)
	return s
}

func (in *Interp) newTable(def Value) *Table {
	in.tableSer++
	t := &Table{def: def}
	t.id = in.tableSer
	t.init(0, 0)
	return t
}

func (h *hashTable) chain(hn uint64) **hashElem {
	seg := bits.Len64((hn & h.mask) >> logHSlots)
	s := h.dir[seg]
	return &s[hn&uint64(len(s)-1)]
}

// find returns the element with the given key, or nil. It also returns the
// link that points to the element, or where a new one belongs.
func (h *hashTable) find(key Value, hn uint64) (*hashElem, **hashElem) {
	lp := h.chain(hn)
	for {
		e := *lp
		if e == nil || e.hash > hn {
			return nil, lp
		}
		if e.hash == hn && equiv(e.key, key) {
			return e, lp
		}
		lp = &e.next
	}
}

func (h *hashTable) add(lp **hashElem, e *hashElem) {
	e.next = *lp
	*lp = e
	h.size++
}

// insert adds key to a set if it is not already there.
func (s *Set) insert(key Value) {
	hn := hash(key)
	if e, lp := s.find(key, hn); e == nil {
		s.add(lp, &hashElem{hash: hn, key: key})
		if s.crowded() {
			s.grow()
		}
	}
}

func (t *Table) assign(key Value, hn uint64, val Value) {
	e, lp := t.find(key, hn)
	if e != nil {
		e.val = val
		return
	}
	t.add(lp, &hashElem{hash: hn, key: key, val: val})
	if t.crowded() {
		t.grow()
	}
}

func (h *hashTable) delete(key Value) {
	if e, lp := h.find(key, hash(key)); e != nil {
		*lp = e.next
		h.size--
	}
}

func (h *hashTable) crowded() bool {
	return h.size > maxHLoad*int64(h.mask+1) && len(h.dir) < hSegs
}

func (h *hashTable) sparse() bool {
	return len(h.dir) > 1 && h.size < minHLoad*int64(h.mask+1)
}

// grow doubles the number of chains by splitting each one.
func (h *hashTable) grow() {
	if len(h.dir) >= hSegs {
		return
	}
	newBit := h.mask + 1
	seg := make([]*hashElem, newBit)
	i := 0
	for _, old := range h.dir {
		for j := range old {
			t0, t1 := &old[j], &seg[i]
			i++
			for e := *t0; e != nil; e = e.next {
				if e.hash&newBit == 0 {
					*t0 = e
					t0 = &e.next
				} else {
					*t1 = e
					t1 = &e.next
				}
			}
			*t0, *t1 = nil, nil
		}
	}
	h.dir = append(h.dir, seg)
	h.mask = h.mask<<1 | 1
}

// shrink combines chains until the structure is no longer sparse. It must be
// used only on a new structure, as it would confuse an active generator.
func (h *hashTable) shrink() {
	for h.sparse() {
		top := len(h.dir) - 1
		upper := h.dir[top]
		h.dir = h.dir[:top]
		i := 0
		for _, seg := range h.dir {
			for j := range seg {
				tp := &seg[j]
				e0, e1 := seg[j], upper[i]
				i++
				for e0 != nil && e1 != nil {
					if e0.hash < e1.hash {
						*tp, tp, e0 = e0, &e0.next, e0.next
					} else {
						*tp, tp, e1 = e1, &e1.next, e1.next
					}
				}
				if e0 != nil {
					*tp = e0
				} else {
					*tp = e1
				}
			}
		}
		h.mask >>= 1
	}
}

// copyFrom makes h, which must be new, a copy of src.
func (h *hashTable) copyFrom(src *hashTable) {
	h.size, h.mask = src.size, src.mask
	h.dir = make([][]*hashElem, len(src.dir))
	for i, seg := range src.dir {
		h.dir[i] = make([]*hashElem, len(seg))
		for j, e := range seg {
			tp := &h.dir[i][j]
			for ; e != nil; e = e.next {
				c := *e
				*tp = &c
				tp = &c.next
			}
		}
	}
	if h.sparse() {
		h.shrink()
	}
}

// each visits the elements in the order used by the C code when it is not
// generating: segments ascending, slots descending.
func (h *hashTable) each(f func(e *hashElem) bool) {
	for _, seg := range h.dir {
		for j := len(seg) - 1; j >= 0; j-- {
			for e := seg[j]; e != nil; e = e.next {
				if !f(e) {
					return
				}
			}
		}
	}
}

// hashGen generates the elements of a hashed structure, each exactly once,
// even if the chains are split between calls. See hgnext in rstruct.r.
type hashGen struct {
	h      *hashTable
	e      *hashElem
	seg    int
	slot   int
	mask   uint64
	sgMask [hSegs]uint64
	sgHash [hSegs]uint64
}

func newHashGen(h *hashTable) *hashGen {
	return &hashGen{h: h, slot: -1, mask: h.mask}
}

func (g *hashGen) next() *hashElem {
	h, e := g.h, g.e
	if h.mask != g.mask && e != nil && (e.next == nil || e.next.hash != e.hash) {
		// The chains were split. Note the state for the new segments, and
		// find our place again, as e may have moved.
		hn := e.hash
		for i := 1; i < hSegs; i++ {
			if uint64(hSlots)<<(i-1) > g.mask {
				g.sgMask[i] = g.mask
				g.sgHash[i] = hn
			}
		}
		g.mask = h.mask
		e = h.dir[g.seg][g.slot]
		for e != nil && e.hash <= hn {
			e = e.next
		}
	} else if e != nil {
		e = e.next
	}

	for e == nil {
		g.slot++
		if g.slot >= segSize(g.seg) {
			g.slot = 0
			g.seg++
			if g.seg >= len(h.dir) {
				g.seg--
				g.slot = segSize(g.seg)
				g.e = nil
				return nil
			}
		}
		e = h.dir[g.seg][g.slot]
		// Skip whatever was generated before this chain was split off.
		for i := g.seg; g.sgMask[i] != 0; i-- {
			m := g.sgMask[i]
			d := int64(m&uint64(g.slot)) - int64(m&g.sgHash[i])
			if d < 0 {
				e = nil
			} else if d == 0 {
				for e != nil && e.hash <= g.sgHash[i] {
					e = e.next
				}
			}
		}
	}
	g.e = e
	return e
}

func hashInt(i int64) uint64 { return 13255 * uint64(i) >> 10 }

func hashStr(s string) uint64 {
	var h uint64
	for i := 0; i < len(s) && i < 10; i++ {
		h = (h + uint64(s[i])) * 37
	}
	return h + uint64(len(s))
}

func hash(v Value) uint64 {
	switch r := v.ref.(type) {
	case strPtr:
		return hashStr(unsafe.String((*byte)(r), int(v.n)))
	case intTag:
		return hashInt(v.n)
	case realTag:
		return floatToUint(v.real() * 1129.27586206896558)
	case *big.Int:
		d := digits32(r)
		return uint64(len(d)-1)<<16 ^ uint64(d[0]<<8) ^ uint64(d[len(d)-1])
	case *Cset:
		var h uint64
		for i := len(r.bits) - 1; i >= 0; i-- {
			h = (h + uint64(r.bits[i])) * 37
		}
		return h % 1048583
	case *List:
		return hashInt(r.id)
	case *Set:
		return hashInt(r.id)
	case *Table:
		return hashInt(r.id)
	case *Record:
		return hashInt(r.id)
	case *Proc:
		return hashStr(r.name)
	case *File:
		return 5 // the C type codes
	case *Coexpr:
		return 18
	}
	return 0
}

// floatToUint converts as C does on x86-64, where a negative value wraps.
func floatToUint(f float64) uint64 {
	const two63 = 1 << 63
	switch {
	case f >= -two63 && f < two63:
		return uint64(int64(f))
	case f >= two63 && f < 2*two63:
		return uint64(int64(f-two63)) ^ two63
	case f >= 2*two63:
		return 0
	}
	return two63
}

// digits32 returns the magnitude of b as base 2^32 digits, most significant
// first.
func digits32(b *big.Int) []uint32 {
	n := (b.BitLen() + 31) / 32
	buf := make([]byte, n*4)
	b.FillBytes(buf)
	d := make([]uint32, n)
	for i := range d {
		d[i] = uint32(buf[i*4])<<24 | uint32(buf[i*4+1])<<16 |
			uint32(buf[i*4+2])<<8 | uint32(buf[i*4+3])
	}
	return d
}
