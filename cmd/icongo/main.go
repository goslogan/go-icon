// Command icongo writes the source of a Go program that runs an Icon program.
// The compiled Icon program is embedded in it, with everything that it links, so
// "go build" makes a single executable file that needs nothing else.
package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/goslogan/go-icon/internal/command"
	"github.com/goslogan/go-icon/internal/gosrc"
	"github.com/goslogan/go-icon/internal/ucode"
	"github.com/spf13/pflag"
)

const (
	icodeDir  = "icode"
	icodeName = "program.icode"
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

	prog, _, err := gosrc.Compile(f.Args(), gosrc.Options{
		Undeclared: opt.undeclared,
		Trace:      opt.trace,
		KeepAll:    strings.ContainsAny(opt.features, "as"),
	})
	if err == nil {
		err = generate(prog, f.Args(), &opt)
	}
	if err != nil {
		// The translator has already printed its errors.
		if err != gosrc.ErrTranslation {
			fmt.Fprintln(os.Stderr, "icongo:", err)
		}
		return 1
	}
	return 0
}

const mainText = `// Made by icongo from %s.

package main

import (
	"embed"
	"os"

	"` + gosrc.ModulePath + `/runner"
)

// files holds the compiled Icon program.
//
//go:embed ` + icodeDir + `
var files embed.FS

func main() {
	os.Exit(runner.Main(files, "` + icodeDir + "/" + icodeName + `"))
}
`

// generate writes the Go program.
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

	return gosrc.Write(gosrc.Project{
		Dir:    opt.dir,
		Module: opt.module,
		Name:   names[0],
		Main:   source,
		Files:  map[string][]byte{icodeDir + "/" + icodeName: icode.Bytes()},
		Force:  opt.force,
		Silent: opt.silent,
	})
}
