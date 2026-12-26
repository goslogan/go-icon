//go:build !windows

package rt

import "os/exec"

// Shell returns a command that has the system's command interpreter run s.
func Shell(s string) *exec.Cmd { return exec.Command("/bin/sh", "-c", s) }
