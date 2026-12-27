// Package gosrc holds what the commands that turn Icon programs into Go
// programs have in common.
package gosrc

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
)

// ModulePath is the module that the Go programs use.
const ModulePath = "github.com/goslogan/go-icon"

const goVersion = "1.26" // what ModulePath needs

// Options says how to compile an Icon program.
type Options struct {
	Undeclared bool // warn about undeclared identifiers
	Trace      bool // turn on tracing in the program
	KeepAll    bool // keep procedures that nothing refers to
	Source     bool // look for the source of linked files, instead of ucode
}

// ErrTranslation means that there were errors in the Icon program, which have
// already been printed.
var ErrTranslation = errors.New("translation errors")

// Compile translates source files, and links them with any ucode files. Files
// that they include or link can be in the same directories. It also returns the
// procedures that were translated.
func Compile(names []string, opt Options) (*ucode.Program, []*trans.Procedure, error) {
	var dirs, link []string
	var procs []*trans.Procedure
	files := map[string][]byte{}
	failed := false
	translate := func(name, base string) error {
		r, err := os.Open(name)
		if err != nil {
			return err
		}
		defer r.Close()
		u, n := trans.Translate(name, r, &trans.Options{
			Path:       append([]string{filepath.Dir(name)}, command.SearchPath("LPATH")...),
			Defines:    trans.DefaultDefines,
			Undeclared: opt.Undeclared,
			Trace:      opt.Trace,
			Silent:     true,
			Stderr:     os.Stderr,
		})
		failed = failed || n > 0
		procs = append(procs, u.Procs...)
		files[base+".u1"], files[base+".u2"] = u.U1, u.U2
		link = append(link, base+".u1")
		return nil
	}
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
			return nil, nil, fmt.Errorf("bad argument %s", name)
		}
		base = filepath.Base(base)
		if _, dup := files[base+".u1"]; dup || !opt.Source {
			base = fmt.Sprintf("\x00%d/%s", i, base) // a name that no file has
		}
		if err := translate(name, base); err != nil {
			return nil, nil, err
		}
	}
	if opt.Source {
		path := slices.Concat(dirs, command.SearchPath("LPATH"), command.SearchPath("IPATH"))
		for i := 0; i < len(link); i++ { // link grows
			for _, name := range linked(files[strings.TrimSuffix(link[i], "1")+"2"]) {
				if _, ok := files[name+".u1"]; ok {
					continue
				}
				if file := findSource(name, path); file != "" {
					if err := translate(file, name); err != nil {
						return nil, nil, err
					}
				}
			}
		}
	}
	if failed {
		return nil, nil, ErrTranslation
	}
	prog, err := ucode.Link(link, ucode.Options{
		Path:      append(dirs, command.SearchPath("IPATH")...),
		IsBuiltin: rt.IsBuiltin,
		Warn:      func(m string) { fmt.Fprintln(os.Stderr, m) },
		Files:     files,
		KeepAll:   opt.KeepAll,
	})
	return prog, procs, err
}

// linked returns the names of the files that a .u2 file links, without suffixes.
func linked(u2 []byte) []string {
	var names []string
	for s := range strings.Lines(string(u2)) {
		if name, ok := strings.CutPrefix(s, "link\t"); ok {
			names = append(names, strings.TrimSuffix(strings.TrimSpace(name), ".u1"))
		}
	}
	return names
}

// findSource returns the source file for a linked name. Like the linker, it looks
// for the name itself, and then for its last part in each directory of path.
func findSource(name string, path []string) string {
	list := []string{name + ".icn"}
	for _, dir := range path {
		list = append(list, filepath.Join(dir, filepath.Base(name)+".icn"))
	}
	for _, file := range list {
		if fi, err := os.Stat(file); err == nil && !fi.IsDir() {
			return file
		}
	}
	return ""
}

// Project is a Go program to be written.
type Project struct {
	Dir    string // which is made if necessary
	Module string // path of the module, if one is made; or ""
	Name   string // the Icon source file, for making up a module path
	Main   []byte // contents of main.go
	Files  map[string][]byte
	Force  bool // replace Go files that are different
	Silent bool // don't say what to do next
}

// Write writes a Go program. It checks for files that it shouldn't replace
// before it writes anything.
func Write(p Project) error {
	check := func(name string, b []byte) error {
		name = filepath.Join(p.Dir, name)
		if old, err := os.ReadFile(name); err == nil {
			if !bytes.Equal(old, b) && !p.Force {
				return fmt.Errorf("%s already exists, and is different; use --force to replace it", name)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := check("main.go", p.Main); err != nil {
		return err
	}
	for name, b := range p.Files {
		if strings.HasSuffix(name, ".go") {
			if err := check(name, b); err != nil {
				return err
			}
		}
	}
	goMod, err := findGoMod(p.Dir)
	if err != nil {
		return err
	}

	write := func(name string, b []byte) error {
		name = filepath.Join(p.Dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(name), 0o777); err != nil {
			return err
		}
		return os.WriteFile(name, b, 0o666)
	}
	for name, b := range p.Files {
		if err := write(name, b); err != nil {
			return err
		}
	}
	if err := write("main.go", p.Main); err != nil {
		return err
	}
	version, local := GoIcon()
	var steps []string
	if goMod == "" {
		module := p.Module
		if module == "" {
			module = "example.com/" + moduleName(p.Name)
		}
		if err := write("go.mod", modText(module, version, local)); err != nil {
			return err
		}
		steps = []string{"go mod tidy"}
	} else if b, err := os.ReadFile(goMod); err != nil {
		return err
	} else if !bytes.Contains(b, []byte(ModulePath)) {
		// It is the user's own module, so leave it to them to change it.
		if local != "" {
			steps = []string{fmt.Sprintf("go mod edit -replace %q", ModulePath+"="+filepath.ToSlash(local)), "go mod tidy"}
		} else {
			steps = []string{"go get " + ModulePath + atVersion(version)}
		}
	}
	if !p.Silent {
		where := p.Dir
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

// GoIcon says where the Go program should get go-icon, so that it is the same as
// this: the version, or for one that isn't published, the directory of its
// source. Neither is known if that was built with -trimpath.
func GoIcon() (version, local string) {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Path == ModulePath && info.Main.Sum != "" {
		return info.Main.Version, ""
	}
	if _, file, _, ok := runtime.Caller(0); ok && filepath.IsAbs(file) {
		dir := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil && bytes.HasPrefix(b, []byte("module "+ModulePath)) {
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
		b = fmt.Appendf(b, "\nrequire %s %s\n", ModulePath, version)
	} else if local != "" {
		b = fmt.Appendf(b, "\nrequire %s v0.0.0\n\nreplace %[1]s => %q\n", ModulePath, filepath.ToSlash(local))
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
