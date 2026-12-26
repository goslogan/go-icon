package rt

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

func isSpace(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isAlpha(c byte) bool { c |= 0x20; return c >= 'a' && c <= 'z' }

// parseNumber converts a string to an integer or real, following ston() in
// cnv.r. Reals are assembled the same way as there, so that the low-order
// bits agree with the C implementation.
func parseNumber(s string) (Value, bool) {
	const bigLimit = 9007199254740992.0 // 2^53
	const logHuge = 309

	i := 0
	next := func() byte { // past the end reads as a space
		c := byte(' ')
		if i < len(s) {
			c = s[i]
		}
		i++
		return c
	}
	for i < len(s) && isSpace(s[i]) {
		i++
	}
	if i == len(s) {
		return Null, false
	}
	c := next()
	neg := false
	if c == '+' || c == '-' {
		neg = c == '-'
		c = next()
	}
	start := i - 1

	var mantissa float64
	var scale, ndigits, sdigits int
	digit := func(c byte) bool {
		ndigits++
		if mantissa < bigLimit {
			mantissa = mantissa*10 + float64(c-'0')
			if mantissa > 0 {
				sdigits++
			}
			return true
		}
		return false
	}
	for isDigit(c) {
		if !digit(c) {
			scale++
		}
		c = next()
	}
	if c == 'r' || c == 'R' {
		return parseRadix(s[min(i, len(s)):], mantissa, neg)
	}
	isReal := false
	intEnd := i - 1
	if c == '.' {
		isReal = true
		for c = next(); isDigit(c); c = next() {
			if digit(c) {
				scale--
			}
		}
	}
	if ndigits == 0 {
		return Null, false
	}
	if c == 'e' || c == 'E' {
		isReal = true
		c = next()
		eneg := c == '-'
		if c == '+' || c == '-' {
			c = next()
		}
		if !isDigit(c) {
			return Null, false
		}
		exp := 0
		for ; isDigit(c); c = next() {
			if exp < 1<<24 {
				exp = exp*10 + int(c-'0')
			}
		}
		if eneg {
			exp = -exp
		}
		scale += exp
	}
	for isSpace(c) && i < len(s) {
		c = next()
	}
	if !isSpace(c) {
		return Null, false
	}

	if !isReal {
		text := s[start:intEnd]
		n, err := strconv.ParseInt(text, 10, 64)
		if err == nil {
			if neg {
				n = -n
			}
			return Int(n), true
		}
		b, ok := new(big.Int).SetString(text, 10)
		if !ok {
			return Null, false
		}
		if neg {
			b.Neg(b)
		}
		return bigInt(b), true
	}

	if sdigits+scale > logHuge {
		return Null, false
	}
	if sdigits+scale < -logHuge {
		return Real(0), true
	}
	exp := max(scale, -scale)
	fiveTo, power := 1.0, 5.0
	for {
		if exp&1 != 0 {
			fiveTo *= power
		}
		if exp >>= 1; exp == 0 {
			break
		}
		power *= power
	}
	if scale > 0 {
		mantissa *= fiveTo
	} else {
		mantissa /= fiveTo
	}
	mantissa = math.Ldexp(mantissa, scale)
	if math.IsInf(mantissa, 1) {
		return Null, false
	}
	if neg {
		mantissa = -mantissa
	}
	return Real(mantissa), true
}

func parseRadix(s string, radix float64, neg bool) (Value, bool) {
	if radix < 2 || radix > 36 {
		return Null, false
	}
	n := 0
	for n < len(s) && (isDigit(s[n]) || isAlpha(s[n])) {
		n++
	}
	if strings.TrimLeft(s[n:], " \t\n\v\f\r") != "" {
		return Null, false
	}
	b := new(big.Int)
	if n > 0 {
		if _, ok := b.SetString(s[:n], int(radix)); !ok {
			return Null, false
		}
	}
	if neg {
		b.Neg(b)
	}
	return bigInt(b), true
}

func formatReal(f float64) string {
	if f == 0 {
		f = 0 // print negative zero as zero
	}
	s := strconv.FormatFloat(f, 'g', 10, 64)
	switch s {
	case "NaN":
		s = "nan"
		if math.Signbit(f) {
			s = "-nan"
		}
	case "+Inf":
		s = "inf"
	case "-Inf":
		s = "-inf"
	}
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return s
}

// toStr converts v to a string, if possible. v must be dereferenced.
func toStr(v Value) (string, bool) {
	switch r := v.ref.(type) {
	case strPtr:
		return v.str(), true
	case intTag:
		return strconv.FormatInt(v.n, 10), true
	case realTag:
		return formatReal(v.real()), true
	case *big.Int:
		return r.String(), true
	case *Cset:
		return r.str(), true
	}
	return "", false
}

// toCset converts v to a cset, if possible.
func toCset(v Value) (*Cset, bool) {
	if c, ok := v.ref.(*Cset); ok {
		return c, true
	}
	if s, ok := toStr(v); ok {
		return newCset(s), true
	}
	return nil, false
}

// toNumeric converts v to an integer or a real, if possible.
func toNumeric(v Value) (Value, bool) {
	switch r := v.ref.(type) {
	case intTag, realTag, *big.Int:
		return v, true
	case strPtr:
		return parseNumber(v.str())
	case *Cset:
		return parseNumber(r.str())
	}
	return Null, false
}

// realToInteger truncates f. It fails for infinities and NaN.
func realToInteger(f float64) (Value, bool) {
	if f >= -(1<<63) && f < 1<<63 {
		return Int(int64(f)), true
	}
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return Null, false
	}
	b, _ := big.NewFloat(f).Int(nil)
	return bigInt(b), true
}

// toInteger converts v to an integer of any size, truncating a real.
func toInteger(v Value) (Value, bool) {
	n, ok := toNumeric(v)
	if !ok {
		return Null, false
	}
	if _, isReal := n.ref.(realTag); isReal {
		return realToInteger(n.real())
	}
	return n, true
}

// toExact converts v to an integer of any size, but rejects reals.
func toExact(v Value) (Value, bool) {
	n, ok := toNumeric(v)
	if _, isReal := n.ref.(realTag); isReal {
		return Null, false
	}
	return n, ok
}

// toInt converts v to a 64-bit integer.
func toInt(v Value) (int64, bool) {
	if v.isInt() {
		return v.n, true
	}
	n, ok := toInteger(v)
	return n.n, ok && n.isInt()
}

func toReal(v Value) (float64, bool) {
	n, ok := toNumeric(v)
	if !ok {
		return 0, false
	}
	switch r := n.ref.(type) {
	case intTag:
		return float64(n.n), true
	case *big.Int:
		// Accumulate digit by digit, rounding each time as the C code does.
		f := 0.0
		for _, d := range digits32(r) {
			f = f*(1<<32) + float64(d)
		}
		if r.Sign() < 0 {
			f = -f
		}
		return f, !math.IsInf(f, 0)
	}
	return n.real(), true
}

func toBig(v Value) *big.Int {
	if b, ok := v.ref.(*big.Int); ok {
		return b
	}
	return big.NewInt(v.n)
}

// cvPos converts a position to its positive form. ok is false if the position
// is out of range.
func cvPos(pos, length int64) (p int64, ok bool) {
	if pos < -length || pos > length+1 {
		return 0, false
	}
	if pos > 0 {
		return pos, true
	}
	return length + pos + 1, true
}
