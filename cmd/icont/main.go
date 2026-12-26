// Command icont translates Icon programs and links them to make executable
// files. If it is called icon, it runs a program directly instead.
package main

import (
	"bytes"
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
)

const usageText = `usage: icon  sourcefile   [args]
       icon  -P 'program' [args]
       icont [-cpstuENV] [-f s] [-o ofile] [-v i] file ... [-x args]
`

// exit is the value of the panic that ends the command early.
type exit int

func main() {
	os.Exit(func() (status int) {
		defer func() {
			switch r := recover().(type) {
			case nil:
			case exit:
				status = int(r)
			default:
				panic(r)
			}
		}()
		return new(translator).run(os.Args)
	}())
}

func usage() {
	fmt.Fprint(os.Stderr, usageText)
	panic(exit(1))
}

func quitf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "icont: "+format+"\n", args...)
	panic(exit(1))
}

type translator struct {
	silent     bool   // -s
	noLink     bool   // -c or -E
	preprocess bool   // -E
	noIconx    bool   // -N
	keepAll    bool   // -f s
	profile    bool   // -p
	output     string // -o
	stderr     string // -e
	trans      trans.Options
}

// parseOptions handles the options in args[1:], and returns the rest. An
// option that takes a value can have it attached, and others can be combined.
func (t *translator) parseOptions(args []string) []string {
	args = args[1:]
	for len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' {
		opts := args[0][1:]
		args = args[1:]
		if opts == "-" {
			break
		}
		for opts != "" {
			opt := opts[0]
			opts = opts[1:]
			value := ""
			if strings.IndexByte("efovPX", opt) >= 0 {
				if value, opts = opts, ""; value == "" {
					if len(args) == 0 {
						usage()
					}
					value, args = args[0], args[1:]
				}
			}
			switch opt {
			case 'c': // compile only
				t.noLink = true
			case 'e': // redirect the program's standard error output
				t.stderr = value
			case 'f': // enable features; the only one is string invocation
				t.keepAll = strings.ContainsAny(value, "as")
			case 'o':
				t.output = value
			case 'p':
				t.profile = true
			case 's':
				t.silent = true
			case 't':
				t.trans.Trace = true
			case 'u':
				t.trans.Undeclared = true
			case 'v':
				n, err := strconv.Atoi(value)
				if err != nil {
					quitf("bad operand to -v option: %s", value)
				}
				t.silent = n == 0
			case 'E':
				t.preprocess = true
				t.noLink = true
			case 'N':
				t.noIconx = true
			case 'P':
				t.runInline(value, args)
			case 'V':
				fmt.Fprintln(os.Stderr, command.Version())
				if len(args) == 0 {
					panic(exit(0))
				}
			case 'X':
				t.runScript(value, args)
			default:
				usage()
			}
		}
	}
	return args
}

func (t *translator) run(args []string) int {
	t.trans.Path = command.SearchPath("LPATH")
	t.trans.Defines = trans.DefaultDefines
	t.profile = os.Getenv("ICONPROFILE") != ""
	name := strings.TrimSuffix(filepath.Base(args[0]), ".exe")
	args = t.parseOptions(args)

	if strings.HasSuffix(name, "icon") {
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
			quitf("bad argument %s", arg)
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
	if t.noLink {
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
		printError(err)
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
				quitf("cannot open %s", name)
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
				quitf("%v", err)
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
				quitf("cannot create %s: %v", base+ext, err)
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
		KeepAll:   t.keepAll,
		Profile:   t.profile,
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

func printError(err error) {
	if errs, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range errs.Unwrap() {
			fmt.Fprintln(os.Stderr, e)
		}
		return
	}
	fmt.Fprintln(os.Stderr, "icont:", err)
}

func (t *translator) redirectStderr() {
	switch t.stderr {
	case "":
	case "-":
		os.Stderr = os.Stdout
	default:
		f, err := os.Create(t.stderr)
		if err != nil {
			quitf("could not redirect stderr to %s", t.stderr)
		}
		os.Stderr = f
	}
}

func (t *translator) execute(prog *ucode.Program, name string, args []string) int {
	status, err := command.Run(prog, name, args)
	if err != nil {
		quitf("%v", err)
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
			quitf("cannot open: %s", name)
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
		printError(err)
		panic(exit(1))
	}
	panic(exit(t.execute(prog, name, args)))
}
