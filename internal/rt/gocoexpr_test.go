package rt

import (
	"runtime"
	"testing"
)

// TestAbandoned checks that coroutines are stopped when nothing refers to their
// co-expressions.
func TestAbandoned(t *testing.T) {
	const n = 5 * minCoroutineLimit
	status, err := RunGo(&GoProgram{Main: NewGoProc("main", 0, func(in *Interp, _ []Value) (Value, bool) {
		in.Enter()
		defer in.Leave() // there is no error
		for range n {
			c := in.Create(func([]Value) Results {
				return in.Generator(func(suspend func(Value) bool) (Value, bool) {
					suspend(Int(1))
					return Int(2), true
				})
			})
			if v, ok := in.Activate(Null, c); !ok || v != Int(1) {
				t.Fatal(v, ok)
			}
		}
		if in.level != 1 {
			t.Errorf("&level is %d", in.level)
		}
		if g := runtime.NumGoroutine(); g > n*2/3 {
			t.Errorf("%d goroutines are left of %d", g, n)
		}
		return Null, false
	})}, Config{}, nil)
	if status != 0 || err != nil {
		t.Errorf("status %d, %v", status, err)
	}
}
