package rt

import (
	"fmt"
	"os"
	"time"
)

var (
	csAll     = &Cset{bits: [8]uint32{0: ^uint32(0), 1: ^uint32(0), 2: ^uint32(0), 3: ^uint32(0), 4: ^uint32(0), 5: ^uint32(0), 6: ^uint32(0), 7: ^uint32(0)}}
	csASCII   = &Cset{bits: [8]uint32{0: ^uint32(0), 1: ^uint32(0), 2: ^uint32(0), 3: ^uint32(0)}}
	csDigits  = newCset("0123456789")
	csLcase   = newCset("abcdefghijklmnopqrstuvwxyz")
	csUcase   = newCset("ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	csLetters = newCset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
)

// Version is the value of &version.
const Version = "Icon Version 9.5.25a, September 7, 2025"

// features lists what &features generates.
var features = []string{
	"UNIX", "ASCII", "co-expressions", "environment variables",
	"large integers", "pipes", "system function",
}

var keywords = map[string]*Proc{}

func init() {
	for _, c := range []*Cset{csAll, csASCII, csDigits, csLcase, csUcase, csLetters} {
		c.count() // so that they don't change once programs share them
	}
	def := func(name string, fn func(in *Interp) (Value, signal)) {
		keywords[name] = &Proc{name: name, fn: func(in *Interp, _ []Value) (Value, signal) { return fn(in) }}
	}
	constant := func(name string, v Value) {
		def(name, func(*Interp) (Value, signal) { return ret(v) })
	}
	variable := func(name string, k int64) {
		def(name, func(*Interp) (Value, signal) { return ret(kwVar(k)) })
	}
	value := func(name string, f func(in *Interp) Value) {
		def(name, func(in *Interp) (Value, signal) { return ret(f(in)) })
	}
	now := func(name string, f func(t time.Time) string) {
		value(name, func(*Interp) Value { return Str(f(time.Now())) })
	}

	constant("ascii", Value{csASCII, 0})
	constant("cset", Value{csAll, 0})
	constant("digits", Value{csDigits, 0})
	constant("lcase", Value{csLcase, 0})
	constant("ucase", Value{csUcase, 0})
	constant("letters", Value{csLetters, 0})
	constant("e", Real(2.71828182845904523536028747135266249775724709369996))
	constant("phi", Real(1.61803398874989484820458683436563811772030917980576))
	constant("pi", Real(3.14159265358979323846264338327950288419716939937511))
	constant("version", Str(Version))

	variable("subject", kwSubject)
	variable("pos", kwPos)
	variable("random", kwRandom)
	variable("trace", kwTrace)
	variable("dump", kwDump)
	variable("error", kwError)
	variable("progname", kwProgname)
	variable("eventcode", kwEventCode)
	variable("eventsource", kwEventSource)
	variable("eventvalue", kwEventValue)

	value("input", func(in *Interp) Value { return Value{in.input, 0} })
	value("output", func(in *Interp) Value { return Value{in.output, 0} })
	value("errout", func(in *Interp) Value { return Value{in.errout, 0} })
	value("current", func(in *Interp) Value { return Value{in.cur, 0} })
	value("main", func(in *Interp) Value { return Value{in.main, 0} })
	value("source", func(in *Interp) Value {
		a := in.cur.activators
		if len(a) == 0 {
			return Null
		}
		return Value{a[len(a)-1].c, 0}
	})
	value("level", func(in *Interp) Value { return Int(in.level) })
	value("time", func(in *Interp) Value { return Int(time.Since(in.start).Milliseconds()) })
	value("line", func(in *Interp) Value {
		_, line := in.cur.fr.proc.src.find(in.cur.pc)
		return Int(int64(line))
	})
	def("file", func(in *Interp) (Value, signal) {
		file, _ := in.cur.fr.proc.src.find(in.cur.pc)
		return holds(file != "?", Str(file))
	})
	def("column", func(*Interp) (Value, signal) { return fail() })
	value("host", func(*Interp) Value {
		h, _ := os.Hostname()
		return Str(h)
	})

	now("clock", func(t time.Time) string { return t.Format("15:04:05") })
	now("date", func(t time.Time) string { return t.Format("2006/01/02") })
	now("dateline", func(t time.Time) string { return t.Format("Monday, January 2, 2006  3:04 pm") })

	def("errornumber", func(in *Interp) (Value, signal) { return holds(in.errNum != 0, Int(int64(in.errNum))) })
	def("errortext", func(in *Interp) (Value, signal) { return holds(in.errNum != 0, Str(in.errText)) })
	def("errorvalue", func(in *Interp) (Value, signal) { return holds(in.haveErrVal, in.errValue) })

	def("features", func(in *Interp) (Value, signal) {
		i := 0
		return in.generate(genFunc(func(*Interp) (Value, signal) {
			if i++; i > len(features) {
				return fail()
			}
			return ret(Str(features[i-1]))
		}))
	})

	// Without graphics, the event codes exist but there is never an event.
	for i, name := range []string{"lpress", "mpress", "rpress", "lrelease",
		"mrelease", "rrelease", "ldrag", "mdrag", "rdrag", "resize"} {
		constant(name, Int(int64(-1-i)))
	}
	for _, name := range []string{"window", "col", "row", "x", "y", "interval",
		"control", "shift", "meta"} {
		def(name, func(*Interp) (Value, signal) { return fail() })
	}

	// Go manages memory, so there is little to report here. These produce
	// zeros so that programs that display them still work, except that
	// &collections counts calls of collect, and &allocated counts the
	// storage used by big integers.
	storage := func(name string, n int, f func(in *Interp, i int) int64) {
		def(name, func(in *Interp) (Value, signal) {
			i := 0
			return in.generate(genFunc(func(in *Interp) (Value, signal) {
				if i++; i > n {
					return fail()
				}
				return ret(Int(f(in, i)))
			}))
		})
	}
	none := func(*Interp, int) int64 { return 0 }
	storage("collections", 4, func(in *Interp, i int) int64 { return in.collections[i-1] })
	storage("regions", 3, none)
	storage("storage", 3, none)
	storage("allocated", 4, func(in *Interp, i int) int64 {
		if i == 1 || i == 4 { // the total, and the block region
			return in.allocated
		}
		return 0
	})
}

// display lists the variables of the n innermost procedures, then the globals.
func (in *Interp) display(f *File, n int64) {
	w := f.w
	c := in.cur
	fmt.Fprintf(w, "co-expression_%d(%d)\n\n", c.id, c.size)
	for fr := in.frame; fr != nil && n > 0; fr, n = fr.caller, n-1 {
		fmt.Fprintf(w, "%s local identifiers:\n", fr.proc)
		for i, name := range fr.names {
			fmt.Fprintf(w, "   %s = %s\n", name, in.show(*fr.vars[i], 0))
		}
	}
	for fr := c.fr; fr != nil && n > 0; fr, n = fr.caller, n-1 {
		p := fr.proc
		if p.stub {
			continue
		}
		fmt.Fprintf(w, "%s local identifiers:\n", p.name)
		for i, name := range p.src.names {
			var v Value
			if i < p.nlocals {
				v = fr.vars[i]
			} else {
				v = in.statics[p.fstatic+i-p.nlocals]
			}
			fmt.Fprintf(w, "   %s = %s\n", name, in.show(v, 0))
		}
	}
	fmt.Fprintf(w, "\nglobal identifiers:\n")
	for _, i := range sortedIndexes(in.globalNames) {
		fmt.Fprintf(w, "   %s = %s\n", in.globalNames[i], in.show(*in.global(i), 0))
	}
	w.Flush()
}
