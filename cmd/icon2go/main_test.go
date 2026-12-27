package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/goslogan/go-icon/internal/gosrc"
	"github.com/goslogan/go-icon/internal/trans"
)

// unsupported lists the test programs that can't be converted yet.
var unsupported = strings.Fields(`
	coexpr edge1 edge2 edge3 endetab errkwds errors large lgint nargs optimize overflow tracer
	transmit
`)

// TestPrograms converts the interpreter's test programs, and compares their
// output with that of the C implementation. They are built together, as commands
// of one module, because that is much faster.
func TestPrograms(t *testing.T) {
	_, local := gosrc.GoIcon()
	if local == "" {
		t.Skip("the source directory of go-icon is unknown")
	}
	data := filepath.Join(local, "internal", "rt", "testdata")
	extra, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(data, "*.icn"))
	more, _ := filepath.Glob(filepath.Join(extra, "*.icn"))
	if files = append(files, more...); len(files) == 0 {
		t.Fatal("no test programs found")
	}
	dir := t.TempDir()
	mod := "module example.com/test\n\ngo 1.26\n\nrequire " + gosrc.ModulePath + " v0.0.0\n\nreplace " +
		gosrc.ModulePath + " => \"" + filepath.ToSlash(local) + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o666); err != nil {
		t.Fatal(err)
	}
	var converted []string
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".icn")
		src, err := convertFile(file)
		if slices.Contains(unsupported, name) {
			if err == nil {
				t.Errorf("%s can be converted now", name)
			} else if !strings.Contains(err.Error(), "can't be converted yet") {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err := os.Mkdir(filepath.Join(dir, name), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "main.go"), src, 0o666); err != nil {
			t.Fatal(err)
		}
		converted = append(converted, strings.TrimSuffix(file, ".icn"))
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o777); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-mod=mod", "-o", bin, "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	for _, file := range converted {
		name := filepath.Base(file)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if name == "shell" && runtime.GOOS == "windows" {
				t.Skip("needs a Unix shell")
			}
			want, err := os.ReadFile(file + ".std")
			if err != nil {
				t.Fatal(err)
			}
			exe := filepath.Join(bin, name)
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			cmd := exec.Command(exe)
			cmd.Args[0] = name // &progname
			cmd.Dir = t.TempDir()
			if in, err := os.Open(file + ".dat"); err == nil {
				defer in.Close()
				cmd.Stdin = in
			}
			got, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if err != nil && !errors.As(err, &exit) {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("output differs%s", firstDifference(got, want))
			}
		})
	}
}

func convertFile(name string) ([]byte, error) {
	prog, procs, err := gosrc.Compile([]string{name}, gosrc.Options{Source: true})
	if err != nil {
		return nil, err
	}
	src, errs := trans.GoSource(prog, procs, "Made by icon2go.")
	return src, errors.Join(errs...)
}

func firstDifference(got, want []byte) string {
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		a, b := "(end)", "(end)"
		if i < len(g) {
			a = g[i]
		}
		if i < len(w) {
			b = w[i]
		}
		if a != b {
			return ":\n got: " + a + "\nwant: " + b
		}
	}
	return ""
}

func write(t *testing.T, name, s string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(s), 0o666); err != nil {
		t.Fatal(err)
	}
}

// TestCommand uses the command as a person would.
func TestCommand(t *testing.T) {
	src, dir := t.TempDir(), filepath.Join(t.TempDir(), "new")
	write(t, filepath.Join(src, "prog.icn"), `procedure main(args)
   write(*args, args[1])
   if args[1] == "exit" then exit(helper(2))
   if args[1] == "deep" then deep(1)
   write(helper("x"))
end
procedure deep(n)
   return 1 + deep(n + 1)
end
`)
	write(t, filepath.Join(src, "helper.icn"), "procedure helper(x); return x + 1; end\n")
	if s := run([]string{"-s", "-o", dir, filepath.Join(src, "prog.icn"), filepath.Join(src, "helper")}); s != 0 {
		t.Fatalf("status %d", s)
	}
	for _, args := range [][]string{{"mod", "tidy"}, {"vet"}, {"build", "-o", "prog.exe"}} {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
	}
	for _, test := range []struct {
		arg, want string
		status    int
	}{
		{"exit", "1exit\n", 3},
		{"deep", "1deep\n\nRun-time error 301\nevaluation stack overflow\n", 1},
		{"error", "1error\n\nRun-time error 102\nnumeric expected\noffending value: \"x\"\n", 1},
	} {
		cmd := exec.Command(filepath.Join(dir, "prog.exe"), test.arg)
		out, _ := cmd.CombinedOutput()
		if string(out) != test.want || cmd.ProcessState.ExitCode() != test.status {
			t.Errorf("%s: got %q, status %d; want %q, status %d", test.arg, out, cmd.ProcessState.ExitCode(), test.want, test.status)
		}
	}
}

func TestUnsupported(t *testing.T) {
	name := filepath.Join(t.TempDir(), "p.icn")
	for code, want := range map[string]string{
		"&error := 1":    "&error",
		"x := &line":     "&line",
		"display()":      "the function display",
		"every !name(x)": "the function name",
		"x := variable":  "the function variable",
	} {
		write(t, name, "procedure main(); local x; "+code+"; end\n")
		if _, err := convertFile(name); err == nil || !strings.Contains(err.Error(), "Line 1 # "+want) ||
			!strings.Contains(err.Error(), "can't be converted yet") {
			t.Errorf("%s: %v", code, err)
		}
	}
}

// TestLink looks for the source of linked files in the program's own directory
// and in IPATH, and for files that those link.
func TestLink(t *testing.T) {
	dir, lib := t.TempDir(), t.TempDir()
	write(t, filepath.Join(dir, "p.icn"), "link one, \"two\"\nprocedure main(); one(); two(); end\n")
	write(t, filepath.Join(dir, "one.icn"), "link p2\nprocedure one(); three(); end\n")
	write(t, filepath.Join(lib, "two.icn"), "link one\nprocedure two(); end\n")
	write(t, filepath.Join(lib, "p2.icn"), "procedure three(); end\n")
	t.Setenv("LPATH", "")
	t.Setenv("IPATH", lib)
	src, err := convertFile(filepath.Join(dir, "p.icn"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"one", "two", "three"} {
		if !strings.Contains(string(src), "func "+f+"(") {
			t.Errorf("there is no function %s", f)
		}
	}
	os.Remove(filepath.Join(lib, "p2.icn"))
	if _, err := convertFile(filepath.Join(dir, "p.icn")); err == nil || !strings.Contains(err.Error(), "cannot resolve reference to file 'p2.u1'") {
		t.Errorf("a missing file: %v", err)
	}
}
