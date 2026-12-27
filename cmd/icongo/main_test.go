package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func write(t *testing.T, name, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(s), 0o666); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func goRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func icongo(t *testing.T, status int, args ...string) {
	t.Helper()
	if got := run(append([]string{"-s"}, args...)); got != status {
		t.Fatalf("icongo %q: status %d, not %d", args, got, status)
	}
}

// expect runs the program that was built in dir.
func expect(t *testing.T, dir, name, want string, status int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	cmd := exec.Command(filepath.Join(dir, name), "-V", "a b")
	cmd.Stdin = strings.NewReader("input\n")
	out, err := cmd.CombinedOutput()
	var e *exec.ExitError
	if err != nil && !errors.As(err, &e) {
		t.Fatal(err)
	}
	if string(out) != want || cmd.ProcessState.ExitCode() != status {
		t.Errorf("got %q, status %d; want %q, status %d", out, cmd.ProcessState.ExitCode(), want, status)
	}
}

const program = `$include "text.icn"
procedure main(args)
   every writes(!args, ";")
   write(TEXT, read())
   other()
   exit(3)
end
`

func TestBuild(t *testing.T) {
	src, dir := t.TempDir(), filepath.Join(t.TempDir(), "new", "dir")
	write(t, filepath.Join(src, "my prog.icn"), program)
	write(t, filepath.Join(src, "text.icn"), "$define TEXT \"text \"\n")
	write(t, filepath.Join(src, "other.icn"), "procedure other(); write(\"other\"); end\n")
	args := []string{"-o", dir, filepath.Join(src, "my prog.icn"), filepath.Join(src, "other")}
	icongo(t, 0, args...)
	goRun(t, dir, "mod", "tidy")
	goRun(t, dir, "build")
	goRun(t, dir, "vet")
	expect(t, dir, "my-prog", "-V;a b;text input\nother\n", 3)

	// A new version of the program doesn't change go.mod.
	mod := read(t, filepath.Join(dir, "go.mod")) + "\n// mine\n"
	write(t, filepath.Join(dir, "go.mod"), mod)
	write(t, filepath.Join(src, "other.icn"), "procedure other(); write(\"new\"); end\n")
	icongo(t, 0, args...)
	if got := read(t, filepath.Join(dir, "go.mod")); got != mod {
		t.Errorf("go.mod is now:\n%s", got)
	}
	goRun(t, dir, "build")
	expect(t, dir, "my-prog", "-V;a b;text input\nnew\n", 3)
}

// TestInModule adds a program to a module that someone already has.
func TestInModule(t *testing.T) {
	top := t.TempDir()
	const mod = "module example.org/top\n\ngo 1.26\n"
	write(t, filepath.Join(top, "go.mod"), mod)
	write(t, filepath.Join(top, "p.icn"), "procedure main(); write(\"p\"); end\n")
	dir := filepath.Join(top, "cmd", "p")
	icongo(t, 0, "-o", dir, filepath.Join(top, "p.icn"))
	if got := read(t, filepath.Join(top, "go.mod")); got != mod {
		t.Errorf("go.mod is now:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		t.Error("there is another go.mod")
	}
	// What icongo says to do:
	_, local := goIcon()
	if local == "" {
		t.Skip("the source directory of go-icon is unknown")
	}
	goRun(t, dir, "mod", "edit", "-replace", modulePath+"="+local)
	goRun(t, dir, "mod", "tidy")
	goRun(t, dir, "build")
	expect(t, dir, "p", "p\n", 0)
}

// TestKeep checks that nothing is written if there is a problem.
func TestKeep(t *testing.T) {
	src, dir := t.TempDir(), t.TempDir()
	good, bad := filepath.Join(src, "good.icn"), filepath.Join(src, "bad.icn")
	write(t, good, "procedure main(); end\n")
	write(t, bad, "procedure main(); )(; end\n")
	mainFile := filepath.Join(dir, "main.go")
	write(t, mainFile, "package mine\n")
	icongo(t, 1)
	icongo(t, 1, "-o", dir, bad)
	icongo(t, 1, "-o", dir, filepath.Join(src, "nosuch"))
	icongo(t, 1, "-o", dir, filepath.Join(src, "good.c"))
	icongo(t, 1, "-o", dir, good)
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || read(t, mainFile) != "package mine\n" {
		t.Errorf("files changed: %v", entries)
	}
	icongo(t, 0, "--force", "-m", "example.org/x", "-o", dir, good)
	if !strings.Contains(read(t, mainFile), "runner.Main") {
		t.Error("--force didn't replace main.go")
	}
	if !strings.HasPrefix(read(t, filepath.Join(dir, "go.mod")), "module example.org/x\n") {
		t.Error("-m didn't name the module")
	}
}

func TestModule(t *testing.T) {
	want := "module m\n\ngo " + goVersion + "\n\nrequire " + modulePath + " v1.2.3\n"
	if got := modText("m", "v1.2.3", ""); string(got) != want {
		t.Errorf("got:\n%s", got)
	}
	if !strings.Contains(read(t, "../../go.mod"), "\ngo "+goVersion+"\n") {
		t.Error("goVersion is not the version in go.mod")
	}
	for file, want := range map[string]string{
		"dir/a.icn": "a", "a b.c.icn": "a-b-c", "+.icn": "program", "x.u1": "x",
	} {
		if got := moduleName(file); got != want {
			t.Errorf("moduleName(%q) = %q, not %q", file, got, want)
		}
	}
}
