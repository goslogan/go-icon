package rt

const minListSlots = 8

// List is a chain of circular blocks, as in the C implementation. That keeps
// both ends cheap, and gives element generation the same behaviour when a
// list changes while it is being generated.
type List struct {
	id         int64
	size       int64
	head, tail *listBlock
}

type listBlock struct {
	prev, next  *listBlock
	slots       []Value
	first, used int
}

func (b *listBlock) slot(i int) int {
	i += b.first
	if i >= len(b.slots) {
		i -= len(b.slots)
	}
	return i
}

// newList returns a list that takes ownership of vals.
func (in *Interp) newList(vals []Value) *List {
	in.listSer++
	b := &listBlock{slots: vals, used: len(vals)}
	if len(vals) == 0 {
		b.slots = make([]Value, minListSlots)
	}
	return &List{id: in.listSer, size: int64(len(vals)), head: b, tail: b}
}

func (l *List) newBlock() *listBlock {
	return &listBlock{slots: make([]Value, max(l.size/2, minListSlots))}
}

func (l *List) put(v Value) {
	b := l.tail
	if b.used >= len(b.slots) {
		b = l.newBlock()
		b.prev = l.tail
		l.tail.next = b
		l.tail = b
	}
	b.slots[b.slot(b.used)] = v
	b.used++
	l.size++
}

func (l *List) push(v Value) {
	b := l.head
	if b.used >= len(b.slots) {
		b = l.newBlock()
		b.next = l.head
		l.head.prev = b
		l.head = b
	}
	b.first--
	if b.first < 0 {
		b.first = len(b.slots) - 1
	}
	b.slots[b.first] = v
	b.used++
	l.size++
}

func (l *List) get() (Value, bool) {
	if l.size <= 0 {
		return Null, false
	}
	b := l.head
	for b.used <= 0 {
		b = b.next
		l.head = b
		b.prev = nil
	}
	v := b.slots[b.first]
	b.first = b.slot(1)
	b.used--
	l.size--
	return v, true
}

func (l *List) pull() (Value, bool) {
	if l.size <= 0 {
		return Null, false
	}
	b := l.tail
	for b.used <= 0 {
		b = b.prev
		l.tail = b
		b.next = nil
	}
	v := b.slots[b.slot(b.used-1)]
	b.used--
	l.size--
	return v, true
}

// at returns a reference to element i, which must be in the range 1 to size.
func (l *List) at(i int64) Value {
	b := l.head
	i--
	for i >= int64(b.used) {
		i -= int64(b.used)
		b = b.next
	}
	return Value{elemRef{b}, int64(b.slot(int(i)))}
}

// section returns a copy of elements i up to but not including j.
func (l *List) section(i, j int64) []Value {
	out := make([]Value, 0, j-i)
	pos := int64(1)
	for b := l.head; b != nil && pos < j; b = b.next {
		for k := 0; k < b.used && pos < j; k++ {
			if pos >= i {
				out = append(out, b.slots[b.slot(k)])
			}
			pos++
		}
	}
	return out
}

func (l *List) values() []Value { return l.section(1, l.size+1) }
