package icon

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// sourceDirs are the directories that a program can read while it is compiled.
type sourceDirs []sourceDir

type sourceDir struct {
	path string // absolute
	root *os.Root
}

// openSourceDirs opens directories, ignoring any that don't exist.
func openSourceDirs(paths []string) (sourceDirs, error) {
	var dirs sourceDirs
	for _, p := range paths {
		p, err := filepath.Abs(p)
		if err != nil {
			dirs.close()
			return nil, err
		}
		r, err := os.OpenRoot(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			dirs.close()
			return nil, err
		}
		dirs = append(dirs, sourceDir{p, r})
	}
	return dirs, nil
}

func (dirs sourceDirs) close() {
	for _, d := range dirs {
		d.root.Close()
	}
}

// open opens a file for the translator or linker if it is in one of the
// directories. os.Root refuses symbolic links that lead out of them. The result
// is the same for a file that is somewhere else as for one that doesn't exist.
func (dirs sourceDirs) open(name string) (io.ReadCloser, error) {
	path, err := filepath.Abs(name)
	if err != nil {
		return nil, fs.ErrNotExist
	}
	for _, d := range dirs {
		if rel, ok := inside(d.path, path); ok {
			if f, err := d.root.Open(rel); err == nil {
				return f, nil
			}
		}
	}
	return nil, fs.ErrNotExist
}
