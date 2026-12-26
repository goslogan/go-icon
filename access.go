package icon

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goslogan/go-icon/internal/rt"
)

// Access says what a program can reach outside of the interpreter, besides the
// files in [Config]. Whatever isn't mentioned is denied. An operation that is
// denied fails, just as when open is given the name of a file that doesn't exist.
type Access struct {
	// Files lists the directories that open, remove, rename, and chdir can
	// use. Each covers everything below it, except what is covered by another
	// that is more specific. Symbolic links count as what they lead to.
	Files []Dir

	// Env looks up an environment variable for getenv. To give access to all
	// of them, use os.LookupEnv; for some, use [EnvOnly].
	Env func(name string) (value string, ok bool)

	// Commands is given what a program passes to system, or to open with the
	// "p" option. It returns the command to run, which isn't started yet, or an
	// error to refuse. Standard files that it doesn't set are the program's,
	// and if Dir isn't set, it is the program's current directory. The command
	// isn't subject to the restrictions on files. See [Shell].
	Commands func(command string) (*exec.Cmd, error)

	// Denied, if not nil, is told of each operation that isn't allowed: the
	// name of the Icon function, and the file, variable, or command.
	Denied func(op, target string)
}

// Dir gives access to the files in a directory.
type Dir struct {
	Path  string // if relative, to the current directory of the process
	Allow FileOps
}

// FileOps is a set of operations on files.
type FileOps uint

const (
	Read   FileOps = 1 << iota // read files
	List                       // read the names in directories
	Write                      // change, truncate, or replace existing files
	Create                     // make new files
	Remove                     // delete files

	// To rename a file takes Remove where it is, and Create where it is going,
	// or also Write to replace another file. A file can't be moved from where
	// the program isn't allowed to read it to where it is.
)

// EnvOnly returns a function for [Access] that allows only the given environment
// variables.
func EnvOnly(names ...string) func(string) (string, bool) {
	names = slices.Clone(names)
	return func(name string) (string, bool) {
		if !slices.Contains(names, name) {
			return "", false
		}
		return os.LookupEnv(name)
	}
}

// Shell is a function for [Access] that allows every command, and runs them with
// /bin/sh, or on Windows with cmd.exe.
func Shell(command string) (*exec.Cmd, error) {
	return rt.Shell(command), nil
}

var errDenied = errors.New("access denied")

// system implements rt.System.
type system struct {
	access Access
	roots  []root
	dir    string // the program's current directory
}

type root struct {
	path  string // absolute, without symbolic links
	allow FileOps
	root  *os.Root
}

func newSystem(a Access, dir string) (*system, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	s := &system{access: a, dir: dir}
	for _, d := range a.Files {
		path, err := filepath.Abs(d.Path)
		if err == nil {
			path, err = filepath.EvalSymlinks(path)
		}
		var r *os.Root
		if err == nil {
			r, err = os.OpenRoot(path)
		}
		if err != nil {
			s.close()
			return nil, fmt.Errorf("icon: access to files: %w", err)
		}
		s.roots = append(s.roots, root{path, d.Allow, r})
	}
	return s, nil
}

func (s *system) close() {
	for _, r := range s.roots {
		r.root.Close()
	}
}

func (s *system) deny(op, target string) error {
	if s.access.Denied != nil {
		s.access.Denied(op, target)
	}
	return errDenied
}

// location is a file that a program has named.
type location struct {
	root
	rel  string // relative to root
	full string
}

// inside returns path relative to dir, if it is dir or something below it.
func inside(dir, path string) (rel string, ok bool) {
	rel, err := filepath.Rel(dir, path)
	return rel, err == nil && filepath.IsLocal(rel)
}

// find works out which rule applies to a file. If follow is false, and the name
// is that of a symbolic link, it refers to the link itself.
//
// The rule depends on where the file really is. After that, os.Root makes sure
// that no change to the links can lead out of the directory.
func (s *system) find(name string, follow bool) (location, bool) {
	name = filepath.FromSlash(name)
	if !filepath.IsAbs(name) {
		name = filepath.Join(s.dir, name)
	}
	name = filepath.Clean(name)
	full, err := "", error(nil)
	if follow {
		full, err = filepath.EvalSymlinks(name)
	}
	if !follow || errors.Is(err, fs.ErrNotExist) {
		if follow {
			if _, err := os.Lstat(name); err == nil {
				return location{}, false // a link to nothing
			}
		}
		// The directory that it is in can also be missing. It doesn't matter
		// then what rule applies.
		full, err = filepath.EvalSymlinks(filepath.Dir(name))
		if errors.Is(err, fs.ErrNotExist) {
			full, err = filepath.Dir(name), nil
		}
		full = filepath.Join(full, filepath.Base(name))
	}
	if err != nil {
		return location{}, false
	}
	var l location
	found := false
	for _, r := range s.roots {
		if rel, ok := inside(r.path, full); ok && (!found || len(r.path) >= len(l.path)) {
			l, found = location{r, rel, full}, true
		}
	}
	return l, found
}

func (s *system) IsDir(name string) bool {
	l, ok := s.find(name, true)
	if !ok || l.allow == 0 {
		return false
	}
	st, err := l.root.root.Stat(l.rel)
	return err == nil && st.IsDir()
}

func (s *system) ReadDir(name string) ([]string, error) {
	l, ok := s.find(name, true)
	if !ok || l.allow&List == 0 {
		return nil, s.deny("open", name)
	}
	f, err := l.root.root.Open(l.rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	slices.Sort(names)
	return names, err
}

func (s *system) OpenFile(name string, flag int) (*os.File, error) {
	l, ok := s.find(name, true)
	if !ok {
		return nil, s.deny("open", name)
	}
	writes := flag&(os.O_WRONLY|os.O_RDWR) != 0
	if (!writes || flag&os.O_RDWR != 0) && l.allow&Read == 0 {
		return nil, s.deny("open", name)
	}
	if !writes {
		return l.root.root.Open(l.rel)
	}
	// Leave it to the system to see whether the file exists, so that there is
	// no time for that to change.
	refused := errDenied // no such error
	switch create := flag&os.O_CREATE != 0; {
	case l.allow&(Write|Create) == 0, !create && l.allow&Write == 0:
		return nil, s.deny("open", name)
	case create && l.allow&Write == 0:
		flag |= os.O_EXCL
		refused = fs.ErrExist
	case create && l.allow&Create == 0:
		flag &^= os.O_CREATE
		refused = fs.ErrNotExist
	}
	f, err := l.root.root.OpenFile(l.rel, flag, 0o666)
	if errors.Is(err, refused) {
		return nil, s.deny("open", name)
	}
	return f, err
}

// hasRule reports whether there is a rule for l itself or something below it. If
// so, moving it would change what the rule applies to.
func (s *system) hasRule(l location) bool {
	return slices.ContainsFunc(s.roots, func(r root) bool {
		_, ok := inside(l.full, r.path)
		return ok
	})
}

func (s *system) Remove(name string) error {
	l, ok := s.find(name, false)
	if !ok || l.allow&Remove == 0 || s.hasRule(l) {
		return s.deny("remove", name)
	}
	return l.root.root.Remove(l.rel)
}

func (s *system) Rename(from, to string) error {
	f, ok := s.find(from, false)
	if !ok || f.allow&Remove == 0 || s.hasRule(f) {
		return s.deny("rename", from)
	}
	t, ok := s.find(to, false)
	if !ok || t.allow&Create == 0 || s.hasRule(t) {
		return s.deny("rename", to)
	}
	if gained := t.allow &^ f.allow; gained&(Read|List) != 0 {
		return s.deny("rename", from) // it would become readable
	}
	if _, err := t.root.root.Lstat(t.rel); err == nil && t.allow&Write == 0 {
		return s.deny("rename", to)
	}
	if f.root.root == t.root.root {
		return f.root.root.Rename(f.rel, t.rel)
	}
	return os.Rename(f.full, t.full)
}

func (s *system) Chdir(name string) error {
	l, ok := s.find(name, true)
	if !ok || l.allow == 0 {
		return s.deny("chdir", name)
	}
	st, err := l.root.root.Stat(l.rel)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fs.ErrInvalid
	}
	s.dir = l.full
	return nil
}

func (s *system) Getenv(name string) (string, bool) {
	if s.access.Env != nil {
		if v, ok := s.access.Env(name); ok {
			return v, true
		}
		// It could be merely unset, which isn't for us to know.
		return "", false
	}
	s.deny("getenv", name)
	return "", false
}

func (s *system) Command(command string) (*exec.Cmd, error) {
	if s.access.Commands != nil {
		c, err := s.access.Commands(command)
		if err == nil && c != nil {
			if c.Dir == "" {
				c.Dir = s.dir
			}
			return c, nil
		}
	}
	return nil, s.deny("system", strings.TrimSpace(command))
}
