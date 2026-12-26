package icon_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	icon "github.com/goslogan/go-icon"
)

// TestPrograms runs the interpreter's test programs by way of this package. The
// output should be what the C implementation produces, up to any error.
func TestPrograms(t *testing.T) {
	const dir = "internal/rt/testdata"
	stds, err := filepath.Glob(dir + "/*.std")
	if err != nil || len(stds) == 0 {
		t.Fatalf("no test programs found (%v)", err)
	}
	for _, std := range stds {
		name := strings.TrimSuffix(filepath.Base(std), ".std")
		t.Run(name, func(t *testing.T) {
			if name == "shell" && runtime.GOOS == "windows" {
				t.Skip("needs a Unix shell")
			}
			src, err := os.ReadFile(filepath.Join(dir, name+".icn"))
			if err != nil {
				t.Skip(err)
			}
			want, err := os.ReadFile(std)
			if err != nil {
				t.Fatal(err)
			}
			stdin, _ := os.ReadFile(filepath.Join(dir, name+".dat"))
			p, err := (&icon.Compiler{Path: []string{dir}}).Compile(name+".icn", string(src))
			if err != nil {
				t.Fatal(err)
			}
			tmp := t.TempDir()
			const all = icon.Read | icon.List | icon.Write | icon.Create | icon.Remove
			var out bytes.Buffer
			in, err := p.New(icon.Config{
				Stdin:  bytes.NewReader(stdin),
				Stdout: &out,
				Stderr: &out,
				Dir:    tmp,
				Access: icon.Access{
					Files:    []icon.Dir{{Path: tmp, Allow: all}},
					Env:      os.LookupEnv,
					Commands: func(c string) (*exec.Cmd, error) { return icon.Shell(c) },
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			err = in.Main(ctx)
			in.Close()
			var e *icon.Error
			if errors.As(err, &e) {
				fmt.Fprintf(&out, "\nRun-time error %d\nFile %s; Line %d\n%s\n", e.Number, e.File, e.Line, e.Message)
				if i := bytes.LastIndex(want, []byte("Traceback:\n")); i < 0 || !strings.HasPrefix(string(want[i:]), "Traceback:\n"+e.Trace) {
					t.Errorf("wrong traceback:\n%s", e.Trace)
				}
				want = want[:min(len(want), out.Len())]
			}
			if !bytes.Equal(out.Bytes(), want) {
				g, w := strings.Split(out.String(), "\n"), strings.Split(string(want), "\n")
				for i := range min(len(g), len(w)) {
					if g[i] != w[i] {
						t.Fatalf("line %d:\n got: %s\nwant: %s", i+1, g[i], w[i])
					}
				}
				t.Errorf("got %d lines, want %d", len(g), len(w))
			}
		})
	}
}

func benchmark(b *testing.B, source string, f func(in *icon.Interp)) {
	c := &icon.Compiler{Funcs: map[string]icon.Func{
		"id": func(_ *icon.Call, a []icon.Value) (icon.Value, error) { return a[0], nil },
	}}
	p, err := c.Compile("bench.icn", source)
	if err != nil {
		b.Fatal(err)
	}
	in, err := p.New(icon.Config{})
	if err != nil {
		b.Fatal(err)
	}
	defer in.Close()
	b.ReportAllocs()
	f(in)
}

func BenchmarkCall(b *testing.B) {
	benchmark(b, "procedure add(a, b); return a + b; end", func(in *icon.Interp) {
		for b.Loop() {
			in.Call(ctx, "add", 1, 2)
		}
	})
}

func BenchmarkGenerate(b *testing.B) {
	benchmark(b, "procedure gen(); suspend |1; end", func(in *icon.Interp) {
		n := 0
		for range in.Generate(ctx, "gen") {
			if n++; n > b.N {
				break
			}
		}
	})
}

func BenchmarkFunc(b *testing.B) {
	benchmark(b, "procedure p(n); every id(1 to n); end", func(in *icon.Interp) { in.Call(ctx, "p", b.N) })
}

func BenchmarkLoop(b *testing.B) {
	benchmark(b, "procedure p(n); local i; i := 0; while i < n do i +:= 1; end", func(in *icon.Interp) { in.Call(ctx, "p", b.N) })
}
