package rt

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"sync"
)

const (
	modeRead = 1 << iota
	modeWrite
	modeAppend
	modeCreate
	modePipe
	modeUntrans
	modeDir
)

// File is an open or closed file.
type File struct {
	name string
	mode int // zero once closed
	r    *bufio.Reader
	w    *bufio.Writer
	f    *os.File // nil for a stream supplied by the host program
	std  bool
	host io.Writer // where a standard output file writes
	cmd  *exec.Cmd
	dir  []string // names still to be read from a directory
}

func newInput(name string, r io.Reader) *File {
	if r == nil {
		r = bytes.NewReader(nil)
	}
	f, _ := r.(*os.File)
	return &File{name: name, mode: modeRead, r: bufio.NewReader(r), f: f, std: true}
}

func newOutput(name string, w io.Writer, mu *sync.Mutex) *File {
	if w == nil {
		w = io.Discard
	}
	f, _ := w.(*os.File)
	if f == nil {
		w = &lockedWriter{mu, w}
	}
	return &File{name: name, mode: modeWrite, w: bufio.NewWriter(w), f: f, std: true, host: w}
}

// lockedWriter lets a subprocess write to the same place as the interpreter.
// If that is not a file, os/exec copies the output using another goroutine.
type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

func (f *File) image() string {
	if f.std {
		return f.name
	}
	return "file(" + quoted(f.name, 0, -1) + ")"
}

// startReading makes the file ready to read after writing.
func (f *File) startReading(in *Interp) {
	if f.w != nil {
		f.w.Flush()
	}
	if f == in.input {
		in.output.w.Flush()
	}
}

// readLine reads a line without its terminator. Unless the file is open in
// untranslated mode, \r and \r\n end a line as well as \n does.
func (f *File) readLine(in *Interp) (string, bool) {
	if f.mode&modeDir != 0 {
		return f.nextName()
	}
	f.startReading(in)
	ends := "\r\n"
	if f.mode&modeUntrans != 0 {
		ends = "\n"
	}
	var line []byte
	for {
		if _, err := f.r.Peek(1); err != nil {
			return string(line), len(line) > 0
		}
		b, _ := f.r.Peek(f.r.Buffered())
		n := bytes.IndexAny(b, ends)
		if n < 0 {
			line = append(line, b...)
			f.r.Discard(len(b))
			continue
		}
		s, end := string(b[:n]), b[n]
		f.r.Discard(n + 1)
		if end == '\r' {
			if c, err := f.r.Peek(1); err == nil && c[0] == '\n' {
				f.r.Discard(1)
			}
		}
		if line != nil {
			s = string(line) + s
		}
		return s, true
	}
}

func (f *File) nextName() (string, bool) {
	if len(f.dir) == 0 {
		return "", false
	}
	n := f.dir[0]
	f.dir = f.dir[1:]
	return n, true
}

// close closes the file, returning the exit status if it is a pipe.
func (f *File) close() int {
	status := 0
	if f.w != nil {
		f.w.Flush()
	}
	if f.f != nil {
		f.f.Close()
	}
	if f.cmd != nil {
		f.cmd.Wait()
		status = f.cmd.ProcessState.ExitCode()
		if status < 0 {
			status = 0 // killed by a signal
		}
	}
	f.mode = 0
	return status
}

func fnOpen(in *Interp, a []Value) (Value, signal) {
	name, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	spec := "rt"
	if !a[1].isNull() {
		if spec, ok = toStr(a[1]); !ok {
			return in.err(103, a[1])
		}
	}
	mode := 0
	for i := 0; i < len(spec); i++ {
		switch spec[i] {
		case 'a', 'A':
			mode |= modeWrite | modeAppend
		case 'b', 'B':
			mode |= modeRead | modeWrite
		case 'c', 'C':
			mode |= modeCreate | modeWrite
		case 'r', 'R':
			mode |= modeRead
		case 'w', 'W':
			mode |= modeWrite
		case 't', 'T':
			mode &^= modeUntrans
		case 'u', 'U':
			mode |= modeUntrans
		case 'p', 'P':
			mode |= modePipe
		default:
			return in.err(209, Str(spec))
		}
	}
	if mode&(modeRead|modeWrite) == 0 {
		mode |= modeRead
	}
	f := &File{name: name, mode: mode}
	if mode&modePipe != 0 {
		m := mode &^ (modePipe | modeUntrans)
		if m != modeRead && m != modeWrite {
			return in.err(209, Str(spec))
		}
		if !in.openPipe(f) {
			return fail()
		}
	} else if !f.open(in.sys) {
		return fail()
	}
	in.files[f] = true
	return ret(Value{f, 0})
}

func (f *File) open(sys System) bool {
	if f.mode&modeWrite == 0 && sys.IsDir(f.name) {
		names, err := sys.ReadDir(f.name)
		if err != nil {
			return false
		}
		f.mode |= modeDir
		f.dir = append([]string{".", ".."}, names...)
		return true
	}
	flags := os.O_RDONLY
	both := f.mode&modeRead != 0
	switch {
	case f.mode&modeCreate != 0:
		flags = os.O_CREATE | os.O_TRUNC
	case f.mode&modeAppend != 0:
		flags = os.O_CREATE | os.O_APPEND
	case both:
		flags = 0 // an existing file, left as it is
	default:
		flags = os.O_CREATE | os.O_TRUNC
	}
	switch {
	case both && f.mode&modeWrite != 0:
		flags |= os.O_RDWR
	case f.mode&modeWrite != 0:
		flags |= os.O_WRONLY
	}
	file, err := sys.OpenFile(f.name, flags)
	if err != nil {
		return false
	}
	f.f = file
	if f.mode&modeRead != 0 {
		f.r = bufio.NewReader(file)
	}
	if f.mode&modeWrite != 0 {
		f.w = bufio.NewWriter(file)
	}
	return true
}

// command prepares a command that shares the program's standard files. It
// returns nil if that isn't allowed.
func (in *Interp) command(s string) *exec.Cmd {
	in.output.w.Flush()
	in.errout.w.Flush()
	c, err := in.sys.Command(s)
	if err != nil || c == nil {
		return nil
	}
	if c.Stdin == nil && in.input.f != nil {
		c.Stdin = in.input.f
	}
	if c.Stdout == nil {
		c.Stdout = in.output.host
	}
	if c.Stderr == nil {
		c.Stderr = in.errout.host
	}
	return c
}

func (in *Interp) openPipe(f *File) bool {
	c := in.command(f.name)
	if c == nil {
		return false
	}
	f.cmd = c
	r, w, err := os.Pipe()
	if err != nil {
		return false
	}
	ours, theirs := r, w
	if f.mode&modeRead != 0 {
		c.Stdout = w
		f.r = bufio.NewReader(r)
	} else {
		c.Stdin = r
		f.w = bufio.NewWriter(w)
		ours, theirs = w, r
	}
	f.f = ours
	err = c.Start()
	theirs.Close()
	if err != nil {
		ours.Close()
		return false
	}
	return true
}

func fnClose(in *Interp, a []Value) (Value, signal) {
	f, ok := a[0].ref.(*File)
	if !ok {
		return in.err(105, a[0])
	}
	if f.mode == 0 {
		return ret(a[0])
	}
	delete(in.files, f)
	status := f.close()
	if f.cmd != nil {
		return ret(Int(int64(status)))
	}
	return ret(a[0])
}

// readable returns the file to read, defaulting to &input.
func (in *Interp) readable(v Value) (*File, signal) {
	f := in.input
	if !v.isNull() {
		var ok bool
		if f, ok = v.ref.(*File); !ok {
			_, sig := in.err(105, v)
			return nil, sig
		}
	}
	return f, sigReturn
}

func fnRead(in *Interp, a []Value) (Value, signal) {
	f, sig := in.readable(a[0])
	if sig != sigReturn {
		return Null, sig
	}
	if f.mode&modeRead == 0 {
		return in.err(212, Value{f, 0})
	}
	s, ok := f.readLine(in)
	return holds(ok, Str(s))
}

func fnReads(in *Interp, a []Value) (Value, signal) {
	f, sig := in.readable(a[0])
	if sig != sigReturn {
		return Null, sig
	}
	n := int64(1)
	if !a[1].isNull() {
		var ok bool
		if n, ok = toInt(a[1]); !ok {
			return in.err(101, a[1])
		}
	}
	if f.mode&modeRead == 0 {
		return in.err(212, Value{f, 0})
	}
	if n <= 0 {
		return in.err(205, Int(n))
	}
	if f.mode&modeDir != 0 {
		s, ok := f.nextName()
		return holds(ok, Str(s[:min(int64(len(s)), n)]))
	}
	f.startReading(in)
	// The count may be far more than the file holds, so don't trust it when
	// allocating.
	var b bytes.Buffer
	io.CopyN(&b, f.r, n)
	return holds(b.Len() > 0, Str(b.String()))
}

// tell returns the current offset in the file.
func (f *File) tell() (int64, bool) {
	if f.f == nil || f.cmd != nil || f.mode&modeDir != 0 {
		return 0, false
	}
	if f.w != nil {
		f.w.Flush()
	}
	p, err := f.f.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, false
	}
	if f.r != nil {
		p -= int64(f.r.Buffered())
	}
	return p, true
}

func fnWhere(in *Interp, a []Value) (Value, signal) {
	f, ok := a[0].ref.(*File)
	if !ok {
		return in.err(105, a[0])
	}
	if f.mode == 0 {
		return fail()
	}
	p, ok := f.tell()
	return holds(ok, Int(p+1))
}

func fnSeek(in *Interp, a []Value) (Value, signal) {
	f, ok := a[0].ref.(*File)
	if !ok {
		return in.err(105, a[0])
	}
	n := int64(1)
	if !a[1].isNull() {
		if n, ok = toInt(a[1]); !ok {
			return in.err(101, a[1])
		}
	}
	if _, ok := f.tell(); !ok || f.mode == 0 {
		return fail()
	}
	var err error
	if n > 0 {
		_, err = f.f.Seek(n-1, io.SeekStart)
	} else {
		_, err = f.f.Seek(n, io.SeekEnd)
	}
	if err != nil {
		return fail()
	}
	if f.r != nil {
		f.r.Reset(f.f)
	}
	return ret(a[0])
}

func fnFlush(in *Interp, a []Value) (Value, signal) {
	f, ok := a[0].ref.(*File)
	if !ok {
		return in.err(105, a[0])
	}
	if f.w != nil && f.mode != 0 {
		f.w.Flush()
	}
	return ret(a[0])
}

// writeTo implements write, writes, and stop.
func (in *Interp) writeTo(f *File, a []Value, newline bool) (Value, signal) {
	last := Null
	if f.mode&modeWrite == 0 {
		return in.errn(213)
	}
	finish := func(nl bool) bool {
		if f.r != nil && f.r.Buffered() > 0 {
			// Switching from reading to writing: go to where the reader was.
			f.f.Seek(-int64(f.r.Buffered()), io.SeekCurrent)
			f.r.Reset(f.f)
		}
		if nl {
			f.w.WriteByte('\n')
		}
		return f.w.Flush() == nil
	}
	for i, v := range a {
		last = v
		if g, ok := v.ref.(*File); ok {
			if g.mode&modeWrite == 0 {
				return in.err(213, v)
			}
			// A file after the first argument also ends the line.
			if i > 0 && !finish(newline) {
				return in.errn(214)
			}
			f = g
			continue
		}
		if v.isNull() {
			continue
		}
		s, ok := toStr(v)
		if !ok {
			return in.err(109, v)
		}
		f.w.WriteString(s)
	}
	if !finish(newline) {
		return in.errn(214)
	}
	return ret(last)
}

func fnWrite(in *Interp, a []Value) (Value, signal) { return in.writeTo(in.output, a, true) }

func fnWrites(in *Interp, a []Value) (Value, signal) { return in.writeTo(in.output, a, false) }

func fnStop(in *Interp, a []Value) (Value, signal) {
	if v, sig := in.writeTo(in.errout, a, true); sig == sigError {
		return v, sig
	}
	in.exit(1)
	return fail()
}

// gate passes on what a command writes until it is closed.
type gate struct {
	mu     sync.Mutex
	w      io.Writer
	closed bool
}

func (g *gate) Write(b []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return 0, os.ErrClosed
	}
	return g.w.Write(b)
}

func (g *gate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
}

// runCommand runs c. It returns false if c can't be started.
//
// If the program is interrupted, c is killed. But processes that c started can
// live on, and Wait doesn't return while they have c's output open, unless that
// is a file. So then there is no waiting for them, and the output is cut off.
func (in *Interp) runCommand(c *exec.Cmd) bool {
	done := in.Context().Done()
	if done == nil {
		if c.Start() != nil {
			return false
		}
		c.Wait()
		return true
	}
	var gates []*gate
	guard := func(w io.Writer) io.Writer {
		if _, isFile := w.(*os.File); isFile {
			return w
		}
		g := &gate{w: w}
		gates = append(gates, g)
		return g
	}
	c.Stdout, c.Stderr = guard(c.Stdout), guard(c.Stderr)
	if c.Start() != nil {
		return false
	}
	finished := make(chan struct{})
	go func() {
		c.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-done:
		c.Process.Kill()
		for _, g := range gates {
			g.close()
		}
		in.stop.Store(true)
		in.checkInterrupt()
	}
	return true
}

func fnSystem(in *Interp, a []Value) (Value, signal) {
	s, ok := toStr(a[0])
	if !ok {
		return in.err(103, a[0])
	}
	c := in.command(s)
	if c == nil {
		return fail()
	}
	if !in.runCommand(c) {
		return ret(Int(-1))
	}
	// The result has the form of a Unix wait status, as in C.
	code := c.ProcessState.ExitCode()
	if code < 0 {
		return ret(Int(int64(waitStatus(c.ProcessState))))
	}
	return ret(Int(int64(code) << 8))
}

// pathOp makes a function of file names that produces null if op succeeds.
func pathOp(n int, op func(sys System, a ...string) error) builtinFn {
	return func(in *Interp, a []Value) (Value, signal) {
		s := make([]string, n)
		for i := range s {
			var ok bool
			if s[i], ok = toStr(a[i]); !ok {
				return in.err(103, a[i])
			}
		}
		return holds(op(in.sys, s...) == nil, Null)
	}
}

var (
	fnRemove = pathOp(1, func(sys System, a ...string) error { return sys.Remove(a[0]) })
	fnRename = pathOp(2, func(sys System, a ...string) error { return sys.Rename(a[0], a[1]) })
	fnChdir  = pathOp(1, func(sys System, a ...string) error { return sys.Chdir(a[0]) })
)
