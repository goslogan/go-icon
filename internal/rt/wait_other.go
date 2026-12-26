//go:build !unix

package rt

import "os"

func waitStatus(p *os.ProcessState) int { return p.ExitCode() }
