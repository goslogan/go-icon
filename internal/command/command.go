// Package command holds what the icont and iconx commands have in common.
package command

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/goslogan/go-icon/internal/rt"
	"github.com/goslogan/go-icon/internal/ucode"
)

// Version describes this version of Icon.
func Version() string {
	return fmt.Sprintf("%s  (%s, %s/%s)", rt.Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

// SearchPath returns the directories listed in an environment variable, or the
// current one if it isn't set, followed by the lib directory that goes with
// the running command.
func SearchPath(env string) []string {
	path := []string{"."}
	if s, ok := os.LookupEnv(env); ok {
		path = strings.FieldsFunc(s, func(r rune) bool { return r == ':' || r == ' ' })
	}
	if dir := binDir(); dir != "" {
		path = append(path, filepath.Join(filepath.Dir(dir), "lib"))
	}
	return path
}

// binDir returns the directory of the running command, or "" if it is unknown.
func binDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(exe)
}

// Iconx returns the presumed location of iconx.
func Iconx() string {
	dir := binDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "iconx")
}

// Run runs a program and returns its exit status. name is the initial value of
// &progname.
func Run(prog *ucode.Program, name string, args []string) (int, error) {
	return Debug(prog, name, args, nil)
}

// Debug is like Run, but a debugger controls the program if d is not nil.
func Debug(prog *ucode.Program, name string, args []string, d *rt.Debugger) (int, error) {
	trace, _ := strconv.ParseInt(os.Getenv("TRACE"), 10, 64)
	var profile io.Writer
	if file := os.Getenv("ICONPROFILE"); file != "" && len(prog.ProfileLines) > 0 {
		fmt.Fprintf(os.Stderr, "[profiling to $ICONPROFILE = %s]\n", file)
		f, err := os.Create(file)
		if err != nil {
			return 0, fmt.Errorf("cannot open for profiler output: %v", err)
		}
		defer f.Close()
		profile = f
	}
	in, err := rt.New(prog, rt.Config{
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Name:    name,
		Trace:   trace,
		Profile: profile,
		Debug:   d,
	})
	if err != nil {
		return 0, err
	}
	return in.Run(args), nil
}
