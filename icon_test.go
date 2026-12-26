package icon_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	icon "github.com/goslogan/go-icon"
	"github.com/goslogan/go-icon/internal/trans"
)

var ctx = context.Background()

func start(t *testing.T, c *icon.Compiler, cfg icon.Config, source string) *icon.Interp {
	t.Helper()
	if c == nil {
		c = new(icon.Compiler)
	}
	p, err := c.Compile("test.icn", source)
	if err != nil {
		t.Fatal(err)
	}
	in, err := p.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close() })
	return in
}

// call returns a description of the outcome of a call.
func call(in *icon.Interp, proc string, args ...any) string {
	v, ok, err := in.Call(ctx, proc, args...)
	switch {
	case err != nil:
		return "error: " + err.Error()
	case !ok:
		return "failed"
	}
	return v.String()
}

func generate(ctx context.Context, in *icon.Interp, proc string, args ...any) string {
	var out []string
	for v, err := range in.Generate(ctx, proc, args...) {
		if err != nil {
			out = append(out, err.Error())
		} else {
			out = append(out, v.String())
		}
		if len(out) == 20 {
			break
		}
	}
	return strings.Join(out, " ")
}

func check(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %s, want %s", what, got, want)
	}
}

func TestCall(t *testing.T) {
	in := start(t, nil, icon.Config{}, `
global count
record point(x, y)
procedure add(a, b)
   return a + b
end
procedure null()
   return
end
procedure nothing()
end
procedure local_(x)
   x := x || "!"
   return x
end
procedure bump()
   initial count := 0
   return count +:= 1
end
procedure elem(l)
   return l[2]
end
procedure many(a[])
   return *a
end
procedure scan(s)
   s ? { tab(2); return move(1) || &pos }
end
procedure subject()
   return &subject || &pos || &level
end
procedure viaCoexpr()
   local e
   e := create 1 to 3
   @e; @e
   return @e
end
`)
	for _, c := range []struct {
		want string
		proc string
		args []any
	}{
		{"5", "add", []any{2, 3}},
		{"5.5", "add", []any{"2", 3.5}},
		{"&null", "null", nil},
		{"failed", "nothing", nil},
		{`"a!"`, "local_", []any{"a"}},
		{"1", "bump", nil},
		{"2", "bump", nil},
		{"8", "elem", []any{[]int{7, 8}}},
		{"3", "many", []any{1, 2, 3}},
		{"0", "many", nil},
		{`"b3"`, "scan", []any{"abc"}},
		{`"11"`, "subject", nil},
		{"3", "viaCoexpr", nil},
		{"record point_1(2)", "point", []any{1}},
		{"3", "find", []any{"c", "abc"}},
		{"failed", "find", []any{"z", "abc"}},
		{"7", "+", []any{3, 4}},
		{`error: test.icn:5: run-time error 102: numeric expected; offending value: "x"`, "add", []any{"x", 1}},
		{`error: icon: run-time error 103: string expected; offending value: &null`, "reverse", nil},
		{`error: icon: no procedure "nope"`, "nope", nil},
		{`error: icon: argument 2 of add: icon: can't convert Go type bool to an Icon value`, "add", []any{1, true}},
		{"5", "add", []any{2, 3}}, // still usable
		{`"11"`, "subject", nil},
	} {
		check(t, fmt.Sprint(c.proc, c.args), call(in, c.proc, c.args...), c.want)
	}

	v, ok := in.Global("count")
	check(t, "count", v.String(), "2")
	if err := in.SetGlobal("count", 40); err != nil || !ok {
		t.Error(ok, err)
	}
	check(t, "bump", call(in, "bump"), "41")
	if _, ok := in.Global("none"); ok || in.SetGlobal("none", 1) == nil {
		t.Error("found a global that doesn't exist")
	}
}

func TestGenerate(t *testing.T) {
	in := start(t, nil, icon.Config{}, `
global seen
procedure upto_(n)
   suspend 1 to n
end
procedure words(s)
   local w
   s ? while tab(upto(&letters)) do {
      w := tab(many(&letters))
      suspend w
      }
end
procedure bad()
   suspend 1 | 2 | 1 / 0 | 3
end
procedure forever()
   suspend |1
end
procedure counted()
   every seen := seq() do suspend seen
end
procedure where()
   return image(&subject) || &pos || &level
end`)
	check(t, "upto_", generate(ctx, in, "upto_", 4), "1 2 3 4")
	check(t, "upto_", generate(ctx, in, "upto_", 0), "")
	check(t, "words", generate(ctx, in, "words", "to be, or not"), `"to" "be" "or" "not"`)
	check(t, "bad", generate(ctx, in, "bad"), "1 2 test.icn:14: run-time error 201: division by zero")
	check(t, "forever", generate(ctx, in, "forever"), strings.TrimSpace(strings.Repeat("1 ", 20)))
	check(t, "!", generate(ctx, in, "!", "abc"), `"a" "b" "c"`)

	// Results are made only when wanted, and calls can be interleaved.
	for v := range in.Generate(ctx, "counted") {
		if n, _ := v.Int(); n == 3 {
			break
		}
	}
	seen, _ := in.Global("seen")
	check(t, "seen", seen.String(), "3")
	var got []string
	for a := range in.Generate(ctx, "words", "a b c") {
		check(t, "where", call(in, "where"), `"\"\"11"`)
		for b := range in.Generate(ctx, "words", "x y") {
			got = append(got, a.String()+b.String())
		}
	}
	check(t, "interleaved", strings.Join(got, " "), `"a""x" "a""y" "b""x" "b""y" "c""x" "c""y"`)
}

func TestMain_(t *testing.T) {
	var out, errs bytes.Buffer
	in := start(t, nil, icon.Config{Stdin: strings.NewReader("one\ntwo\n"), Stdout: &out, Stderr: &errs}, `
procedure main(args)
   write(*args, args[1])
   while write(reverse(read()))
   if args[2] then stop("bye")
   if args[1] == "exit" then exit(7)
   if args[1] == "error" then sub([])
   @&main
end
procedure sub(x)
   return x + 1
end`)
	if err := in.Main(ctx, "a"); err != nil {
		t.Error(err)
	}
	check(t, "output", out.String(), "1a\neno\nowt\n")
	var exit *icon.ExitError
	if err := in.Main(ctx, "a", "b"); !errors.As(err, &exit) || exit.Code != 1 || errs.String() != "bye\n" {
		t.Error(err, errs.String())
	}
	if err := in.Main(ctx, "exit"); !errors.As(err, &exit) || exit.Code != 7 {
		t.Error(err)
	}
	var e *icon.Error
	if err := in.Main(ctx, "error"); !errors.As(err, &e) {
		t.Fatal(err)
	}
	if e.Number != 102 || e.Line != 11 || e.File != "test.icn" || !e.HasValue || e.Value.Type() != "list" {
		t.Errorf("%+v", e)
	}
	want := `main(list_4 = ["error"])
sub(list_5 = []) from line 7 in test.icn
{list_5 = [] + 1} from line 11 in test.icn
`
	check(t, "trace", e.Trace, want)
	check(t, "stderr", errs.String(), "bye\n")

	in = start(t, nil, icon.Config{}, "procedure p(); end")
	if err := in.Main(ctx); !errors.As(err, &e) || e.Number != 117 {
		t.Error(err)
	}
}

func TestCompile(t *testing.T) {
	_, err := icon.Compile("bad.icn", "procedure main()\n x := := 1\nend\nprocedure p()\n if\nend\n")
	var e *icon.SourceError
	if !errors.As(err, &e) || e.File != "bad.icn" || e.Line != 2 {
		t.Errorf("%v", err)
	}
	if n := strings.Count(err.Error(), "bad.icn:"); n != 2 {
		t.Errorf("%d errors: %v", n, err)
	}
	if _, err := icon.Compile("x", "link nosuchfile\nprocedure main(); end"); err == nil {
		t.Error("linked a file that doesn't exist")
	}
	if _, err := icon.Compile("x", "procedure p(); end\nprocedure p(); end"); err == nil {
		t.Error("allowed a procedure to be declared twice")
	}
	if _, err := (&icon.Compiler{Funcs: map[string]icon.Func{"a b": nil}}).Compile("x", ""); err == nil {
		t.Error("allowed a bad name")
	}

	dir := t.TempDir()
	write := func(name, s string) string {
		name = filepath.Join(dir, name)
		if err := os.WriteFile(name, []byte(s), 0o666); err != nil {
			t.Fatal(err)
		}
		return name
	}
	write("inc.icn", "$define N 42\n")
	a := write("a.icn", "$include \"inc.icn\"\nprocedure a(); return b() + N; end\n")
	b := write("b.icn", "procedure b(); return X; end\n$ifndef X\n$error no X\n$endif\n")
	p, err := (&icon.Compiler{Defines: []string{"X"}}).CompileFiles(a, b)
	if err != nil {
		t.Fatal(err)
	}
	in, err := p.New(icon.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	check(t, "a", call(in, "a"), "43")
	if _, err := new(icon.Compiler).CompileFiles(filepath.Join(dir, "none.icn")); !os.IsNotExist(err) {
		t.Error(err)
	}
}

// TestCompileAccess checks that programs can read only what is in the search path.
func TestCompileAccess(t *testing.T) {
	dir := t.TempDir()
	path := func(s string) string { return filepath.Join(dir, filepath.FromSlash(s)) }
	for _, d := range []string{"lib/sub", "src", "private"} {
		if err := os.MkdirAll(path(d), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	for f, s := range map[string]string{
		"lib/inc.icn":        "$define N 1\n",
		"lib/sub/deep.icn":   "$define N 2\n",
		"lib/leak.icn":       "$include \"" + filepath.ToSlash(path("private/secret.icn")) + "\"\n",
		"private/secret.icn": "$define N 3\n",
		"src/near.icn":       "$define N 4\n",
		"src/main.icn":       "$include \"near.icn\"\nlink u\nprocedure n(); return N + u(); end\n",
		"src/bad.icn":        "$include \"../private/secret.icn\"\nprocedure n(); return N; end\n",
	} {
		if err := os.WriteFile(path(f), []byte(s), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	// Ucode, in a place that is allowed and in one that isn't.
	for _, d := range []string{"lib/u", "private/p"} {
		var stderr bytes.Buffer
		name := filepath.Base(d)
		u, n := trans.Translate(name+".icn", strings.NewReader("procedure "+name+"(); return 10; end\n"),
			&trans.Options{Silent: true, Stderr: &stderr})
		if n > 0 {
			t.Fatal(stderr.String())
		}
		os.WriteFile(path(d+".u1"), u.U1, 0o666)
		os.WriteFile(path(d+".u2"), u.U2, 0o666)
	}
	links := os.Symlink(path("private/secret.icn"), path("lib/link.icn")) == nil
	if links {
		os.Symlink(path("private/p.u1"), path("lib/q.u1"))
		os.Symlink(path("private/p.u2"), path("lib/q.u2"))
		os.Symlink(path("lib"), path("alias"))
	}
	t.Chdir(path("private")) // which is not to be searched

	result := func(p *icon.Program, err error) string {
		if err != nil {
			return "error"
		}
		in, err := p.New(icon.Config{})
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		return call(in, "n")
	}
	lib := &icon.Compiler{Path: []string{path("lib"), path("missing")}}
	none := new(icon.Compiler)
	include := func(c *icon.Compiler, name, file string) string {
		return result(c.Compile(name, "$include \""+filepath.ToSlash(file)+"\"\nprocedure n(); return N; end\n"))
	}
	link := func(c *icon.Compiler, file, proc string) string {
		return result(c.Compile("x.icn", "link \""+filepath.ToSlash(file)+"\"\nprocedure n(); return "+proc+"(); end\n"))
	}
	secret := path("private/secret.icn")
	check(t, "include", include(lib, "x.icn", "inc.icn"), "1")
	check(t, "include by full name", include(lib, "x.icn", path("lib/sub/deep.icn")), "2")
	check(t, "include outside", include(lib, "x.icn", secret), "error")
	check(t, "include ..", include(lib, "x.icn", path("lib")+"/../private/secret.icn"), "error")
	check(t, "include indirectly", include(lib, "x.icn", "leak.icn"), "error")
	check(t, "include from the current directory", include(lib, "x.icn", "secret.icn"), "error")
	check(t, "include without a path", include(none, "x.icn", secret), "error")
	check(t, "include next to the name", include(none, secret, "secret.icn"), "error")
	check(t, "include with .", include(&icon.Compiler{Path: []string{"."}}, "x.icn", "secret.icn"), "3")
	check(t, "link", link(lib, "u", "u"), "10")
	check(t, "link by full name", link(lib, path("lib/u"), "u"), "10")
	check(t, "link outside", link(lib, path("private/p"), "p"), "error")
	check(t, "link from the current directory", link(lib, "p", "p"), "error")
	check(t, "link without a path", link(none, path("lib/u"), "u"), "error")
	if links {
		check(t, "include by a link", include(lib, "x.icn", "link.icn"), "error")
		check(t, "link by a link", link(lib, "q", "p"), "error")
		check(t, "path that is a link", include(&icon.Compiler{Path: []string{path("alias")}}, "x.icn", "inc.icn"), "1")
	}
	check(t, "files", result(lib.CompileFiles(path("src/main.icn"))), "14")
	check(t, "files outside", result(lib.CompileFiles(path("src/bad.icn"))), "error")

	// The message doesn't say whether the file exists.
	message := func(file string) string {
		_, err := lib.Compile("x.icn", "$include \""+filepath.ToSlash(path(file))+"\"\n")
		return strings.ReplaceAll(fmt.Sprint(err), file, "FILE")
	}
	check(t, "message", message("private/secret.icn"), message("private/nothing.icn"))
}

func TestValues(t *testing.T) {
	in := start(t, nil, icon.Config{}, `
record point(x, y)
procedure id(x); return x; end
procedure make(); local t; t := table(5); t["a"] := 1; return t; end
procedure change(x); x[1] := "new"; put(x, "more"); end
procedure cs(); return 'hello'; end
`)
	big1 := new(big.Int).Lsh(big.NewInt(1), 100)
	type celsius float32
	for _, c := range []struct {
		x         any
		typ, want string
	}{
		{nil, "null", "&null"},
		{int8(-3), "integer", "-3"},
		{uint64(1 << 63), "integer", "9223372036854775808"},
		{big1, "integer", "integer(~10^30)"},
		{celsius(1.5), "real", "1.5"},
		{"a\"b", "string", `"a\"b"`},
		{[]byte("xyz"), "string", `"xyz"`},
		{"é", "string", `"\xc3\xa9"`},
		{[]int(nil), "null", "&null"},
		{(*int)(nil), "null", "&null"},
		{icon.Real(2), "real", "2.0"},
	} {
		v, err := in.Value(c.x)
		if err != nil {
			t.Error(err)
			continue
		}
		check(t, "type", v.Type(), c.typ)
		check(t, "value", v.String(), c.want)
	}
	for _, x := range []any{true, struct{ A int }{1}, func() {}, new(int), []any{1, make(chan int)}} {
		if v, err := in.Value(x); err == nil {
			t.Errorf("converted %T to %v", x, v)
		}
	}
	loop := []any{nil}
	loop[0] = loop
	if _, err := in.Value(loop); err == nil {
		t.Error("converted an endless value")
	}

	l, err := in.Value([]any{1, "two", []float64{3}})
	if err != nil {
		t.Fatal(err)
	}
	call(in, "change", l)
	if x, ok := l.Index(1); !ok || x.String() != `"new"` || l.Len() != 4 {
		t.Error("the list wasn't changed", x)
	}
	if x, ok := l.Index(-1); !ok || x.String() != `"more"` {
		t.Error(x)
	}
	if _, ok := l.Index(5); ok {
		t.Error("found element 5 of 4")
	}
	if l.SetIndex(2, 2.5) != nil || l.SetIndex(9, 1) == nil {
		t.Error("SetIndex is wrong")
	}
	var got []string
	for k, x := range l.All() {
		got = append(got, k.String()+x.String())
	}
	check(t, "list", strings.Join(got, " "), `1"new" 22.5 3list_1(1) 4"more"`)

	tab, _, _ := in.Call(ctx, "make")
	if x, ok := tab.Index("a"); !ok || x.String() != "1" {
		t.Error(x, ok)
	}
	if x, ok := tab.Index("b"); ok || x.String() != "5" {
		t.Error(x, ok)
	}
	tab.SetIndex(3, "three")
	if x, ok := tab.Index(3); !ok || x.String() != `"three"` || tab.Len() != 2 {
		t.Error(x, ok)
	}

	m, _ := in.Value(map[string]int{"x": 1, "y": 2})
	check(t, "map", call(in, "[]", m, "y"), "2")
	s, _ := in.Value(map[int]struct{}{4: {}, 5: {}})
	check(t, "member", call(in, "member", s, 4), "4")
	check(t, "member", call(in, "member", s, 6), "failed")
	if _, ok := s.Index(5); !ok || s.Type() != "set" {
		t.Error("not a set")
	}

	p, err := in.NewRecord("point", 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetIndex("y", 4); err != nil {
		t.Error(err)
	}
	got = nil
	for k, x := range p.All() {
		got = append(got, k.String()+x.String())
	}
	check(t, "record", p.Type()+strings.Join(got, " "), `point"x"3 "y"4`)
	if _, err := in.NewRecord("point", 1, 2, 3); err == nil {
		t.Error("too many fields")
	}
	if _, err := in.NewRecord("id"); err == nil {
		t.Error("a procedure isn't a record")
	}

	if n, ok := icon.Text(" 12 ").Int(); !ok || n != 12 {
		t.Error(n, ok)
	}
	if _, ok := icon.Text("x").Int(); ok {
		t.Error("x is an integer")
	}
	if b, ok := icon.BigInt(big1).BigInt(); !ok || b.Cmp(big1) != 0 {
		t.Error(b, ok)
	}
	if s, ok := icon.Int(5).Text(); !ok || s != "5" {
		t.Error(s, ok)
	}
	if v, _, _ := in.Call(ctx, "cs"); v.Len() != 4 {
		t.Error("wrong size of cset")
	}
	if !(icon.Value{}).IsNull() || (icon.Value{}).Len() != 0 {
		t.Error("the zero Value isn't null")
	}
}

func TestFuncs(t *testing.T) {
	sentinel := errors.New("disk on fire")
	c := &icon.Compiler{
		Funcs: map[string]icon.Func{
			"upper": func(_ *icon.Call, a []icon.Value) (icon.Value, error) {
				s, ok := a[0].Text()
				if !ok {
					return icon.Value{}, errors.New("upper: string expected")
				}
				return icon.Text(strings.ToUpper(s)), nil
			},
			"count": func(_ *icon.Call, a []icon.Value) (icon.Value, error) { return icon.Int(int64(len(a))), nil },
			"nope":  func(*icon.Call, []icon.Value) (icon.Value, error) { return icon.Value{}, icon.ErrFail },
			"fire":  func(*icon.Call, []icon.Value) (icon.Value, error) { return icon.Value{}, sentinel },
			"quit": func(*icon.Call, []icon.Value) (icon.Value, error) {
				return icon.Value{}, &icon.ExitError{Code: 3}
			},
			// back calls the Icon procedure named by its first argument.
			"back": func(c *icon.Call, a []icon.Value) (icon.Value, error) {
				name, _ := a[0].Text()
				args := make([]any, len(a)-1)
				for i := range args {
					args[i] = a[i+1]
				}
				v, ok, err := c.Interp().Call(c.Context(), name, args...)
				if err == nil && !ok {
					err = icon.ErrFail
				}
				return v, err
			},
			// try fails if the procedure has an error.
			"try": func(c *icon.Call, a []icon.Value) (icon.Value, error) {
				name, _ := a[0].Text()
				v, ok, err := c.Interp().Call(c.Context(), name)
				if err != nil || !ok {
					err = icon.ErrFail
				}
				return v, err
			},
			"panics": func(*icon.Call, []icon.Value) (icon.Value, error) { panic("oh no") },
			// It replaces the built-in one.
			"reverse": func(*icon.Call, []icon.Value) (icon.Value, error) { return icon.Text("esrever"), nil },
		},
		GenFuncs: map[string]icon.GenFunc{
			"squares": func(_ *icon.Call, a []icon.Value) (func() (icon.Value, error), error) {
				n, i := int64(1<<62), int64(0)
				if len(a) > 0 {
					n, _ = a[0].Int()
				}
				return func() (icon.Value, error) {
					if i++; i > n {
						return icon.Value{}, icon.ErrFail
					}
					return icon.Int(i * i), nil
				}, nil
			},
		},
	}
	in := start(t, c, icon.Config{MaxDepth: 1000}, `
global G
procedure t1(); return upper("abc") || count() || count(1, 2, &null); end
procedure t2(); return nope() | "alternative"; end
procedure t3(); fire(); end
procedure t4(); &error := 1; fire(); return &errornumber || &errortext; end
procedure t5(); suspend squares(4); end
procedure t6(); suspend (squares() > 50) \ 2; end
procedure t7(); return back("t1"); end
procedure t8(); return back("inner", [1]) | "none"; end
procedure inner(x); return x + 1; end
procedure t9(); quit(); end
procedure t10(); back("t9"); end
procedure fact(n); return if n = 0 then 1 else n * back("fact", n - 1); end
procedure t11(); return reverse("x"); end
procedure t12(); return "upper"("q") || image(upper) || proc("count")(5); end
procedure t13(); suspend back("t2" | "nope" | "t11"); end
procedure deep(n); return back("deep", n + 1); end
procedure t14(); G := &current; return back("t15"); end
procedure t15(); @G; end
procedure t16()
   local e
   e := create back("t17")
   G := e
   return @e
end
procedure t17(); return @G; end
procedure t18(); G := create { G := &main; back("t15"); 1 }; return @G; end
procedure scan1(); "outer" ? { tab(3); return back("scan2") || &subject || &pos; }; end
procedure scan2(); "in" ? { move(1); return &subject || &pos; }; end
procedure t19(); "outer" ? { tab(3); try("scan3"); return &subject || &pos; }; end
procedure scan3(); "in" ? { move(1); [] + 1; }; end
`)
	for _, c := range []struct{ proc, want string }{
		{"t1", `"ABC03"`},
		{"t2", `"alternative"`},
		{"t3", "error: test.icn:5: run-time error 217: disk on fire"},
		{"t4", `"217disk on fire"`},
		{"t7", `"ABC03"`},
		{"t9", "error: icon: exit status 3"},
		{"t10", "error: icon: exit status 3"},
		{"t11", `"esrever"`},
		{"t12", `"Qfunction upper1"`},
		{"scan1", `"in2outer3"`},
		{"t19", `"outer3"`},
	} {
		check(t, c.proc, call(in, c.proc), c.want)
	}
	check(t, "t5", generate(ctx, in, "t5"), "1 4 9 16")
	check(t, "t6", generate(ctx, in, "t6"), "50 50")
	check(t, "t13", generate(ctx, in, "t13"), `"alternative" "esrever"`)
	check(t, "fact", call(in, "fact", 25), "15511210043330985984000000")

	_, _, err := in.Call(ctx, "t3")
	if !errors.Is(err, sentinel) {
		t.Error("lost the cause:", err)
	}
	// The error from the innermost call can be found in the outer ones.
	_, _, err = in.Call(ctx, "t8")
	var e *icon.Error
	if !errors.As(err, &e) || e.Number != 217 || e.Line != 10 || !errors.As(e.Unwrap(), &e) || e.Number != 102 {
		t.Error(err)
	}
	if _, _, err = in.Call(ctx, "deep", 1); err == nil || !strings.Contains(err.Error(), "stack overflow") {
		t.Error(err)
	}

	// Co-expressions that are in the middle of calling Go can't be activated.
	for _, p := range []string{"t14", "t16", "t18"} {
		if got := call(in, p); !strings.Contains(got, "waiting for a Go function") {
			t.Errorf("%s: %s", p, got)
		}
	}
	check(t, "t1", call(in, "t1"), `"ABC03"`)

	func() {
		defer func() {
			if r := recover(); r != "oh no" {
				t.Error("recovered", r)
			}
		}()
		call(in, "panics")
	}()
	check(t, "scan1", call(in, "scan1"), `"in2outer3"`)
}

// TestCoexprBetweenCalls uses co-expressions that outlive the call that they
// were made in.
func TestCoexprBetweenCalls(t *testing.T) {
	in := start(t, nil, icon.Config{}, `
global e, f, self
procedure make(); e := create 1 to 3; end
procedure next_(); return @e; end
procedure hold(); self := &current; suspend 1 to 3; end
procedure poke(); return @self; end
procedure broken(); e := create { [] + 1; 5 }; return @e; end
`)
	call(in, "make")
	check(t, "next", call(in, "next_"), "1")
	check(t, "next", call(in, "next_"), "2")
	check(t, "next", generate(ctx, in, "next_"), "3")
	check(t, "next", call(in, "next_"), "failed")
	n := 0
	for range in.Generate(ctx, "hold") {
		n++
		if got := call(in, "poke"); !strings.Contains(got, "218") {
			t.Error(got)
		}
	}
	if n != 3 {
		t.Error(n, "results")
	}
	// One that had an error can't go on from there.
	if got := call(in, "broken"); !strings.Contains(got, "102") {
		t.Error(got)
	}
	if got := call(in, "next_"); !strings.Contains(got, "218") {
		t.Error(got)
	}
	call(in, "make")
	check(t, "next", call(in, "next_"), "1")
}

func TestCancel(t *testing.T) {
	wait := make(chan struct{})
	c := &icon.Compiler{Funcs: map[string]icon.Func{
		"block": func(c *icon.Call, _ []icon.Value) (icon.Value, error) {
			<-c.Context().Done()
			return icon.Value{}, c.Context().Err()
		},
	}}
	close(wait)
	in := start(t, c, icon.Config{Access: icon.Access{Commands: icon.Shell}}, `
global x
procedure loop1(); repeat x := 1; end
procedure loop2(); while 1 do x := 1; end
procedure loop3(); local i; i := 0; until i < 0 do i +:= 1; end
procedure loop4(); every seq(); end
procedure loop5(); every |1; end
procedure loop6(); repeat 1 < 0; end
procedure loop7(); repeat { if x := 1 < 0 then x := 2; next }; end
procedure loop8(); repeat p(); end
procedure loop9(); &error := -1; repeat 1 + []; end
procedure p(); end
procedure fib(n); return if n < 2 then n else fib(n - 1) + fib(n - 2); end
procedure loop10(); fib(100); end
procedure loop11(); local e; e := create |1; while @e; end
procedure wait1(); delay(100000); end
procedure wait2(); block(); end
procedure wait3(); system("exec sleep 100"); end
procedure wait4(); system("sleep 5; true"); end
procedure wait5(); system("ping -n 6 127.0.0.1"); end
procedure fine(); return 1; end
`)
	procs := []string{"wait1", "wait2"}
	for i := 1; i <= 11; i++ {
		procs = append(procs, fmt.Sprint("loop", i))
	}
	if runtime.GOOS == "windows" {
		procs = append(procs, "wait5")
	} else {
		procs = append(procs, "wait3", "wait4")
	}
	for _, p := range procs {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		start := time.Now()
		_, _, err := in.Call(ctx, p)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
			t.Errorf("%s: %v after %v", p, err, time.Since(start))
		}
		check(t, "after "+p, call(in, "fine"), "1")
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := in.Call(done, "fine"); err != context.Canceled {
		t.Error(err)
	}
}

func TestAccess(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := func(s string) string { return filepath.Join(dir, filepath.FromSlash(s)) }
	for _, d := range []string{"data/secret", "out", "ro", "hidden", "drop", "outside"} {
		if err := os.MkdirAll(path(d), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"data/f", "data/g", "data/secret/s", "out/old", "ro/r", "hidden/h", "outside/o"} {
		if err := os.WriteFile(path(f), []byte(f+"\n"), 0o666); err != nil {
			t.Fatal(err)
		}
	}
	links := os.Symlink(path("outside/o"), path("data/link")) == nil
	if links {
		os.Symlink(path("data/secret"), path("data/slink"))
		os.Symlink(path("outside/new"), path("out/dangling"))
		os.Symlink(path("outside"), path("out/dlink"))
	}
	var denied []string
	in := start(t, nil, icon.Config{
		Dir: path("data"),
		Access: icon.Access{
			Files: []icon.Dir{
				{Path: path("data"), Allow: icon.Read | icon.List | icon.Write | icon.Create | icon.Remove},
				{Path: path("data/secret")},
				{Path: path("out"), Allow: icon.Create | icon.Read},
				{Path: path("ro"), Allow: icon.Read},
				{Path: path("hidden"), Allow: icon.Remove},
				{Path: path("drop"), Allow: icon.Write},
			},
			Env: func(name string) (string, bool) { return "v" + name, name == "A" },
			Commands: func(c string) (*exec.Cmd, error) {
				if c != "ok" {
					return nil, errors.New("no")
				}
				return exec.Command(os.Args[0], "-test.run=^$"), nil
			},
			Denied: func(op, target string) {
				denied = append(denied, op+" "+strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(target, dir)), "/"))
			},
		},
	}, `
procedure get(name, mode)
   local f, s
   f := open(name, mode) | fail
   s := read(f) | "empty"
   close(f)
   return s
end
procedure put_(name, mode)
   local f
   f := open(name, mode) | fail
   write(f, "x")
   close(f)
   return "ok"
end
procedure ls(name); local f, s; f := open(name) | fail; s := ""; while s ||:= read(f) || " "; return s; end
`)
	type test struct {
		want string
		op   string
		args []any
		deny string // what Denied should be told
	}
	tests := []test{
		{`"data/f"`, "get", []any{path("data/f")}, ""},
		{`"data/f"`, "get", []any{"f"}, ""},
		{`"data/f"`, "get", []any{"../data/./f"}, ""},
		{"failed", "get", []any{"none"}, ""},
		{"failed", "get", []any{"secret/s"}, "open secret/s"},
		{"failed", "get", []any{"../outside/o"}, "open ../outside/o"},
		{"failed", "get", []any{path("outside/o")}, "open outside/o"},
		{"failed", "ls", []any{"secret"}, "open secret"},
		{"failed", "ls", []any{path("ro")}, "open ro"},
		{`"ro/r"`, "get", []any{path("ro/r")}, ""},
		{"failed", "put_", []any{path("ro/r"), "w"}, "open ro/r"},
		{"failed", "put_", []any{path("ro/r"), "a"}, "open ro/r"},
		{"failed", "put_", []any{path("ro/r"), "b"}, "open ro/r"},
		{"failed", "put_", []any{path("ro/n"), "w"}, "open ro/n"},
		{`"ok"`, "put_", []any{path("out/new"), "w"}, ""},
		{"failed", "put_", []any{path("out/new"), "w"}, "open out/new"},
		{"failed", "put_", []any{path("out/old"), "a"}, "open out/old"},
		{"failed", "put_", []any{path("drop/n"), "w"}, "open drop/n"},
		{"failed", "remove", []any{path("out/old")}, "remove out/old"},
		{"failed", "remove", []any{path("data/secret")}, "remove data/secret"},
		{"failed", "remove", []any{path("data")}, "remove data"},
		{"failed", "rename", []any{path("data/secret"), path("data/public")}, "rename data/secret"},
		{"failed", "rename", []any{path("hidden/h"), path("data/h")}, "rename hidden/h"},
		{"failed", "rename", []any{"g", path("out/old")}, "rename out/old"},
		{"failed", "rename", []any{"g", path("ro/g")}, "rename ro/g"},
		{"failed", "rename", []any{path("ro/r"), "r"}, "rename ro/r"},
		{"&null", "rename", []any{"g", path("out/g")}, ""},
		{`"data/g"`, "get", []any{path("out/g")}, ""},
		{"&null", "rename", []any{"f", "f2"}, ""},
		{"&null", "remove", []any{"f2"}, ""},
		{`"vA"`, "getenv", []any{"A"}, ""},
		{"failed", "getenv", []any{"HOME"}, ""},
		{"failed", "system", []any{"rm -rf x"}, "system rm -rf x"},
		{"failed", "open", []any{"ls", "p"}, "system ls"},
		{"0", "system", []any{"ok"}, ""},
		{"failed", "chdir", []any{path("outside")}, "chdir outside"},
		{"failed", "chdir", []any{path("data/secret")}, "chdir data/secret"},
		{"&null", "chdir", []any{"../ro"}, ""},
		{`"ro/r"`, "get", []any{"r"}, ""},
		{"&null", "chdir", []any{path("data")}, ""},
	}
	if links {
		tests = append([]test{
			{"failed", "get", []any{"link"}, "open link"},
			{"failed", "put_", []any{"link", "w"}, "open link"},
			{"failed", "get", []any{"slink/s"}, "open slink/s"},
			{"failed", "ls", []any{"slink"}, "open slink"},
			{"failed", "put_", []any{path("out/dangling"), "w"}, "open out/dangling"},
			{"failed", "put_", []any{path("out/dlink/n"), "w"}, "open out/dlink/n"},
		}, append(tests, test{"&null", "remove", []any{"link"}, ""})...)
	}
	wd, _ := os.Getwd()
	for _, c := range tests {
		denied = nil
		what := fmt.Sprint(c.op, c.args)
		check(t, what, call(in, c.op, c.args...), c.want)
		check(t, what+" denied", strings.Join(denied, "; "), c.deny)
	}
	if now, _ := os.Getwd(); now != wd {
		t.Error("the directory of the process changed")
	}
	for f, want := range map[string]string{"outside/o": "outside/o\n", "data/secret/s": "data/secret/s\n", "ro/r": "ro/r\n", "out/old": "out/old\n"} {
		if b, _ := os.ReadFile(path(f)); string(b) != want {
			t.Errorf("%s was changed to %q", f, b)
		}
	}
	if _, err := os.Stat(path("outside/new")); err == nil {
		t.Error("made a file outside")
	}

	// By default nothing is allowed.
	in = start(t, nil, icon.Config{}, "")
	t.Setenv("ICONTEST", "x")
	for _, a := range [][]any{{"open", path("ro/r")}, {"open", path("n"), "w"}, {"remove", path("ro/r")},
		{"rename", path("ro/r"), path("ro/x")}, {"chdir", "/"}, {"getenv", "ICONTEST"}, {"system", "true"}, {"open", "true", "p"}} {
		check(t, fmt.Sprint(a), call(in, a[0].(string), a[1:]...), "failed")
	}

	p, _ := icon.Compile("x", "")
	if _, err := p.New(icon.Config{Access: icon.Access{Files: []icon.Dir{{Path: path("nowhere")}}}}); err == nil {
		t.Error("gave access to a directory that doesn't exist")
	}
}

func TestShell(t *testing.T) {
	system, pipe := "echo hello; pwd", "echo a; echo b"
	if runtime.GOOS == "windows" {
		system, pipe = `echo "hello"&cd`, "echo a&echo b"
	}
	var out bytes.Buffer
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	in := start(t, nil, icon.Config{Stdout: &out, Dir: dir, Access: icon.Access{Commands: icon.Shell, Env: icon.EnvOnly("HOME")}}, `
procedure main(a)
   system(a[1])
   every write("got ", !open(a[2], "p"))
end`)
	c, cancel := context.WithCancel(ctx) // commands run differently if it can be cancelled
	defer cancel()
	for _, c := range []context.Context{ctx, c} {
		out.Reset()
		if err := in.Main(c, system, pipe); err != nil {
			t.Error(err)
		}
		got := strings.NewReplacer("\r", "", "\"", "").Replace(out.String())
		check(t, "output", got, "hello\n"+dir+"\ngot a\ngot b\n")
	}
}

// TestConcurrent runs many instances of one program at once.
func TestConcurrent(t *testing.T) {
	p, err := (&icon.Compiler{Funcs: map[string]icon.Func{
		"twice": func(_ *icon.Call, a []icon.Value) (icon.Value, error) {
			n, _ := a[0].Int()
			return icon.Int(2 * n), nil
		},
	}}).Compile("c.icn", `
global total
procedure run(n)
   local t, i
   total := 0; t := table(0)
   every i := 1 to n do { t[i % 7] +:= twice(i); total +:= *(&lcase ++ string(i)) - 26 }
   every total +:= !t
   return total || map("ABC") || image(&ascii)
end`)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	got := make([]string, 16)
	for i := range got {
		wg.Go(func() {
			in, err := p.New(icon.Config{Stdout: io.Discard})
			if err != nil {
				t.Error(err)
				return
			}
			defer in.Close()
			c, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			v, _, err := in.Call(c, "run", 2000)
			got[i] = fmt.Sprint(v, err)
		})
	}
	wg.Wait()
	if len(slices.Compact(got)) != 1 || !strings.Contains(got[0], "abc") {
		t.Error(got)
	}
}

func Example() {
	prog, err := icon.Compile("words.icn", `
procedure words(s)
   local w
   s ? while tab(upto(&letters)) do {
      w := tab(many(&letters))
      suspend w
      }
end`)
	if err != nil {
		panic(err)
	}
	in, err := prog.New(icon.Config{})
	if err != nil {
		panic(err)
	}
	defer in.Close()
	for v, err := range in.Generate(context.Background(), "words", "to be or not") {
		if err != nil {
			panic(err)
		}
		fmt.Println(v.Text())
	}
	// Output:
	// to true
	// be true
	// or true
	// not true
}
