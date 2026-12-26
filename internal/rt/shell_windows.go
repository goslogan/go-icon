package rt

import (
	"os"
	"os/exec"
	"syscall"
)

// Shell returns a command that has the system's command interpreter run s.
func Shell(s string) *exec.Cmd {
	shell := os.Getenv("COMSPEC")
	if shell == "" {
		shell = "cmd.exe"
	}
	c := exec.Command(shell)
	// cmd.exe has its own rules for quotes. With /S, it takes everything
	// between the first and last ones as it is.
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /S /C "` + s + `"`}
	return c
}
