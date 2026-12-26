// Command iconx runs an executable file made by icont. It can also link and
// run ucode files made by "icont -c".
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"

	"github.com/goslogan/go-icon/internal/command"
	"github.com/goslogan/go-icon/internal/rt"
	"github.com/goslogan/go-icon/internal/ucode"
)

func main() { os.Exit(run()) }

func run() int {
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [-V] [-L dir] [-cpuprofile file] file [args...]\n", os.Args[0])
	}
	var path []string
	flag.Func("L", "add `dir` to the search path for linked ucode files", func(s string) error {
		path = append(path, s)
		return nil
	})
	version := flag.Bool("V", false, "print the version")
	prof := flag.String("cpuprofile", "", "write a CPU profile of iconx to `file`")
	flag.Parse()
	if *version {
		fmt.Fprintln(os.Stderr, command.Version())
		if flag.NArg() == 0 {
			return 0
		}
	}
	if flag.NArg() == 0 {
		flag.Usage()
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "iconx:", err)
		return 1
	}

	name := flag.Arg(0)
	prog, err := load(name, path)
	if err != nil {
		return fail(err)
	}
	if *prof != "" {
		f, err := os.Create(*prof)
		if err != nil {
			return fail(err)
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			return fail(err)
		}
		defer pprof.StopCPUProfile()
	}
	status, err := command.Run(prog, strings.TrimSuffix(name, ".u1"), flag.Args()[1:])
	if err != nil {
		return fail(err)
	}
	return status
}

// load reads an executable file, or links a ucode file, whose name can be given
// without the suffix.
func load(name string, path []string) (*ucode.Program, error) {
	switch filepath.Ext(name) {
	case ".u1", ".u2", ".u":
	default:
		prog, err := ucode.ReadExecutable(name)
		if err == nil {
			return prog, nil
		}
		if _, statErr := os.Stat(name + ".u1"); statErr != nil {
			if !errors.Is(err, os.ErrNotExist) {
				err = fmt.Errorf("%s: %w", name, err)
			}
			return nil, err
		}
	}
	return ucode.Link([]string{name}, ucode.Options{
		Path:      append(path, command.SearchPath("IPATH")...),
		IsBuiltin: rt.IsBuiltin,
		Warn:      func(m string) { fmt.Fprintln(os.Stderr, m) },
		Profile:   os.Getenv("ICONPROFILE") != "",
	})
}
