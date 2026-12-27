// Package icont is the icont and icon commands. icont translates Icon programs
// and links them to make executable files; icon runs a program directly.
package icont

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/goslogan/go-icon/internal/command"
	"github.com/goslogan/go-icon/internal/rt"
	"github.com/goslogan/go-icon/internal/trans"
	"github.com/goslogan/go-icon/internal/ucode"
	"github.com/spf13/pflag"
)

const usageText = `usage: icon  sourcefile   [args]
       icon  -P 'program' [args]
       icont [-cpstuENV] [-f s] [-o ofile] [-v i] file ... [-x args]
`

// exit is the value of the panic that ends the command early.
type exit int

// Main runs icont, or icon if direct is set, and returns its exit status.
// args[0] is the name of the command; icont acts as icon if that ends in icon.
func Main(args []string, direct bool) (status int) {
	defer func() {
		switch r := recover().(type) {
		case nil:
		case exit:
			status = int(r)
		default:
			panic(r)
		}
	}()
	t := &translator{name: "icont"}
	if direct || strings.HasSuffix(strings.TrimSuffix(filepath.Base(args[0]), ".exe"), "icon") {
		t.name, t.direct = "icon", true
	}
	return t.run(args[1:])
}

func usage() {
	fmt.Fprint(os.Stderr, usageText)
	panic(exit(1))
}

func (t *translator) quitf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, t.name+": "+format+"\n", args...)
	panic(exit(1))
}

type translator struct {
	name       string // of the command, for messages
	direct     bool   // run a source file directly, as icon does
	silent     bool   // -s
	compile    bool   // -c
	preprocess bool   // -E
	noIconx    bool   // -N
	profile    bool   // -p
	version    bool   // -V
	features   string // -f
	output     string // -o
	stderr     string // -e
	source     string // -P
	script     string // -X
	trans      trans.Options
}

// flags returns the options of the command. Those that say which program to run
// at once, and so end the options, set source or script.
func (t *translator) flags() *pflag.FlagSet {
	f := pflag.NewFlagSet(t.name, pflag.ContinueOnError)
	f.SetInterspersed(false) // options after a file name can be the program's
	f.SortFlags = false
	f.Usage = func() {} // run prints it
	f.BoolVarP(&t.compile, "compile", "c", false, "only make ucode files")
	f.StringVarP(&t.stderr, "stderr", "e", "", "write the program's standard error output to `file`, or to standard output if it is -")
	f.StringVarP(&t.features, "features", "f", "", "enable features: `s` keeps all procedures, for string invocation")
	f.StringVarP(&t.output, "output", "o", "", "write the executable program to `file`")
	f.BoolVarP(&t.profile, "profile", "p", false, "make a program that can be profiled")
	f.BoolVarP(&t.silent, "silent", "s", false, "don't report progress")
	f.BoolVarP(&t.trans.Trace, "trace", "t", false, "turn on tracing in the program")
	f.BoolVarP(&t.trans.Undeclared, "undeclared", "u", false, "warn about undeclared identifiers")
	f.FuncP("verbosity", "v", "report progress unless `n` is 0", func(s string) error {
		n, err := strconv.Atoi(s)
		if err != nil {
			return errors.New("not an integer")
		}
		t.silent = n == 0
		return nil
	})
	f.BoolVarP(&t.preprocess, "preprocess", "E", false, "only write the preprocessed source")
	f.BoolVarP(&t.noIconx, "no-iconx", "N", false, "don't put the location of iconx in the program")
	f.StringVarP(&t.source, "program", "P", "", "run the program in `text`; its arguments follow")
	f.BoolVarP(&t.version, "version", "V", false, "print the version")
	f.StringVarP(&t.script, "script", "X", "", "run the source `file`; the program's arguments follow")
	return f
}

// endOfOptions returns the number of arguments up to and including a -P or -X
// option, or all of them if there isn't one. What follows such an option
// belongs to the program, even if it looks like an option.
func endOfOptions(f *pflag.FlagSet, args []string) int {
	errFound := errors.New("found")
	found := func(args []string) bool {
		return f.ParseAll(args, func(flag *pflag.Flag, _ string) error {
			if flag.Shorthand == "P" || flag.Shorthand == "X" {
				return errFound
			}
			return nil
		}) == errFound
	}
	if found(args) {
		// pflag doesn't say where it stopped, so find what it needs to get there.
		for n := range args {
			if found(args[:n]) {
				return n
			}
		}
	}
	return len(args)
}

// parseOptions handles the options in args, and returns the other arguments.
func (t *translator) parseOptions(args []string) []string {
	f := t.flags()
	end := endOfOptions(f, args)
	if err := f.Parse(args[:end]); err == pflag.ErrHelp {
		fmt.Fprint(os.Stderr, usageText, "\n", f.FlagUsages())
		panic(exit(0))
	} else if err != nil {
		fmt.Fprintln(os.Stderr, t.name+":", err)
		usage()
	}
	rest := append(f.Args(), args[end:]...)
	if t.version {
		fmt.Fprintln(os.Stderr, command.Version())
		if len(rest) == 0 && !f.Changed("program") && !f.Changed("script") {
			panic(exit(0))
		}
	}
	if f.Changed("program") {
		t.runInline(t.source, rest)
	}
	if f.Changed("script") {
		t.runScript(t.script, rest)
	}
	return rest
}

func (t *translator) run(args []string) int {
	t.trans.Path = command.SearchPath("LPATH")
	t.trans.Defines = trans.DefaultDefines
	args = t.parseOptions(args)

	if t.direct {
		if len(args) == 0 {
			usage()
		}
		t.runScript(args[0], args[1:])
	}

	var sources, link, remove []string
	execute := false
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "-x" {
			execute = true
			break
		}
		ext := ""
		if arg != "-" {
			ext = filepath.Ext(arg)
		}
		base := strings.TrimSuffix(arg, ext)
		switch strings.ToLower(ext) {
		case "", ".icn":
			if arg == "-" {
				base = "stdin"
			} else {
				arg = base + ".icn"
			}
			sources = append(sources, arg)
			// The ucode goes in the current directory.
			base = filepath.Base(base)
			remove = append(remove, base+".u1", base+".u2")
			link = append(link, base+".u1")
		case ".u", ".u1", ".u2":
			link = append(link, filepath.Base(base)+".u1")
		default:
			t.quitf("bad argument %s", arg)
		}
	}
	if link == nil {
		usage()
	}

	if sources != nil {
		if !t.preprocess {
			t.report("Translating")
		}
		if t.translate(sources) > 0 {
			return 1
		}
	}
	if t.compile || t.preprocess {
		return 0
	}

	out := t.output
	if out == "" {
		out = strings.TrimSuffix(link[0], ".u1")
	}
	t.report("Linking")
	prog, err := t.link(link, nil)
	if err == nil {
		err = t.writeExecutable(out, prog)
	}
	for _, f := range remove {
		os.Remove(f)
	}
	if err != nil {
		if fi, statErr := os.Stat(out); statErr == nil && fi.Mode().IsRegular() {
			os.Remove(out)
		}
		t.printError(err)
		return 1
	}
	if !execute {
		return 0
	}
	t.report("Executing")
	t.redirectStderr()
	return t.execute(prog, out, args)
}

// report says what the command is doing.
func (t *translator) report(s string) {
	if !t.silent {
		fmt.Fprintf(os.Stderr, "%s:\n", s)
	}
}

// translate translates source files to ucode files in the current directory, and
// returns the number of errors.
func (t *translator) translate(sources []string) int {
	t.trans.Silent = t.silent
	t.trans.Stderr = os.Stderr
	total := 0
	for _, name := range sources {
		r := io.Reader(os.Stdin)
		if name != "-" {
			f, err := os.Open(name)
			if err != nil {
				t.quitf("cannot open %s", name)
			}
			defer f.Close()
			r = f
		} else {
			name = "stdin"
		}
		t.report(name)
		if t.preprocess {
			n, err := trans.Preprocess(os.Stdout, name, r, &t.trans)
			if err != nil {
				t.quitf("%v", err)
			}
			total += n
			continue
		}
		base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
		u, n := trans.Translate(name, r, &t.trans)
		total += n
		if n > 0 {
			// Don't leave files from an earlier version of the program.
			os.Remove(base + ".u1")
			os.Remove(base + ".u2")
			continue
		}
		for ext, b := range map[string][]byte{".u1": u.U1, ".u2": u.U2} {
			if err := os.WriteFile(base+ext, b, 0o666); err != nil {
				t.quitf("cannot create %s: %v", base+ext, err)
			}
		}
	}
	if !t.silent {
		switch total {
		case 0:
			fmt.Fprintln(os.Stderr, "No errors")
		case 1:
			fmt.Fprintln(os.Stderr, "1 error")
		default:
			fmt.Fprintf(os.Stderr, "%d errors\n", total)
		}
	}
	return total
}

// link links ucode files, some of which can be in memory.
func (t *translator) link(names []string, files map[string][]byte) (*ucode.Program, error) {
	return ucode.Link(names, ucode.Options{
		Path:      command.SearchPath("IPATH"),
		IsBuiltin: rt.IsBuiltin,
		Warn:      func(m string) { fmt.Fprintln(os.Stderr, m) },
		Files:     files,
		KeepAll:   strings.ContainsAny(t.features, "as"),
		Profile:   t.profile || os.Getenv("ICONPROFILE") != "",
	})
}

func (t *translator) writeExecutable(name string, prog *ucode.Program) error {
	iconx := ""
	if !t.noIconx {
		iconx = command.Iconx()
	}
	var b bytes.Buffer
	if err := prog.WriteExecutable(&b, iconx); err != nil {
		return err
	}
	if err := os.WriteFile(name, b.Bytes(), 0o777); err != nil {
		return err
	}
	// If the file already existed, it may not be executable.
	fi, err := os.Stat(name)
	if err != nil {
		return err
	}
	if mode := fi.Mode(); mode&0o111 == 0 {
		return os.Chmod(name, mode|mode&0o444>>2)
	}
	return nil
}

func (t *translator) printError(err error) {
	if errs, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range errs.Unwrap() {
			fmt.Fprintln(os.Stderr, e)
		}
		return
	}
	fmt.Fprintln(os.Stderr, t.name+":", err)
}

func (t *translator) redirectStderr() {
	switch t.stderr {
	case "":
	case "-":
		os.Stderr = os.Stdout
	default:
		f, err := os.Create(t.stderr)
		if err != nil {
			t.quitf("could not redirect stderr to %s", t.stderr)
		}
		os.Stderr = f
	}
}

func (t *translator) execute(prog *ucode.Program, name string, args []string) int {
	status, err := command.Run(prog, name, args)
	if err != nil {
		t.quitf("%v", err)
	}
	return status
}

// runInline translates and runs a program given on the command line.
func (t *translator) runInline(source string, args []string) {
	t.runSource("[inline]", strings.NewReader(source), args)
}

// runScript translates and runs a source file.
func (t *translator) runScript(name string, args []string) {
	r := io.Reader(os.Stdin)
	if name == "-" {
		name = "stdin"
	} else {
		f, err := os.Open(name)
		if err != nil {
			t.quitf("cannot open: %s", name)
		}
		defer f.Close()
		r = f
		t.trans.Path = append([]string{filepath.Dir(name)}, t.trans.Path...)
	}
	t.runSource(name, r, args)
}

// runSource translates, links, and runs a program without writing any files. It
// doesn't return.
func (t *translator) runSource(name string, r io.Reader, args []string) {
	t.trans.Silent = true
	t.trans.Undeclared = true
	t.trans.Stderr = os.Stderr
	u, errors := trans.Translate(name, r, &t.trans)
	if errors > 0 {
		panic(exit(1))
	}
	// Give the ucode a name that no file has.
	base := strings.TrimSuffix(filepath.Base(name), ".icn")
	main := "\x00/" + base
	prog, err := t.link([]string{main}, map[string][]byte{main + ".u1": u.U1, main + ".u2": u.U2})
	if err != nil {
		t.printError(err)
		panic(exit(1))
	}
	panic(exit(t.execute(prog, name, args)))
}
