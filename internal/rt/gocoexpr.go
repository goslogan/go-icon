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
	origin []uintptr               // the Go call stack when it was created
	proc   string                  // the procedure that created it, when tracing
	at     position                // that it ended at, when tracing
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
	c := goCoexpr{vars: vars, body: body, proc: in.at.proc}
	// This is enough to find out where the procedure was called from, unless there
	// are many generators in it.
	var pcs [24]uintptr
	c.origin = append(c.origin, pcs[:runtime.Callers(2, pcs[:])]...)
	return Value{&Coexpr{id: in.coexprSer, compiled: c}, 0}
}

// Refresh performs ^x.
func (in *Interp) Refresh(x Value) Value {
	return in.value(ucode.OpRefresh, x, Null)
}

// Activate performs v @ x.
func (in *Interp) Activate(v, x Value) (Value, bool) {
	c, ok := x.ref.(*Coexpr)
	if !ok {
		in.err(118, x)
		in.compiledError(ucode.OpCoact, []Value{Null, v, x}, -1)
		return Null, false
	}
	c.pushActivator(in.cur)
	in.traceTransfer(c, v, "@")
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
			self, at := in.cur, in.at
			in.cur, in.at = to, to.compiled.at
			in.traceTransfer(t.to, Null, "failed")
			in.cur, in.at = self, at
		case to.compiled.active || to == in.main:
			// It is waiting, directly or not, for this one.
			frame, at := in.frame, in.at
			in.cur.compiled.active = false
			if !in.cur.compiled.yield(t) {
				panic(abandoned{})
			}
			t = in.resumed
			in.frame, in.at = frame, at
		default:
			if to.compiled.next == nil {
				in.stopAbandoned()
				var stop func()
				to.compiled.next, stop = iter.Pull(in.coroutine(to.compiled.body, to.compiled.vars))
				runtime.AddCleanup(to, in.abandoned.add, stop) // a stop that isn't needed is harmless
			}
			self, frame, at := in.cur, in.frame, in.at
			in.frame, in.at.proc = nil, to.compiled.proc
			to.compiled.active = true
			in.cur, in.resumed = to, t
			var ok bool
			if t, ok = to.compiled.next(); !ok {
				to.compiled.active, to.compiled.done = false, true
				t = transfer{to: to.popActivator(), failed: true}
				to.compiled.at = in.at
				in.traceTransfer(t.to, Null, "failed")
			}
			in.cur, in.frame, in.at = self, frame, at
		}
	}
}

// coroutine runs a co-expression from the start. Tracebacks depend on its name.
//
//go:noinline
func (in *Interp) coroutine(body func([]Value) Results, vars []Value) iter.Seq[transfer] {
	return func(yield func(transfer) bool) {
		defer func() {
			in.abandoned.running--
			if in.unwind != nil {
				in.unwind.left()
				in.unwind.done = true // the traceback ends here
			}
		}()
		in.cur.compiled.yield = yield
		for v := range body(append([]Value(nil), vars...)) {
			in.cur.size++
			to := in.cur.popActivator()
			in.traceTransfer(to, v, "returned")
			in.transfer(transfer{to: to, v: v})
		}
	}
}

func (in *Interp) traceTransfer(to *Coexpr, v Value, how string) {
	if in.trace != 0 {
		in.trace--
		in.traceAt(in.at.file, in.at.line)
		in.showSwitch(in.at.proc, in.cur, to, v, how)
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
	level, at, frame := in.level, in.at, in.frame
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
	in.level, in.at, in.frame = level, at, frame
}
