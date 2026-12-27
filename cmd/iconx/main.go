// Command iconx runs an executable file made by icont. It can also link and
// run ucode files made by "icont -c".
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"

	"github.com/goslogan/go-icon/internal/command"
	"github.com/goslogan/go-icon/internal/rt"
	"github.com/goslogan/go-icon/internal/ucode"
	"github.com/spf13/pflag"
)

func main() { os.Exit(run()) }

func run() int {
	flags := pflag.NewFlagSet("iconx", pflag.ContinueOnError)
	flags.SetInterspersed(false) // options after the file name are the program's
	flags.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [-V] [-L dir] [--cpuprofile file] file [args...]\n\n%s",
			os.Args[0], flags.FlagUsages())
	}
	path := flags.StringArrayP("path", "L", nil, "add `dir` to the search path for linked ucode files")
	version := flags.BoolP("version", "V", false, "print the version")
	prof := flags.String("cpuprofile", "", "write a CPU profile of iconx to `file`")
	if err := flags.Parse(os.Args[1:]); err == pflag.ErrHelp {
		return 0
	} else if err != nil {
		fmt.Fprintln(os.Stderr, "iconx:", err)
		flags.Usage()
		return 2
	}
	if *version {
		fmt.Fprintln(os.Stderr, command.Version())
		if flags.NArg() == 0 {
			return 0
		}
	}
	if flags.NArg() == 0 {
		flags.Usage()
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "iconx:", err)
		return 1
	}

	name := flags.Arg(0)
	prog, err := load(name, *path)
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
	status, err := command.Run(prog, strings.TrimSuffix(name, ".u1"), flags.Args()[1:])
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
		name += ".u1"
	}
	return ucode.Link([]string{name}, ucode.Options{
		Path:      append(path, command.SearchPath("IPATH")...),
		IsBuiltin: rt.IsBuiltin,
		Warn:      func(m string) { fmt.Fprintln(os.Stderr, m) },
		Profile:   os.Getenv("ICONPROFILE") != "",
	})
}
