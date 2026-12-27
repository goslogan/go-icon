package ucode

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Version is the ucode version written by icont and accepted here.
const Version = "U9.0.00"

// Symbol flags, from src/icont/link.h.
const (
	fGlobal   = 01
	fUnref    = 02
	fProc     = 04
	fRecord   = 010
	fDynamic  = 020
	fStatic   = 040
	fBuiltin  = 0100
	fArgument = 01000
	fIntLit   = 02000
	fRealLit  = 04000
	fStrLit   = 010000
	fCsetLit  = 020000
)

// Options configures Link.
type Options struct {
	// Path lists directories searched for linked files that are not found
	// relative to the current directory.
	Path []string
	// Open opens ucode files. If it is nil, os.Open does.
	Open func(name string) (io.ReadCloser, error)
	// IsBuiltin reports whether a name is a built-in function.
	IsBuiltin func(name string) bool
	// Warn receives linker warnings. It may be nil.
	Warn func(msg string)
	// Files gives the contents of ucode files that are not on disk.
	Files map[string][]byte
	// KeepAll keeps unreferenced procedures and records, which are otherwise
	// dropped unless an invocable declaration says that they are wanted.
	KeepAll bool
	// Profile makes the program count visits to source lines.
	Profile bool
}

type global struct {
	name   string
	flag   int
	nargs  int
	fields []string
	refs   []*global
	index  int
	proc   *Proc
	rec    int
	warn   bool // report undeclared identifiers
}

type local struct {
	name string
	flag int
	glob *global
	slot int
}

type linker struct {
	opt     Options
	files   []string // base names, without suffix
	seen    map[string]bool
	globals []*global
	byName  map[string]*global
	invoke  []string
	invAll  bool
	prog    *Program
	fields  map[string]int
	errs    []error // that don't prevent more from being found
}

// Link reads the named ucode files, and everything they link, and returns the
// resulting program. Names may be given with or without a .u1 or .u2 suffix.
func Link(names []string, opt Options) (*Program, error) {
	if opt.Open == nil {
		opt.Open = func(name string) (io.ReadCloser, error) { return os.Open(name) }
	}
	l := &linker{
		opt:    opt,
		seen:   map[string]bool{},
		byName: map[string]*global{},
		fields: map[string]int{},
		prog:   &Program{},
		invAll: opt.KeepAll,
	}
	l.putGlobal("main", 0, 0) // must be the first global
	for _, n := range names {
		if err := l.addFile(n); err != nil {
			return nil, err
		}
	}
	// l.files grows as link declarations are seen.
	for i := 0; i < len(l.files); i++ {
		if err := l.readGlobals(l.files[i]); err != nil {
			return nil, err
		}
	}
	if !l.invAll {
		if err := l.dropUnreferenced(); err != nil {
			return nil, err
		}
	}
	l.numberRecords()
	for _, f := range l.files {
		if err := l.readCode(f); err != nil {
			return nil, err
		}
	}
	if l.errs != nil {
		return nil, errors.Join(l.errs...)
	}
	l.finish()
	return l.prog, nil
}

func (l *linker) warnf(format string, args ...any) {
	if l.opt.Warn != nil {
		l.opt.Warn(fmt.Sprintf(format, args...))
	}
}

// fatalf records an error in the source file that base came from.
func (l *linker) fatalf(base, format string, args ...any) {
	l.errs = append(l.errs, errors.New(filepath.Base(base)+".icn: "+fmt.Sprintf(format, args...)))
}

func (l *linker) addFile(name string) error {
	// As in C Icon, .u1 replaces any suffix, even .icn. Files in memory are
	// named exactly, with or without it.
	base := name
	if _, ok := l.opt.Files[name+".u1"]; !ok {
		base = strings.TrimSuffix(name, filepath.Ext(name))
	}
	names := []string{base}
	for _, d := range l.opt.Path {
		// As in C Icon, this replaces any directory that the name has.
		names = append(names, filepath.Join(d, filepath.Base(base)))
	}
	for _, full := range names {
		if _, ok := l.opt.Files[full+".u1"]; !ok {
			f, err := l.opt.Open(full + ".u1")
			if err != nil {
				continue
			}
			f.Close()
		}
		if !l.seen[full] {
			l.seen[full] = true
			l.files = append(l.files, full)
		}
		return nil
	}
	return fmt.Errorf("cannot resolve reference to file '%s'", name)
}

// lineReader reads a ucode file line by line. Each line is an opcode and an
// optional operand field.
type lineReader struct {
	name string
	line int
	r    *bufio.Reader
	f    io.Closer
}

func (l *linker) open(name string) (*lineReader, error) {
	if b, ok := l.opt.Files[name]; ok {
		r := bytes.NewReader(b)
		return &lineReader{name: name, r: bufio.NewReader(r), f: io.NopCloser(r)}, nil
	}
	f, err := l.opt.Open(name)
	if err != nil {
		return nil, err
	}
	return &lineReader{name: name, r: bufio.NewReader(f), f: f}, nil
}

func (r *lineReader) next() (op, arg string, err error) {
	for {
		s, err := r.r.ReadString('\n')
		if s == "" && err != nil {
			if err == io.EOF {
				return "", "", io.EOF
			}
			return "", "", err
		}
		r.line++
		s = strings.TrimLeft(strings.TrimRight(s, "\r\n"), " \t")
		if s == "" {
			continue
		}
		if i := strings.IndexAny(s, " \t"); i >= 0 {
			return s[:i], strings.TrimLeft(s[i:], " \t"), nil
		}
		return s, "", nil
	}
}

func (r *lineReader) errorf(format string, args ...any) error {
	return fmt.Errorf("%s:%d: %s", r.name, r.line, fmt.Sprintf(format, args...))
}

// fields splits a comma-separated operand and requires at least n parts.
func (r *lineReader) split(s string, n int) ([]string, error) {
	p := strings.Split(s, ",")
	if len(p) < n {
		return nil, r.errorf("ill-formed ucode operand %q", s)
	}
	return p, nil
}

func (r *lineReader) num(s string, base int) (int, error) {
	n, err := strconv.ParseInt(s, base, 32)
	if err != nil {
		return 0, r.errorf("bad number %q in ucode", s)
	}
	return int(n), nil
}

func (l *linker) putGlobal(name string, flag, nargs int) *global {
	g := l.byName[name]
	if g == nil {
		g = &global{name: name}
		l.byName[name] = g
		l.globals = append(l.globals, g)
	}
	g.flag |= flag | fGlobal
	g.nargs = nargs
	return g
}

// readGlobals merges the declarations in a .u2 file into the symbol table.
func (l *linker) readGlobals(base string) error {
	r, err := l.open(base + ".u2")
	if err != nil {
		return err
	}
	defer r.f.Close()

	op, arg, err := r.next()
	if err != nil || op != "version" {
		return r.errorf("ucode file has no version identification")
	}
	if arg != Version {
		return r.errorf("ucode version is %s, expected %s", arg, Version)
	}
	warn := false
	for {
		op, arg, err = r.next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch op {
		case "record":
			p, err := r.split(arg, 2)
			if err != nil {
				return err
			}
			n, err := r.num(p[1], 10)
			if err != nil {
				return err
			}
			if g := l.byName[p[0]]; g != nil && g.flag&^fGlobal != 0 {
				l.fatalf(base, "\"%s\": inconsistent redeclaration", p[0])
				for ; n > 0; n-- {
					r.next()
				}
				break
			}
			g := l.putGlobal(p[0], fRecord, n)
			for ; n > 0; n-- {
				f, _, err := r.next()
				if err != nil {
					return err
				}
				fp, err := r.split(f, 2)
				if err != nil {
					return err
				}
				g.fields = append(g.fields, fp[1])
			}
		case "impl":
			warn = arg != "local"
		case "trace":
			l.prog.Trace = true
		case "global":
			n, err := r.num(arg, 10)
			if err != nil {
				return err
			}
			for ; n > 0; n-- {
				d, _, err := r.next()
				if err != nil {
					return err
				}
				p, err := r.split(d, 4)
				if err != nil {
					return err
				}
				flag, err := r.num(p[1], 8)
				if err != nil {
					return err
				}
				nargs, err := r.num(p[3], 10)
				if err != nil {
					return err
				}
				g := l.byName[p[2]]
				isProc := flag&fProc != 0
				if g != nil && isProc && g.flag != fGlobal {
					l.fatalf(base, "\"%s\": inconsistent redeclaration", p[2])
				} else if g == nil || isProc {
					g = l.putGlobal(p[2], flag, nargs)
					g.warn = warn
				}
			}
		case "invocable":
			if strings.HasPrefix(arg, "0") {
				l.invAll = true
			} else {
				l.invoke = append(l.invoke, arg)
			}
		case "link":
			if err := l.addFile(arg); err != nil {
				return err
			}
		default:
			return r.errorf("ill-formed global file: %q", op)
		}
	}
}

// resolve binds a local symbol table entry, as putlocal does in lsym.c.
// The returned entry has slot unset for locals and statics.
func (l *linker) resolve(name string, flag int) (local, error) {
	lp := local{name: name, flag: flag}
	switch {
	case flag == 0:
		if g := l.byName[name]; g != nil {
			lp.flag, lp.glob = fGlobal, g
		} else if l.opt.IsBuiltin(name) {
			lp.flag = fGlobal
			lp.glob = l.putGlobal(name, fBuiltin|fProc, -1)
		} else {
			lp.flag = fDynamic
		}
	case flag&fGlobal != 0:
		lp.glob = l.byName[name]
		if lp.glob == nil {
			return lp, fmt.Errorf("global %q not in global table", name)
		}
	}
	return lp, nil
}

func parseLocal(r *lineReader, arg string) (idx, flag int, name string, err error) {
	p, err := r.split(arg, 3)
	if err != nil {
		return
	}
	if idx, err = r.num(p[0], 10); err != nil {
		return
	}
	flag, err = r.num(p[1], 8)
	return idx, flag, p[2], err
}

// dropUnreferenced removes globals that cannot be reached from main or from
// an invocable declaration.
func (l *linker) dropUnreferenced() error {
	for _, f := range l.files {
		if err := l.scanRefs(f); err != nil {
			return err
		}
	}
	for _, g := range l.globals {
		g.flag |= fUnref
	}
	var mark func(*global)
	mark = func(g *global) {
		if g.flag&fUnref != 0 {
			g.flag &^= fUnref
			for _, r := range g.refs {
				mark(r)
			}
		}
	}
	mark(l.globals[0])
	for _, name := range l.invoke {
		if g := l.byName[name]; g != nil {
			mark(g)
		}
	}
	keep := l.globals[:0]
	for _, g := range l.globals {
		if g.flag&fUnref != 0 {
			delete(l.byName, g.name)
		} else {
			keep = append(keep, g)
		}
	}
	l.globals = keep
	return nil
}

func (l *linker) scanRefs(base string) error {
	r, err := l.open(base + ".u1")
	if err != nil {
		return err
	}
	defer r.f.Close()
	var cur *global
	locals := map[int]*global{}
	for {
		op, arg, err := r.next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch op {
		case "proc":
			if cur = l.byName[arg]; cur == nil {
				return r.errorf("procedure %q not in global table", arg)
			}
			clear(locals)
		case "local":
			i, flag, name, err := parseLocal(r, arg)
			if err != nil {
				return err
			}
			lp, err := l.resolve(name, flag)
			if err != nil {
				return r.errorf("%v", err)
			}
			if lp.glob != nil {
				locals[i] = lp.glob
			}
		case "var":
			i, err := r.num(arg, 10)
			if err != nil {
				return err
			}
			if g := locals[i]; g != nil && cur != nil {
				cur.refs = append(cur.refs, g)
				delete(locals, i)
			}
		}
	}
}

func (l *linker) numberRecords() {
	for _, g := range l.globals {
		if g.flag&fRecord == 0 {
			continue
		}
		rec := &Record{Name: g.name, Fields: g.fields}
		for _, f := range g.fields {
			id, ok := l.fields[f]
			if !ok {
				id = len(l.prog.Fields)
				l.fields[f] = id
				l.prog.Fields = append(l.prog.Fields, f)
			}
			rec.FieldIDs = append(rec.FieldIDs, id)
		}
		g.rec = len(l.prog.Records)
		l.prog.Records = append(l.prog.Records, rec)
	}
}

// readCode reads a .u1 file and generates code for each wanted procedure.
func (l *linker) readCode(base string) error {
	r, err := l.open(base + ".u1")
	if err != nil {
		return err
	}
	defer r.f.Close()
	file := ""
	line, col := 0, 0
	for {
		op, arg, err := r.next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch op {
		case "filen":
			file = arg
		case "proc":
			g := l.byName[arg]
			if g == nil || g.flag&fProc == 0 || g.flag&fBuiltin != 0 {
				// Unreferenced: skip it, but track the source position.
				for op != "end" {
					if op, arg, err = r.next(); err != nil {
						return r.errorf("unterminated procedure")
					}
					if op == "filen" {
						file = arg
					}
				}
				continue
			}
			pr := &procReader{l: l, r: r, g: g, file: file, line: line, col: col}
			if err := pr.read(); err != nil {
				return err
			}
			file, line, col = pr.file, pr.line, pr.col
		default:
			return r.errorf("unexpected %q outside a procedure", op)
		}
	}
}

type patch struct{ pc, label int }

type procReader struct {
	l         *linker
	r         *lineReader
	g         *global
	p         *Proc
	file      string
	line, col int
	locals    map[int]local
	consts    map[int]int
	labels    map[int]int
	patches   []patch
	args      []string
	dynamics  []string
	keywords  map[string]int
}

func (pr *procReader) emit(op Op, a int) {
	pr.p.Code = append(pr.p.Code, Instr{op, int32(a)})
}

func (pr *procReader) addConst(c Const) int {
	pr.p.Consts = append(pr.p.Consts, c)
	return len(pr.p.Consts) - 1
}

func (pr *procReader) read() error {
	pr.p = &Proc{Name: pr.g.name, NParam: pr.g.nargs, FirstStatic: pr.l.prog.NStatics}
	pr.locals = map[int]local{}
	pr.consts = map[int]int{}
	pr.labels = map[int]int{}
	pr.keywords = map[string]int{}
	if pr.file != "" {
		pr.p.Files = append(pr.p.Files, FileEntry{0, pr.file})
	}
	if pr.line != 0 {
		pr.p.Lines = append(pr.p.Lines, LineEntry{0, pr.line, pr.col})
	}
	for {
		op, arg, err := pr.r.next()
		if err != nil {
			return pr.r.errorf("unterminated procedure %s", pr.g.name)
		}
		if op == "end" {
			break
		}
		if err := pr.one(op, arg); err != nil {
			return err
		}
	}
	for _, pt := range pr.patches {
		target, ok := pr.labels[pt.label]
		if !ok {
			return pr.r.errorf("undefined label L%d in %s", pt.label, pr.g.name)
		}
		pr.p.Code[pt.pc].A = int32(target)
	}
	pr.p.Locals = append(pr.args, pr.dynamics...)
	pr.l.prog.NStatics += len(pr.p.Statics)
	pr.g.proc = pr.p
	return nil
}

func (pr *procReader) one(op, arg string) error {
	pc := len(pr.p.Code)
	switch op {
	case "local":
		i, flag, name, err := parseLocal(pr.r, arg)
		if err != nil {
			return err
		}
		lp, err := pr.l.resolve(name, flag)
		if err != nil {
			return pr.r.errorf("%v", err)
		}
		switch {
		case lp.flag&fArgument != 0:
			lp.slot = len(pr.args)
			pr.args = append(pr.args, name)
		case lp.flag&fDynamic != 0:
			if flag == 0 && pr.g.warn {
				pr.l.warnf("%s: \"%s\": undeclared identifier, procedure %s", pr.file, name, pr.g.name)
			}
			lp.slot = len(pr.dynamics)
			pr.dynamics = append(pr.dynamics, name)
		case lp.flag&fStatic != 0:
			lp.slot = pr.p.FirstStatic + len(pr.p.Statics)
			pr.p.Statics = append(pr.p.Statics, name)
		}
		pr.locals[i] = lp
		return nil
	case "con":
		return pr.constant(arg)
	case "declend":
		return nil
	case "filen":
		pr.file = arg
		pr.p.Files = append(pr.p.Files, FileEntry{pc, arg})
		return nil
	case "line":
		n, err := pr.r.num(arg, 10)
		pr.line = n
		if pr.l.opt.Profile {
			pr.emit(OpLine, len(pr.l.prog.ProfileLines))
			pr.l.prog.ProfileLines = append(pr.l.prog.ProfileLines, SourceLine{pr.file, n})
		}
		return err
	case "colm":
		n, err := pr.r.num(arg, 10)
		pr.col = n
		pr.p.Lines = append(pr.p.Lines, LineEntry{pc, pr.line, n})
		return err
	case "lab":
		n, err := pr.r.num(strings.TrimPrefix(arg, "L"), 10)
		if err != nil {
			return err
		}
		if _, dup := pr.labels[n]; dup {
			return pr.r.errorf("multiply defined label in ucode")
		}
		pr.labels[n] = pc
		return nil
	}

	info, ok := ops[op]
	if !ok {
		return pr.r.errorf("illegal opcode %q", op)
	}
	switch info.arg {
	case argNone:
		pr.emit(info.op, 0)
	case argLabel:
		n, err := pr.r.num(strings.TrimPrefix(arg, "L"), 10)
		if err != nil {
			return err
		}
		pr.patches = append(pr.patches, patch{pc, n})
		pr.emit(info.op, 0)
	case argField:
		id, ok := pr.l.fields[arg]
		if !ok {
			id = -1
		}
		pr.emit(info.op, id)
	case argKeyword:
		switch arg {
		case "fail":
			pr.emit(OpEfail, 0)
		case "null":
			pr.emit(OpPnull, 0)
		default:
			k, ok := pr.keywords[arg]
			if !ok {
				k = pr.addConst(Const{Kind: ConstKeyword, Str: arg})
				pr.keywords[arg] = k
			}
			pr.emit(OpKeywd, k)
		}
	default:
		n, err := pr.r.num(arg, 10)
		if err != nil {
			return err
		}
		switch info.arg {
		case argInt:
			pr.emit(info.op, n)
		case argInvoke:
			if n == -1 {
				pr.emit(OpApply, 0)
			} else {
				pr.emit(OpInvoke, n)
			}
		case argConst:
			k, ok := pr.consts[n]
			if !ok {
				return pr.r.errorf("undefined constant %d", n)
			}
			// A literal too big for a machine word is kept as a string and
			// converted by unary plus, just as the C linker arranges.
			if pr.p.Consts[k].Kind == ConstBigInt {
				pr.emit(OpPnull, 0)
				pr.emit(OpConst, k)
				pr.emit(OpNumber, 0)
			} else {
				pr.emit(OpConst, k)
			}
		case argVar:
			lp, ok := pr.locals[n]
			if !ok {
				return pr.r.errorf("undefined local %d", n)
			}
			switch {
			case lp.flag&fGlobal != 0:
				// The final index is filled in by finish, once every
				// built-in reference has been seen.
				pr.emit(OpGlobal, pr.l.globalIndex(lp.glob))
			case lp.flag&fStatic != 0:
				pr.emit(OpStatic, lp.slot)
			case lp.flag&fArgument != 0:
				pr.emit(OpArg, lp.slot)
			default:
				pr.emit(OpArg, pr.p.NArgs()+lp.slot)
			}
		}
	}
	return nil
}

// globalIndex returns a global's position. Globals are only ever appended
// once unreferenced ones have been dropped, so an index stays valid.
func (l *linker) globalIndex(g *global) int {
	if g.index < len(l.globals) && l.globals[g.index] == g {
		return g.index
	}
	for i, x := range l.globals {
		x.index = i
	}
	return g.index
}

func (pr *procReader) constant(arg string) error {
	p, err := pr.r.split(arg, 3)
	if err != nil {
		return err
	}
	k, err := pr.r.num(p[0], 10)
	if err != nil {
		return err
	}
	flag, err := pr.r.num(p[1], 8)
	if err != nil {
		return err
	}
	var c Const
	switch {
	case flag&fIntLit != 0:
		if len(p) < 4 {
			return pr.r.errorf("ill-formed integer constant")
		}
		c = IntConst(p[3])
	case flag&fRealLit != 0:
		f, err := strconv.ParseFloat(p[2], 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return pr.r.errorf("bad real constant %q", p[2])
		}
		c = Const{Kind: ConstReal, Real: f}
	case flag&(fStrLit|fCsetLit) != 0:
		n, err := pr.r.num(p[2], 10)
		if err != nil {
			return err
		}
		if len(p) < 3+n {
			return pr.r.errorf("ill-formed string constant")
		}
		b := make([]byte, n)
		for i := range b {
			v, err := strconv.ParseUint(p[3+i], 8, 8)
			if err != nil {
				return pr.r.errorf("bad character %q in constant", p[3+i])
			}
			b[i] = byte(v)
		}
		c = Const{Kind: ConstString, Str: string(b)}
		if flag&fCsetLit != 0 {
			c.Kind = ConstCset
		}
	default:
		return pr.r.errorf("illegal constant")
	}
	pr.consts[k] = pr.addConst(c)
	return nil
}

// IntConst converts an integer literal, which may have a radix prefix. One that
// is too big is a string, which operators convert.
func IntConst(s string) Const {
	digits, base := s, 10
	if i := strings.IndexAny(s, "rR"); i >= 0 {
		if b, err := strconv.Atoi(s[:i]); err == nil && b >= 2 && b <= 36 {
			digits, base = s[i+1:], b
		}
	}
	if n, err := strconv.ParseInt(digits, base, 64); err == nil {
		return Const{Kind: ConstInt, Int: n}
	}
	return Const{Kind: ConstBigInt, Str: s}
}

func (l *linker) finish() {
	for _, g := range l.globals {
		out := Global{Name: g.name}
		switch {
		case g.flag&fBuiltin != 0:
			out.Kind = GlobalBuiltin
		case g.flag&fProc != 0 && g.proc != nil:
			out.Kind = GlobalProc
			out.Index = len(l.prog.Procs)
			l.prog.Procs = append(l.prog.Procs, g.proc)
		case g.flag&fRecord != 0:
			out.Kind = GlobalRecord
			out.Index = g.rec
		}
		l.prog.Globals = append(l.prog.Globals, out)
	}
}
