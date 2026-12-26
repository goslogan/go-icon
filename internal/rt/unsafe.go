package rt

import "unsafe"

// The helpers in this file are the package's only uses of unsafe apart from
// the string representation in value.go.

func addr(b []byte) *byte { return unsafe.SliceData(b) }

func strAddr(s string) *byte { return unsafe.StringData(s) }

// unsafeStr views b as a string. The bytes must never change afterwards.
func unsafeStr(b []byte) string { return unsafe.String(unsafe.SliceData(b), len(b)) }

// within reports whether p points into s.
func within(p *Value, s []Value) bool {
	if len(s) == 0 {
		return false
	}
	off := uintptr(unsafe.Pointer(p)) - uintptr(unsafe.Pointer(&s[0]))
	return off < uintptr(len(s))*unsafe.Sizeof(s[0])
}

// indexOf returns the position of p in s, or -1.
func indexOf(p *Value, s []Value) int {
	if !within(p, s) {
		return -1
	}
	off := uintptr(unsafe.Pointer(p)) - uintptr(unsafe.Pointer(&s[0]))
	return int(off / unsafe.Sizeof(s[0]))
}
