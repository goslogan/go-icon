package rt

import (
	"iter"
	"runtime"
	"sync"

	"github.com/goslogan/go-icon/internal/ucode"
)

// Co-expressions in compiled programs are coroutines, which is what iter.Pull
// makes. But a coroutine can only go back to whatever resumed it, and a
// co-expression can activate any other, including those that are waiting for it.
// So coroutines pass transfers to each other: one that receives a transfer meant
// for a co-expression further down passes it on, and one that isn't running at
// all is resumed by whichever is current.
//
// Go never frees a coroutine that is waiting, so one is stopped once the garbage
// collector finds that the program can't reach its co-expression. For that, a
// coroutine that is waiting must not refer to its own co-expression.

// goCoexpr is what a Coexpr has in a compiled program.
type goCoexpr struct {
	vars   []Value // the local variables, when it was created
	body   func(vars []Value) Results
	next   func() (transfer, bool) // resumes it, once it has started
	yield  func(transfer) bool     // leaves it
	active bool                    // it is current, or waiting for one that it resumed
	done   bool
}

// transfer makes a co-expression current, with the outcome of the activation
// that it is waiting for.
type transfer struct {
	to     *Coexpr
	v      Value
	failed bool
}

// Create returns a co-expression. body makes its results, and is given a copy of
// the local variables.
func (in *Interp) Create(body func(vars []Value) Results, vars ...Value) Value {
	in.coexprSer++
	return Value{&Coexpr{id: in.coexprSer, compiled: goCoexpr{vars: vars, body: body}}, 0}
}

// Refresh performs ^x.
func (in *Interp) Refresh(x Value) Value {
	return in.value(ucode.OpRefresh, x, Null)
}

// Activate performs v @ x.
func (in *Interp) Activate(v, x Value) (Value, bool) {
	c, ok := x.ref.(*Coexpr)
	if !ok {
		return in.outcome(in.err(118, x))
	}
	c.pushActivator(in.cur)
	return in.transfer(transfer{to: c, v: v})
}

// transfer carries out t, and returns the outcome of the next transfer to the
// current co-expression.
func (in *Interp) transfer(t transfer) (Value, bool) {
	for {
		to := t.to
		switch {
		case to == in.cur:
			return t.v, !t.failed
		case to.compiled.done:
			t = transfer{to: to.popActivator(), failed: true}
		case to.compiled.active || to == in.main:
			// It is waiting, directly or not, for this one.
			in.cur.compiled.active = false
			if !in.cur.compiled.yield(t) {
				panic(abandoned{})
			}
			t = in.resumed
		default:
			if to.compiled.next == nil {
				in.stopAbandoned()
				var stop func()
				to.compiled.next, stop = iter.Pull(in.coroutine(to.compiled.body, to.compiled.vars))
				runtime.AddCleanup(to, in.abandoned.add, stop) // a stop that isn't needed is harmless
			}
			self := in.cur
			to.compiled.active = true
			in.cur, in.resumed = to, t
			var ok bool
			if t, ok = to.compiled.next(); !ok {
				to.compiled.active, to.compiled.done = false, true
				t = transfer{to: to.popActivator(), failed: true}
			}
			in.cur = self
		}
	}
}

// coroutine runs a co-expression from the start.
func (in *Interp) coroutine(body func([]Value) Results, vars []Value) iter.Seq[transfer] {
	return func(yield func(transfer) bool) {
		defer func() { in.abandoned.running-- }()
		in.cur.compiled.yield = yield
		for v := range body(append([]Value(nil), vars...)) {
			in.cur.size++
			in.transfer(transfer{to: in.cur.popActivator(), v: v})
		}
	}
}

// abandoned is the panic that ends an abandoned coroutine.
type abandoned struct{}

// abandonedList has the functions that stop abandoned coroutines. The garbage
// collector adds them at any time, but they must run between operations of the
// program, since ending a coroutine runs its deferred functions.
type abandonedList struct {
	sync.Mutex
	stop []func()

	// The garbage collector is run when there are limit coroutines. Left to
	// itself it runs less and less often, because it takes a coroutine for
	// memory in use until it has been stopped.
	running, limit int
}

const minCoroutineLimit = 10000

func (l *abandonedList) add(stop func()) {
	l.Lock()
	l.stop = append(l.stop, stop)
	l.Unlock()
}

// stopAbandoned stops the coroutines in the list. A new one is about to start.
func (in *Interp) stopAbandoned() {
	in.abandoned.Lock()
	list := in.abandoned.stop
	in.abandoned.stop = nil
	in.abandoned.Unlock()
	if a := &in.abandoned; list != nil {
		a.limit = max(minCoroutineLimit, 2*(a.running-len(list)))
	} else if a.running >= max(minCoroutineLimit, a.limit) {
		runtime.GC()
		a.limit = 2 * a.running // until the list has been filled
	}
	in.abandoned.running++
	level := in.level
	for _, stop := range list {
		func() {
			defer func() {
				if r := recover(); r != nil && r != (abandoned{}) {
					panic(r)
				}
			}()
			stop()
		}()
	}
	in.level = level
}
