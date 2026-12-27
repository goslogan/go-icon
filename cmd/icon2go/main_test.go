package main

import (
	"bytes"
	"errors"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/goslogan/go-icon/internal/gosrc"
	"github.com/goslogan/go-icon/internal/trans"
)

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
		src, lines, err := convertFile(file)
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
		if err := os.WriteFile(filepath.Join(dir, name, "lines.go"), lines, 0o666); err != nil {
			t.Fatal(err)
		}
		if b, err := format.Source(src); err != nil || !bytes.Equal(b, src) {
			t.Errorf("%s: gofmt would change the source (%v)", name, err)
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

// convertFile converts a file from its own directory, because error messages have
// the name that it is given.
func convertFile(name string) (source, lines []byte, err error) {
	old, err := os.Getwd()
	if err != nil {
		return nil, nil, err
	}
	if err := os.Chdir(filepath.Dir(name)); err != nil {
		return nil, nil, err
	}
	defer os.Chdir(old)
	prog, procs, err := gosrc.Compile([]string{filepath.Base(name)}, gosrc.Options{Source: true})
	if err != nil {
		return nil, nil, err
	}
	source, lines, errs := trans.GoSource(prog, procs, "Made by icon2go.", false)
	return source, lines, errors.Join(errs...)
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
	cmd := exec.Command(filepath.Join(dir, "prog.exe"), "exit")
	cmd.Env = append(os.Environ(), "TRACE=-1") // has no effect without -t
	if out, _ := cmd.CombinedOutput(); string(out) != "1exit\n" {
		t.Errorf("with TRACE: %q", out)
	}
	prog, helper := filepath.Join(src, "prog.icn"), filepath.Join(src, "helper.icn")
	for _, test := range []struct {
		arg, want string // want is the start of the output
		status    int
	}{
		{"exit", "1exit\n", 3},
		{"deep", "1deep\n\nRun-time error 301\nFile " + prog + "; Line 8\nevaluation stack overflow\nTraceback:\nmain(list_1 = [\"deep\"])\n" +
			"deep(1) from line 4 in " + prog + "\ndeep(2) from line 8 in " + prog + "\n", 1},
		{"error", "1error\n\nRun-time error 102\nFile " + helper + "; Line 1\nnumeric expected\noffending value: \"x\"\nTraceback:\n" +
			"main(list_1 = [\"error\"])\nhelper(\"x\") from line 5 in " + prog + "\n{\"x\" + 1} from line 1 in " + helper + "\n", 1},
	} {
		cmd := exec.Command(filepath.Join(dir, "prog.exe"), test.arg)
		out, _ := cmd.CombinedOutput()
		if len(out) > 1000 {
			out = out[:1000]
		}
		if !strings.HasPrefix(string(out), test.want) || cmd.ProcessState.ExitCode() != test.status {
			t.Errorf("%s: got %q, status %d; want %q, status %d", test.arg, out, cmd.ProcessState.ExitCode(), test.want, test.status)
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
	src, _, err := convertFile(filepath.Join(dir, "p.icn"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"one", "two", "three"} {
		if !strings.Contains(string(src), "func "+f+"(") {
			t.Errorf("there is no function %s", f)
		}
	}
	os.Remove(filepath.Join(lib, "p2.icn"))
	if _, _, err := convertFile(filepath.Join(dir, "p.icn")); err == nil || !strings.Contains(err.Error(), "cannot resolve reference to file 'p2.u1'") {
		t.Errorf("a missing file: %v", err)
	}
}
