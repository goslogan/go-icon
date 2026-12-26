// Command iconx links the ucode files produced by "icont -c" and runs the
// resulting program.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"

	"go-icon/internal/rt"
	"go-icon/internal/ucode"
)

func main() { os.Exit(run()) }

func run() int {
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [-L dir] [-cpuprofile file] file[.u1] [args...]\n", os.Args[0])
	}
	var path []string
	flag.Func("L", "add `dir` to the search path for linked files", func(s string) error {
		path = append(path, s)
		return nil
	})
	prof := flag.String("cpuprofile", "", "write a CPU profile to `file`")
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		return 2
	}
	path = append(path, strings.FieldsFunc(os.Getenv("IPATH"), func(r rune) bool { return r == ':' || r == ' ' })...)

	name := flag.Arg(0)
	prog, err := ucode.Link([]string{name}, ucode.Options{
		Path:      path,
		IsBuiltin: rt.IsBuiltin,
		Warn:      func(m string) { fmt.Fprintln(os.Stderr, "iconx: warning:", m) },
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "iconx:", err)
		return 1
	}
	trace, _ := strconv.ParseInt(os.Getenv("TRACE"), 10, 64)
	in, err := rt.New(prog, rt.Config{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Name:   strings.TrimSuffix(name, filepath.Ext(name)),
		Trace:  trace,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "iconx:", err)
		return 1
	}
	if *prof != "" {
		f, err := os.Create(*prof)
		if err != nil {
			fmt.Fprintln(os.Stderr, "iconx:", err)
			return 1
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintln(os.Stderr, "iconx:", err)
			return 1
		}
		defer pprof.StopCPUProfile()
	}
	return in.Run(flag.Args()[1:])
}
