// Package runner runs the Icon programs that are embedded in Go programs by the
// icongo command. To run Icon code as a part of a larger program, or to restrict
// what it can do, use package icon instead.
package runner

import (
	"fmt"
	"io/fs"
	"os"

	"github.com/goslogan/go-icon/internal/command"
	"github.com/goslogan/go-icon/internal/ucode"
)

// Main runs the compiled program in a file made by icongo, and returns its exit
// status. It does what iconx does: the program gets the arguments of the process
// and its standard files, and can use any files and commands.
func Main(files fs.FS, name string) int {
	status, err := run(files, name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", os.Args[0], err)
		return 1
	}
	return status
}

func run(files fs.FS, name string) (int, error) {
	b, err := fs.ReadFile(files, name)
	if err != nil {
		return 0, err
	}
	prog, err := ucode.ReadIcode(b)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	return command.Run(prog, os.Args[0], os.Args[1:])
}
