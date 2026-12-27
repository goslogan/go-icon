package rt_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/goslogan/go-icon/internal/rt"
	"github.com/goslogan/go-icon/internal/ucode"
)

// TestPrograms runs each program in testdata and compares its output with
// that of the C implementation. See the README for how the files were made.
func TestPrograms(t *testing.T) {
	stds, err := filepath.Glob("testdata/*.std")
	if err != nil || len(stds) == 0 {
		t.Fatalf("no test programs found (%v)", err)
	}
	dir, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir()) // some programs write files
	for _, std := range stds {
		name := strings.TrimSuffix(filepath.Base(std), ".std")
		t.Run(name, func(t *testing.T) {
			if name == "shell" && runtime.GOOS == "windows" {
				t.Skip("needs a Unix shell")
			}
			want, err := os.ReadFile(filepath.Join(dir, name+".std"))
			if err != nil {
				t.Fatal(err)
			}
			stdin, err := os.ReadFile(filepath.Join(dir, name+".dat"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			got := runProgram(t, filepath.Join(dir, name), stdin, nil)
			if !bytes.Equal(got, want) {
				t.Errorf("output differs%s", firstDifference(got, want))
			}

			// Debugging mustn't change anything, even stopping at every line.
			d, stops := new(rt.Debugger), 0
			d.Stopped = func(rt.Reason) {
				stops++
				if stops < 1000 {
					for _, f := range d.Frames() {
						d.Variables(f)
					}
				}
				d.Step()
			}
			got = runProgram(t, filepath.Join(dir, name), stdin, d)
			if !bytes.Equal(got, want) {
				t.Errorf("output differs when debugging%s", firstDifference(got, want))
			}
			if stops == 0 {
				t.Error("the debugger didn't stop")
			}
		})
	}
}

func runProgram(t *testing.T, file string, stdin []byte, d *rt.Debugger) []byte {
	t.Helper()
	prog, err := ucode.Link([]string{file}, ucode.Options{IsBuiltin: rt.IsBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	in, err := rt.New(prog, rt.Config{
		Stdin:  io.Reader(bytes.NewReader(stdin)),
		Stdout: &out,
		Stderr: &out,
		Name:   filepath.Base(file),
		Debug:  d,
	})
	if err != nil {
		t.Fatal(err)
	}
	in.Run(nil)
	return out.Bytes()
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
