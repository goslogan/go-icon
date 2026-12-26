package rt

import (
	"os"
	"os/exec"
	"path/filepath"
)

// System is how programs reach the operating system, apart from the standard
// files. An error makes the operation fail.
type System interface {
	IsDir(name string) bool
	ReadDir(name string) ([]string, error)
	OpenFile(name string, flag int) (*os.File, error)
	Remove(name string) error
	Rename(from, to string) error
	Chdir(name string) error
	Getenv(name string) (string, bool)
	Command(command string) (*exec.Cmd, error)
}

// osSystem gives programs all the access that this process has.
type osSystem struct{}

func (osSystem) IsDir(name string) bool {
	st, err := os.Stat(name)
	return err == nil && st.IsDir()
}

func (osSystem) ReadDir(name string) ([]string, error) {
	ents, err := os.ReadDir(name)
	names := make([]string, len(ents))
	for i, e := range ents {
		names[i] = e.Name()
	}
	return names, err
}

func (osSystem) OpenFile(name string, flag int) (*os.File, error) {
	return os.OpenFile(name, flag, 0o666)
}

func (osSystem) Remove(name string) error { return os.Remove(name) }

func (osSystem) Rename(from, to string) error { return os.Rename(from, to) }

func (osSystem) Chdir(name string) error { return os.Chdir(filepath.FromSlash(name)) }

func (osSystem) Getenv(name string) (string, bool) { return os.LookupEnv(name) }

func (osSystem) Command(command string) (*exec.Cmd, error) {
	return exec.Command("/bin/sh", "-c", command), nil
}
