package icon

import (
	"errors"
	"fmt"
	"iter"
	"math"
	"math/big"
	"reflect"

	"github.com/goslogan/go-icon/internal/rt"
)

// Value is an Icon value. The zero Value is &null.
//
// Lists, sets, tables, and records are references, as they are in Icon: a change
// made through one Value, or by the program, is seen through all others. They
// belong to the Interp that they came from.
type Value struct{ v rt.Value }

// Int returns an Icon integer.
func Int(i int64) Value { return Value{rt.Int(i)} }

// BigInt returns an Icon integer of any size.
func BigInt(i *big.Int) Value { return Value{rt.BigInt(i)} }

// Real returns an Icon real.
func Real(f float64) Value { return Value{rt.Real(f)} }

// Text returns an Icon string. Strings in Icon are sequences of bytes, so a
// character that isn't ASCII counts as several.
func Text(s string) Value { return Value{rt.Str(s)} }

// Type returns the name of the value's type, as Icon's type function does. For a
// record, that is the name in its declaration.
func (v Value) Type() string { return v.v.TypeName() }

// IsNull reports whether v is &null.
func (v Value) IsNull() bool { return v.v.IsNull() }

// String returns a description of v, as Icon's image function does. It puts
// quotes around strings; to get what is in one, use Text.
func (v Value) String() string { return v.v.Image() }

// Int converts v to an integer in the way that Icon does, so the string "12"
// gives 12, and the real 2.7 gives 2. ok is false if it can't be converted, or
// doesn't fit.
func (v Value) Int() (i int64, ok bool) { return v.v.ToInt() }

// BigInt is like Int for integers of any size.
func (v Value) BigInt() (i *big.Int, ok bool) { return v.v.ToBig() }

// Real converts v to a real in the way that Icon does.
func (v Value) Real() (f float64, ok bool) { return v.v.ToReal() }

// Text converts v to a string in the way that Icon does. That is possible for
// strings, csets, and numbers.
func (v Value) Text() (s string, ok bool) { return v.v.ToStr() }

// Len returns the size of v, as Icon's * operator does, or 0 if it has none.
func (v Value) Len() int { return v.v.Size() }

// Index returns an element of a structure, or a character of a string. The first
// has index 1, and the last has index -1. The key can also be the name of a
// record's field, or anything at all for a table.
//
// ok is false if there is no such element. In that case the result for a table
// is its default value. For a set, ok says whether key is a member.
func (v Value) Index(key any) (x Value, ok bool) {
	k, err := simpleValue(key)
	if err != nil {
		return Value{}, false
	}
	e, ok := v.v.At(k.v)
	return Value{e}, ok
}

// SetIndex assigns to an element of a list, record, or table. Both key and x can
// be a Value, or a Go number or string; to use other Go values, convert them with
// [Interp.Value].
func (v Value) SetIndex(key, x any) error {
	k, err := simpleValue(key)
	if err != nil {
		return err
	}
	e, err := simpleValue(x)
	if err != nil {
		return err
	}
	if !v.v.SetAt(k.v, e.v) {
		return fmt.Errorf("icon: can't assign to element %v of %v", k, v)
	}
	return nil
}

// All iterates over the elements of a structure as they are when it starts. The
// first value is the index in a list, the name of the field in a record, or the
// key in a table. For a set, both are the member.
func (v Value) All() iter.Seq2[Value, Value] {
	return func(yield func(Value, Value) bool) {
		keys, vals := v.v.Pairs()
		for i := range keys {
			if !yield(Value{keys[i]}, Value{vals[i]}) {
				return
			}
		}
	}
}

var errNested = errors.New("icon: Go value is nested too deeply")

// simpleValue converts Go values that don't become structures.
func simpleValue(x any) (Value, error) { return convert(nil, reflect.ValueOf(x), 0) }

// Value converts a Go value to an Icon one:
//
//   - nil, and nil pointers, slices, and maps, to &null
//   - integers, including *big.Int, to integers
//   - floating-point numbers to reals
//   - strings and byte slices to strings
//   - other slices, and arrays, to new lists
//   - maps to new sets if the elements are of type struct{}, or else to new
//     tables whose default value is &null
//
// A Value is returned as it is. Other types are errors. These include bool, for
// which Icon has no equivalent.
func (in *Interp) Value(x any) (Value, error) { return convert(in.in, reflect.ValueOf(x), 0) }

// NewRecord makes a record of a type that the program declares. Any fields that
// aren't given are null.
func (in *Interp) NewRecord(name string, fields ...any) (Value, error) {
	vals := make([]rt.Value, len(fields))
	for i, f := range fields {
		v, err := in.Value(f)
		if err != nil {
			return Value{}, err
		}
		vals[i] = v.v
	}
	r, err := in.in.NewRecord(name, vals)
	if err != nil {
		return Value{}, fmt.Errorf("icon: %w", err)
	}
	return Value{r}, nil
}

var (
	valueType  = reflect.TypeFor[Value]()
	bigIntType = reflect.TypeFor[*big.Int]()
	emptyType  = reflect.TypeFor[struct{}]()
)

func convert(in *rt.Interp, x reflect.Value, depth int) (Value, error) {
	if !x.IsValid() {
		return Value{}, nil
	}
	if depth > 1000 {
		return Value{}, errNested
	}
	switch x.Type() {
	case valueType:
		return x.Interface().(Value), nil
	case bigIntType:
		if x.IsNil() {
			return Value{}, nil
		}
		return BigInt(x.Interface().(*big.Int)), nil
	}
	switch x.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return Int(x.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if u := x.Uint(); u > math.MaxInt64 {
			return BigInt(new(big.Int).SetUint64(u)), nil
		}
		return Int(int64(x.Uint())), nil
	case reflect.Float32, reflect.Float64:
		return Real(x.Float()), nil
	case reflect.String:
		return Text(x.String()), nil
	case reflect.Interface:
		return convert(in, x.Elem(), depth+1)
	case reflect.Pointer:
		if x.IsNil() {
			return Value{}, nil
		}
	case reflect.Slice, reflect.Array:
		if x.Kind() == reflect.Slice {
			if x.IsNil() {
				return Value{}, nil
			}
			if x.Type().Elem().Kind() == reflect.Uint8 {
				return Text(string(x.Bytes())), nil
			}
		}
		if in == nil {
			break
		}
		vals := make([]rt.Value, x.Len())
		for i := range vals {
			v, err := convert(in, x.Index(i), depth+1)
			if err != nil {
				return Value{}, err
			}
			vals[i] = v.v
		}
		return Value{in.NewList(vals)}, nil
	case reflect.Map:
		if x.IsNil() {
			return Value{}, nil
		}
		if in == nil {
			break
		}
		isSet := x.Type().Elem() == emptyType
		var members []rt.Value
		t := rt.Null
		if !isSet {
			t = in.NewTable(rt.Null)
		}
		for it := x.MapRange(); it.Next(); {
			k, err := convert(in, it.Key(), depth+1)
			if err != nil {
				return Value{}, err
			}
			if isSet {
				members = append(members, k.v)
				continue
			}
			v, err := convert(in, it.Value(), depth+1)
			if err != nil {
				return Value{}, err
			}
			t.SetAt(k.v, v.v)
		}
		if isSet {
			t = in.NewSet(members)
		}
		return Value{t}, nil
	}
	return Value{}, fmt.Errorf("icon: can't convert Go type %v to an Icon value", x.Type())
}
