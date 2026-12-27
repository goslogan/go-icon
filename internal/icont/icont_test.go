package icont

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// The tests run this test binary as if it were icont, or icon if it is called
// cmd/icon.
func TestMain(m *testing.M) {
	if os.Getenv("ICONT_TEST_MAIN") != "" {
		os.Exit(Main(os.Args, os.Args[0] == "cmd/icon"))
	}
	os.Exit(m.Run())
}

const hello = `procedure main(args)
   write("Hello, ", get(args) | "there", ".")
   every 1 to 7 do
      sqrt(42)
end
`

// icont returns a function that runs the command, under the given name, in a
// new directory that holds hello.icn.
func icont(t *testing.T) (dir string, run func(stdin, name string, args ...string) string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	write(t, filepath.Join(dir, "hello.icn"), hello)
	return dir, func(stdin, name string, args ...string) string {
		t.Helper()
		cmd := &exec.Cmd{Path: exe, Args: append([]string{name}, args...), Dir: dir}
		// The race detector would make each command wait for a second at its end.
		cmd.Env = append(os.Environ(), "ICONT_TEST_MAIN=1", "GORACE=atexit_sleep_ms=0")
		return output(t, cmd, stdin)
	}
}

// output returns what a command writes, followed by its status if that isn't 0.
func output(t *testing.T, cmd *exec.Cmd, stdin string) string {
	t.Helper()
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if e, ok := err.(*exec.ExitError); ok {
		return string(out) + "[" + e.Error() + "]"
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func write(t *testing.T, name, s string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(s), 0o666); err != nil {
		t.Fatal(err)
	}
}

func expect(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// files checks which files there are, besides hello.icn.
func files(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		if e.Name() != "hello.icn" {
			got = append(got, e.Name())
		}
	}
	expect(t, strings.Join(got, " "), strings.Join(want, " "))
}

func TestCompileAndRun(t *testing.T) {
	dir, run := icont(t)
	expect(t, run("", "icont", "hello", "-x"),
		"Translating:\nhello.icn:\n  main\nNo errors\nLinking:\nExecuting:\nHello, there.\n")
	files(t, dir, "hello")
	expect(t, run("", "icont", "-uso", "olleh", "hello.icn", "-x", "you"), "Hello, you.\n")
	files(t, dir, "hello", "olleh")
}

func TestSeparateCompilation(t *testing.T) {
	dir, run := icont(t)
	write(t, filepath.Join(dir, "main.icn"), "link hello2\nprocedure main(); f(x); end\n")
	write(t, filepath.Join(dir, "hello2.icn"), "procedure f(); write(\"f\"); end\nprocedure g(); end\n")
	expect(t, run("", "icont", "-s", "-c", "-u", "main", "hello2"), "")
	files(t, dir, "hello2.icn", "hello2.u1", "hello2.u2", "main.icn", "main.u1", "main.u2")
	expect(t, run("", "icont", "-s", "main.u", "-x"),
		"main.icn: \"x\": undeclared identifier, procedure main\nf\n")
	files(t, dir, "hello2.icn", "hello2.u1", "hello2.u2", "main", "main.icn", "main.u1", "main.u2")
}

// TestLinkSuffix checks that ucode can name a file to link with any suffix. The
// itweak debugger, for one, makes ucode that has the name of a source file.
func TestLinkSuffix(t *testing.T) {
	dir, run := icont(t)
	write(t, filepath.Join(dir, "a.b.icn"), "link f\nprocedure main(); f(); end\n")
	write(t, filepath.Join(dir, "f.icn"), "procedure f(); write(\"f\"); end\n")
	expect(t, run("", "icont", "-s", "-c", "a.b.icn", "f"), "")
	u2, err := os.ReadFile(filepath.Join(dir, "a.b.u2"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"f.u1", "f.icn", "f"} {
		write(t, filepath.Join(dir, "a.b.u2"), strings.Replace(string(u2), "f.u1", name, 1))
		expect(t, run("", "icont", "-s", "a.b.u", "-x"), "f\n")
	}
	expect(t, run("", "icon", "a.b.icn"), "f\n")
}

func TestTrace(t *testing.T) {
	_, run := icont(t)
	expect(t, run("", "icont", "-st", "hello", "-x", "you"),
		"             :       main(list_1 = [\"you\"])\nHello, you.\nhello.icn    :    5  main failed\n")
}

func TestScripts(t *testing.T) {
	dir, run := icont(t)
	expect(t, run("", "icont", "-X", "hello.icn", "a"), "Hello, a.\n")
	expect(t, run("", "icon", "hello.icn", "b"), "Hello, b.\n")
	expect(t, run("#!/usr/bin/env icon\n"+hello, "icon", "-", "c"), "Hello, c.\n")
	expect(t, run("", "icon", "-P", "procedure main(a); write(&progname, *a); end", "x", "y"), "[inline]2\n")
	files(t, dir)
}

// TestOptions checks the ways to write options, and where they end.
func TestOptions(t *testing.T) {
	dir, run := icont(t)
	const list = "procedure main(a); every writes(!a, \";\"); end"
	for _, args := range [][]string{
		{"-P", list}, {"-P" + list}, {"-sP", list}, {"-s", "-uP" + list},
		{"-o", "-P", "-P", list}, {"--silent", "--program", list}, {"--program=" + list},
	} {
		args = append(args, "-s", "--", "-X", "--nosuch", "-P", "x")
		expect(t, run("", "icont", args...), "-s;--;-X;--nosuch;-P;x;")
	}
	write(t, filepath.Join(dir, "list.icn"), list)
	expect(t, run("", "icont", "-X", "list.icn", "-h", "-P"), "-h;-P;")
	expect(t, run("", "icon", "list.icn", "-h", "-P"), "-h;-P;")
	expect(t, run("", "icon", "--", "list.icn", "--", "-V"), "--;-V;")
	expect(t, run(list, "icont", "-X", "-", "-V"), "-V;")
	expect(t, run("", "icont", "-s", "list", "-x", "-s", "-x", "--help"), "-s;-x;--help;")
	files(t, dir, "list", "list.icn")
	expect(t, run("", "icont", "-v1", "-soolleh", "hello"), "")
	expect(t, run("", "icont", "--output=yy", "-v", "0", "hello"), "")
	expect(t, run("", "icont", "-sv1", "-c", "hello"), "Translating:\nhello.icn:\n  main\nNo errors\n")
	files(t, dir, "hello.u1", "hello.u2", "list", "list.icn", "olleh", "yy")

	const usage = usageText + "[exit status 1]"
	expect(t, run("", "icont", "-q", "hello"), "icont: unknown shorthand flag: 'q' in -q\n"+usage)
	expect(t, run("", "icont", "-o"), "icont: flag needs an argument: 'o' in -o\n"+usage)
	expect(t, run("", "icont", "-v", "x", "hello"),
		"icont: invalid argument \"x\" for \"-v, --verbosity\" flag: not an integer\n"+usage)
	if out := run("", "icont", "--help"); strings.Count(out, "usage:") != 1 || !strings.Contains(out, "-o, --output file") {
		t.Errorf("--help wrote:\n%s", out)
	}
	if out := run("", "icont", "-V"); strings.Count(out, "\n") != 1 || strings.Contains(out, "exit") {
		t.Errorf("-V wrote:\n%s", out)
	}
}

// TestIcon checks that the icon command doesn't depend on its name.
func TestIcon(t *testing.T) {
	dir, run := icont(t)
	for _, name := range []string{"cmd/icon", "icon", "bin/icon.exe"} {
		expect(t, run("", name, "hello.icn", "-V"), "Hello, -V.\n")
		expect(t, run(hello, name, "-", "d"), "Hello, d.\n")
		expect(t, run("", name, "-P", hello, "e"), "Hello, e.\n")
		expect(t, run("", name, "nosuch.icn"), "icon: cannot open: nosuch.icn\n[exit status 1]")
		expect(t, run("", name, "-q"), "icon: unknown shorthand flag: 'q' in -q\n"+usageText+"[exit status 1]")
		expect(t, run("", name), usageText+"[exit status 1]")
	}
	files(t, dir)
}

func TestFailures(t *testing.T) {
	dir, run := icont(t)
	write(t, filepath.Join(dir, "bad.icn"), "procedure main(); )(; end\n")
	write(t, filepath.Join(dir, "bad.u1"), "an old file\n")
	expect(t, run("", "icont", "-s", "bad"),
		"File bad.icn; Line 1 # \")\": invalid procedure body\n[exit status 1]")
	files(t, dir, "bad.icn")

	write(t, filepath.Join(dir, "bad.icn"), "link nosuch\nprocedure main(); end\n")
	expect(t, run("", "icont", "-s", "bad"),
		"icont: cannot resolve reference to file 'nosuch.u1'\n[exit status 1]")
	write(t, filepath.Join(dir, "bad.icn"), "procedure write(); end\nprocedure main(); end\n")
	write(t, filepath.Join(dir, "worse.icn"), "procedure main(); end\n")
	expect(t, run("", "icont", "-s", "bad", "worse"),
		"worse.icn: \"main\": inconsistent redeclaration\n[exit status 1]")
	files(t, dir, "bad.icn", "worse.icn")

	expect(t, run("", "icont", "-s", "hello.c"), "icont: bad argument hello.c\n[exit status 1]")
	expect(t, run("", "icont"), usageText+"[exit status 1]")
	expect(t, run("", "icont", "-s", "nosuch"), "icont: cannot open nosuch.icn\n[exit status 1]")
}

// TestExecutable runs a program that icont wrote. That takes iconx, and a shell.
func TestExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable files are shell scripts")
	}
	dir, run := icont(t)
	iconx := filepath.Join(dir, "iconx")
	if out, err := exec.Command("go", "build", "-o", iconx, "../../cmd/iconx").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	expect(t, run("", "icont", "-s", "hello"), "")
	expect(t, output(t, exec.Command(filepath.Join(dir, "hello"), "a b"), ""), "Hello, a b.\n")

	// Now with a profile.
	expect(t, run("", "icont", "-s", "-p", "hello"), "")
	profile := filepath.Join(dir, "profile")
	cmd := exec.Command(filepath.Join(dir, "hello"))
	cmd.Env = append(os.Environ(), "ICONPROFILE="+profile)
	expect(t, output(t, cmd, ""), "[profiling to $ICONPROFILE = "+profile+"]\nHello, there.\n")
	b, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	b = regexp.MustCompile(`(?m)^ *\d+ +`).ReplaceAll(b, nil) // without the times
	expect(t, string(bytes.TrimSpace(b)), "1  hello.icn 1\n1  hello.icn 2\n1  hello.icn 3\n7  hello.icn 4\n1  hello.icn 5")
}
