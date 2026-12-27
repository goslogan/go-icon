// Command icongo writes the source of a Go program that runs an Icon program.
// The compiled Icon program is embedded in it, with everything that it links, so
// "go build" makes a single executable file that needs nothing else.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/goslogan/go-icon/internal/command"
	"github.com/goslogan/go-icon/internal/rt"
	"github.com/goslogan/go-icon/internal/trans"
	"github.com/goslogan/go-icon/internal/ucode"
	"github.com/spf13/pflag"
)

const (
	modulePath = "github.com/goslogan/go-icon"
	goVersion  = "1.26" // what modulePath needs
	icodeDir   = "icode"
	icodeName  = "program.icode"
)

const usageText = "usage: icongo [-stu] [-f s] [-o dir] [-m module] [--force] file ...\n"

type options struct {
	silent, undeclared, trace, force, version bool
	features, dir, module                     string
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	var opt options
	f := pflag.NewFlagSet("icongo", pflag.ContinueOnError)
	f.SortFlags = false
	f.Usage = func() { fmt.Fprint(os.Stderr, usageText, "\n", f.FlagUsages()) }
	f.StringVarP(&opt.dir, "output", "o", ".", "write the Go program in `dir`, which is made if necessary")
	f.StringVarP(&opt.module, "module", "m", "", "the `path` of the Go module, if one is made (default example.com/ and the first file's name)")
	f.BoolVar(&opt.force, "force", false, "replace a main.go that is different")
	f.StringVarP(&opt.features, "features", "f", "", "enable features: `s` keeps all procedures, for string invocation")
	f.BoolVarP(&opt.silent, "silent", "s", false, "don't say what to do next")
	f.BoolVarP(&opt.trace, "trace", "t", false, "turn on tracing in the program")
	f.BoolVarP(&opt.undeclared, "undeclared", "u", false, "warn about undeclared identifiers")
	f.BoolVarP(&opt.version, "version", "V", false, "print the version")
	if err := f.Parse(args); err == pflag.ErrHelp {
		return 0
	} else if err != nil {
		fmt.Fprintf(os.Stderr, "icongo: %v\n%s", err, usageText)
		return 1
	}
	if opt.version {
		fmt.Fprintln(os.Stderr, command.Version())
		if f.NArg() == 0 {
			return 0
		}
	}
	if f.NArg() == 0 {
		fmt.Fprint(os.Stderr, usageText)
		return 1
	}

	prog, err := compile(f.Args(), &opt)
	if err == nil {
		err = generate(prog, f.Args(), &opt)
	}
	if err != nil {
		// The translator has already printed its errors.
		if err != errTranslation {
			fmt.Fprintln(os.Stderr, "icongo:", err)
		}
		return 1
	}
	return 0
}

var errTranslation = errors.New("translation errors")

// compile translates source files, and links them with any ucode files. Files
// that they include or link can be in the same directories.
func compile(names []string, opt *options) (*ucode.Program, error) {
	var dirs, link []string
	files := map[string][]byte{}
	failed := false
	for i, name := range names {
		dir := filepath.Dir(name)
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
		ext := filepath.Ext(name)
		base := strings.TrimSuffix(name, ext)
		switch strings.ToLower(ext) {
		case ".u", ".u1", ".u2":
			link = append(link, base+".u1")
			continue
		case "":
			name += ".icn"
		case ".icn":
		default:
			return nil, fmt.Errorf("bad argument %s", name)
		}
		r, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		u, n := trans.Translate(name, r, &trans.Options{
			Path:       append([]string{dir}, command.SearchPath("LPATH")...),
			Defines:    trans.DefaultDefines,
			Undeclared: opt.undeclared,
			Trace:      opt.trace,
			Silent:     true,
			Stderr:     os.Stderr,
		})
		r.Close()
		failed = failed || n > 0
		// Give the ucode a name that no file has.
		base = fmt.Sprintf("\x00%d/%s", i, filepath.Base(base))
		files[base+".u1"], files[base+".u2"] = u.U1, u.U2
		link = append(link, base+".u1")
	}
	if failed {
		return nil, errTranslation
	}
	return ucode.Link(link, ucode.Options{
		Path:      append(dirs, command.SearchPath("IPATH")...),
		IsBuiltin: rt.IsBuiltin,
		Warn:      func(m string) { fmt.Fprintln(os.Stderr, m) },
		Files:     files,
		KeepAll:   strings.ContainsAny(opt.features, "as"),
	})
}

const mainText = `// Made by icongo from %s.

package main

import (
	"embed"
	"os"

	"` + modulePath + `/runner"
)

// files holds the compiled Icon program.
//
//go:embed ` + icodeDir + `
var files embed.FS

func main() {
	os.Exit(runner.Main(files, "` + icodeDir + "/" + icodeName + `"))
}
`

// generate writes the Go program. It checks for files that it shouldn't replace
// before it writes anything.
func generate(prog *ucode.Program, names []string, opt *options) error {
	var icode bytes.Buffer
	if err := prog.WriteIcode(&icode); err != nil {
		return err
	}
	var from []string
	for _, name := range names {
		from = append(from, fmt.Sprintf("%q", filepath.Base(name)))
	}
	source := fmt.Appendf(nil, mainText, strings.Join(from, ", "))

	mainFile := filepath.Join(opt.dir, "main.go")
	if old, err := os.ReadFile(mainFile); err == nil {
		if !bytes.Equal(old, source) && !opt.force {
			return fmt.Errorf("%s already exists, and is different; use --force to replace it", mainFile)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	goMod, err := findGoMod(opt.dir)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Join(opt.dir, icodeDir), 0o777); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(opt.dir, icodeDir, icodeName), icode.Bytes(), 0o666); err != nil {
		return err
	}
	if err := os.WriteFile(mainFile, source, 0o666); err != nil {
		return err
	}
	version, local := goIcon()
	var steps []string
	if goMod == "" {
		module := opt.module
		if module == "" {
			module = "example.com/" + moduleName(names[0])
		}
		if err := os.WriteFile(filepath.Join(opt.dir, "go.mod"), modText(module, version, local), 0o666); err != nil {
			return err
		}
		steps = []string{"go mod tidy"}
	} else if b, err := os.ReadFile(goMod); err != nil {
		return err
	} else if !bytes.Contains(b, []byte(modulePath)) {
		// It is the user's own module, so leave it to them to change it.
		if local != "" {
			steps = []string{fmt.Sprintf("go mod edit -replace %q", modulePath+"="+filepath.ToSlash(local)), "go mod tidy"}
		} else {
			steps = []string{"go get " + modulePath + atVersion(version)}
		}
	}
	if !opt.silent {
		where := opt.dir
		if where == "." {
			where = "this directory"
		}
		fmt.Fprintf(os.Stderr, "To build the Go program, run these commands in %s:\n", where)
		for _, s := range append(steps, "go build") {
			fmt.Fprintln(os.Stderr, "   ", s)
		}
	}
	return nil
}

// findGoMod returns the go.mod file that applies to a directory, which needn't
// exist yet, or "".
func findGoMod(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		name := filepath.Join(dir, "go.mod")
		if fi, err := os.Stat(name); err == nil && !fi.IsDir() {
			return name, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// goIcon says where the Go program should get go-icon, so that it is the same as
// this: the version, or for one that isn't published, the directory of its
// source. Neither is known if that was built with -trimpath.
func goIcon() (version, local string) {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Path == modulePath && info.Main.Sum != "" {
		return info.Main.Version, ""
	}
	if _, file, _, ok := runtime.Caller(0); ok && filepath.IsAbs(file) {
		dir := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil && bytes.HasPrefix(b, []byte("module "+modulePath)) {
			return "", dir
		}
	}
	return "", ""
}

// atVersion returns the suffix that asks "go get" for a version.
func atVersion(version string) string {
	if version == "" {
		return ""
	}
	return "@" + version
}

func modText(module, version, local string) []byte {
	b := fmt.Appendf(nil, "module %s\n\ngo %s\n", module, goVersion)
	if version != "" {
		b = fmt.Appendf(b, "\nrequire %s %s\n", modulePath, version)
	} else if local != "" {
		b = fmt.Appendf(b, "\nrequire %s v0.0.0\n\nreplace %[1]s => %q\n", modulePath, filepath.ToSlash(local))
	}
	return b
}

var notInModuleName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// moduleName returns the last part of a module path for a program. "go build"
// gives the executable file that name.
func moduleName(file string) string {
	base := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	if s := strings.Trim(notInModuleName.ReplaceAllString(base, "-"), "-"); s != "" {
		return s
	}
	return "program"
}
