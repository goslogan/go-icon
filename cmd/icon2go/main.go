// Command icon2go translates an Icon program into Go source code, which "go build"
// makes into a single executable file. Unlike the programs that icongo writes,
// which contain the compiled Icon program and an interpreter for it, these have
// a Go function for each Icon procedure.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/goslogan/go-icon/internal/command"
	"github.com/goslogan/go-icon/internal/gosrc"
	"github.com/goslogan/go-icon/internal/trans"
	"github.com/spf13/pflag"
)

const usageText = "usage: icon2go [-stu] [-f s] [-o dir] [-m module] [--force] file ...\n"

type options struct {
	silent, undeclared, trace, force, version bool
	features, dir, module                     string
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	var opt options
	f := pflag.NewFlagSet("icon2go", pflag.ContinueOnError)
	f.SortFlags = false
	f.Usage = func() { fmt.Fprint(os.Stderr, usageText, "\n", f.FlagUsages()) }
	f.StringVarP(&opt.dir, "output", "o", ".", "write the Go program in `dir`, which is made if necessary")
	f.StringVarP(&opt.module, "module", "m", "", "the `path` of the Go module, if one is made (default example.com/ and the first file's name)")
	f.BoolVar(&opt.force, "force", false, "replace a main.go or lines.go that is different")
	f.StringVarP(&opt.features, "features", "f", "", "enable features: `s` keeps all procedures, for string invocation")
	f.BoolVarP(&opt.silent, "silent", "s", false, "don't say what to do next")
	f.BoolVarP(&opt.trace, "trace", "t", false, "trace procedure calls when the program runs")
	f.BoolVarP(&opt.undeclared, "undeclared", "u", false, "warn about undeclared identifiers")
	f.BoolVarP(&opt.version, "version", "V", false, "print the version")
	if err := f.Parse(args); err == pflag.ErrHelp {
		return 0
	} else if err != nil {
		fmt.Fprintf(os.Stderr, "icon2go: %v\n%s", err, usageText)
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
	if err := convert(f.Args(), &opt); err != nil {
		// The translator has already printed its errors.
		if err != gosrc.ErrTranslation {
			fmt.Fprintln(os.Stderr, "icon2go:", err)
		}
		return 1
	}
	return 0
}

func convert(names []string, opt *options) error {
	prog, procs, err := gosrc.Compile(names, gosrc.Options{
		Undeclared: opt.undeclared,
		KeepAll:    strings.ContainsAny(opt.features, "as"),
		Source:     true,
	})
	if err != nil {
		return err
	}
	var from []string
	for _, name := range names {
		from = append(from, fmt.Sprintf("%q", filepath.Base(name)))
	}
	source, lines, errs := trans.GoSource(prog, procs, "Made by icon2go from "+strings.Join(from, ", ")+".", opt.trace)
	if errs != nil {
		for _, err := range errs[:len(errs)-1] {
			fmt.Fprintln(os.Stderr, err)
		}
		return errs[len(errs)-1]
	}
	return gosrc.Write(gosrc.Project{
		Dir:    opt.dir,
		Module: opt.module,
		Name:   names[0],
		Main:   source,
		Files:  map[string][]byte{"lines.go": lines},
		Force:  opt.force,
		Silent: opt.silent,
	})
}
