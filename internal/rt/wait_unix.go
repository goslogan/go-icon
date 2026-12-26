//go:build unix

package rt

import (
	"os"
	"syscall"
)

func waitStatus(p *os.ProcessState) int {
	if w, ok := p.Sys().(syscall.WaitStatus); ok {
		return int(w)
	}
	return -1
}
