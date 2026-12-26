package trans

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUcode translates the programs that package rt runs and compares the ucode
// with that of the C translator.
func TestUcode(t *testing.T) {
	const dir = "../rt/testdata"
	files, err := filepath.Glob(dir + "/*.icn")
	if err != nil || len(files) == 0 {
		t.Fatalf("no programs found (%v)", err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".icn")
		t.Run(name, func(t *testing.T) {
			src, err := os.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			var msgs bytes.Buffer
			u, n := Translate(name+".icn", src, &Options{
				Path: []string{dir}, Defines: DefaultDefines, Silent: true, Stderr: &msgs,
			})
			if n != 0 {
				t.Fatalf("%d errors:\n%s", n, &msgs)
			}
			for ext, got := range map[string][]byte{".u1": u.U1, ".u2": u.U2} {
				want, err := os.ReadFile(filepath.Join(dir, name+ext))
				if err != nil {
					t.Fatal(err)
				}
				compare(t, name+ext, got, want)
			}
		})
	}
}

func compare(t *testing.T, name string, got, want []byte) {
	t.Helper()
	g, w := bytes.Split(got, []byte("\n")), bytes.Split(want, []byte("\n"))
	for i := range max(len(g), len(w)) {
		switch {
		case i >= len(g):
			t.Errorf("%s: ends at line %d; want %q", name, i+1, w[i])
		case i >= len(w):
			t.Errorf("%s:%d: got %q; want the end", name, i+1, g[i])
		case !bytes.Equal(g[i], w[i]):
			t.Errorf("%s:%d: got %q; want %q", name, i+1, g[i], w[i])
		default:
			continue
		}
		return
	}
}

// TestErrors checks the messages for incorrect programs, and for a few correct
// ones. A program that ends with a backslash has no newline there.
func TestErrors(t *testing.T) {
	b, err := os.ReadFile("testdata/errors.txt")
	if err != nil {
		t.Fatal(err)
	}
	for i, test := range strings.Split(string(b), "=== program\n")[1:] {
		src, want, ok := strings.Cut(test, "=== messages\n")
		if !ok {
			t.Fatalf("test %d has no messages", i)
		}
		src = strings.TrimSuffix(src, "\\\n")
		var msgs bytes.Buffer
		_, n := Translate("t.icn", strings.NewReader(src), &Options{Stderr: &msgs})
		switch n {
		case 0:
			msgs.WriteString("No errors\n")
		case 1:
			msgs.WriteString("1 error\n")
		default:
			fmt.Fprintf(&msgs, "%d errors\n", n)
		}
		if got := msgs.String(); got != want {
			t.Errorf("wrong messages for this program:\n%s\ngot:\n%s\nwant:\n%s", src, got, want)
		}
	}
}

// TestPreprocess is Icon's own test of the preprocessor.
func TestPreprocess(t *testing.T) {
	t.Chdir("testdata")
	want, err := os.ReadFile("tpp.ok")
	if err != nil {
		t.Fatal(err)
	}
	var out, msgs bytes.Buffer
	errors := 0
	open := func(name string) (io.ReadCloser, error) {
		if name == "/dev/null" { // not everywhere
			return io.NopCloser(strings.NewReader("")), nil
		}
		return os.Open(name)
	}
	for _, name := range []string{"tpp.icn", "tpp9.icn"} {
		src, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		fmt.Fprintf(&msgs, "%s:\n", name)
		n, err := Preprocess(&out, name, src, &Options{Defines: DefaultDefines, Stderr: &msgs, Open: open})
		if err != nil {
			t.Fatal(err)
		}
		errors += n
	}
	fmt.Fprintf(&msgs, "%d errors\n", errors)
	compare(t, "output", append(msgs.Bytes(), out.Bytes()...), want)
}
