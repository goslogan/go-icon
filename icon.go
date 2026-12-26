// Package icon runs programs written in the Icon programming language, and lets
// Go and Icon code call each other.
//
//	prog, err := icon.Compile("words.icn", `
//	procedure words(s)
//	   local w
//	   s ? while tab(upto(&letters)) do {
//	      w := tab(many(&letters))
//	      suspend w
//	      }
//	end`)
//	...
//	in, err := prog.New(icon.Config{})
//	...
//	defer in.Close()
//	for v, err := range in.Generate(ctx, "words", "to be or not") {
//		...
//	}
//
// A [Program] is compiled code. It never changes, so any number of goroutines
// can use one. An [Interp] is a running instance, with its own global variables
// and open files. Only one goroutine can use it at a time.
//
// By default a program can't reach files, commands, or environment variables;
// see [Access]. There is no limit on the memory or, unless a context provides
// one, the time that it uses. So this package doesn't make it safe to run
// hostile code.
package icon

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/goslogan/go-icon/internal/rt"
	"github.com/goslogan/go-icon/internal/trans"
	"github.com/goslogan/go-icon/internal/ucode"
)

// Compiler says how to compile programs. The zero value is ready to use.
type Compiler struct {
	// Path lists the directories to search for $include files, and for the
	// ucode files that link declarations name. For CompileFiles, the
	// directories that the source files are in come first.
	//
	// Nothing else can be read by a program while it is being compiled, so a
	// file name in it is of no use if it leads anywhere else, even by way of a
	// symbolic link. In particular, the current directory isn't searched
	// unless Path includes ".".
	Path []string
	// Defines lists preprocessor symbols to define with the value 1.
	Defines []string
	// Funcs and GenFuncs are Go functions for Icon code to call. They take the
	// place of any built-in functions with the same names.
	Funcs    map[string]Func
	GenFuncs map[string]GenFunc
}

// Program is a compiled Icon program.
type Program struct {
	prog     *ucode.Program
	name     string
	funcs    map[string]Func
	genFuncs map[string]GenFunc
}

// SourceError is an error in an Icon source file.
type SourceError struct {
	File string
	Line int
	Msg  string
}

func (e *SourceError) Error() string { return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg) }

// Compile compiles source with the zero Compiler. The name is for error messages.
func Compile(name, source string) (*Program, error) { return new(Compiler).Compile(name, source) }

// Compile compiles a program. The name is for error messages. If there are
// errors in the source, the result contains a [*SourceError] for each, in the way
// of [errors.Join].
//
// The program doesn't need a main procedure unless [Interp.Main] is to be used.
func (c *Compiler) Compile(name, source string) (*Program, error) {
	return c.compile([]string{name}, false, func(string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(source)), nil
	})
}

// CompileFiles compiles a program from one or more source files.
func (c *Compiler) CompileFiles(names ...string) (*Program, error) {
	if len(names) == 0 {
		return nil, errors.New("icon: no files to compile")
	}
	return c.compile(names, true, func(name string) (io.ReadCloser, error) { return os.Open(name) })
}

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*$`)

// compile compiles source files that it gets from open. If onDisk is true, the
// names say where they are.
func (c *Compiler) compile(names []string, onDisk bool, open func(string) (io.ReadCloser, error)) (*Program, error) {
	for _, name := range slices.Concat(slices.Collect(maps.Keys(c.Funcs)), slices.Collect(maps.Keys(c.GenFuncs))) {
		if !identifier.MatchString(name) {
			return nil, fmt.Errorf("icon: %q can't be the name of a function", name)
		}
		if c.Funcs[name] != nil && c.GenFuncs[name] != nil {
			return nil, fmt.Errorf("icon: %s is in both Funcs and GenFuncs", name)
		}
	}

	path := c.Path
	if onDisk {
		path = nil
		for _, name := range names {
			if d := filepath.Dir(name); !slices.Contains(path, d) {
				path = append(path, d)
			}
		}
		path = append(path, c.Path...)
	}
	dirs, err := openSourceDirs(path)
	if err != nil {
		return nil, fmt.Errorf("icon: search path: %w", err)
	}
	defer dirs.close()

	files := map[string][]byte{}
	var bases []string
	var errs []error
	for i, name := range names {
		r, err := open(name)
		if err != nil {
			return nil, err
		}
		includes := path
		if onDisk {
			// This file's own directory comes before those of the others.
			includes = append([]string{filepath.Dir(name)}, path...)
		}
		u, n := trans.Translate(name, r, &trans.Options{
			Path:    includes,
			Open:    dirs.open,
			Defines: append(slices.Clone(trans.DefaultDefines), c.Defines...),
			Silent:  true,
			Stderr:  io.Discard,
			Report: func(file string, line int, msg string) {
				errs = append(errs, &SourceError{file, line, msg})
			},
		})
		r.Close()
		if n > 0 && errs == nil {
			errs = append(errs, fmt.Errorf("%s: %d errors", name, n))
		}
		// Give the ucode a name that no file has.
		base := fmt.Sprintf("\x00%d/%s", i, strings.TrimSuffix(filepath.Base(name), ".icn"))
		files[base+".u1"], files[base+".u2"] = u.U1, u.U2
		bases = append(bases, base)
	}
	if errs != nil {
		return nil, errors.Join(errs...)
	}
	prog, err := ucode.Link(bases, ucode.Options{
		Path: path,
		Open: dirs.open,
		IsBuiltin: func(name string) bool {
			return rt.IsBuiltin(name) || c.Funcs[name] != nil || c.GenFuncs[name] != nil
		},
		Files:   files,
		KeepAll: true,
	})
	if err != nil {
		return nil, err
	}
	return &Program{
		prog:     prog,
		name:     strings.TrimSuffix(names[0], ".icn"),
		funcs:    maps.Clone(c.Funcs),
		genFuncs: maps.Clone(c.GenFuncs),
	}, nil
}
