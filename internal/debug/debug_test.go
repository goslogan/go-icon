package debug

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goslogan/go-icon/internal/rt"
	"github.com/goslogan/go-icon/internal/trans"
	"github.com/goslogan/go-icon/internal/ucode"
)

func compile(t *testing.T, name, source string) *ucode.Program {
	t.Helper()
	u, n := trans.Translate(name, strings.NewReader(source), &trans.Options{
		Defines: trans.DefaultDefines, Silent: true, Stderr: os.Stderr,
	})
	if n > 0 {
		t.Fatal("translation errors")
	}
	prog, err := ucode.Link([]string{"\x00p"}, ucode.Options{
		IsBuiltin: rt.IsBuiltin,
		Files:     map[string][]byte{"\x00p.u1": u.U1, "\x00p.u2": u.U2},
	})
	if err != nil {
		t.Fatal(err)
	}
	return prog
}

// session runs a program in the debugger, and returns what both write. Each
// command appears after the prompt, as it would on a terminal.
func session(t *testing.T, source, commands string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p.icn"), []byte(source), 0o666); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	s := New(&echo{strings.NewReader(commands), &out}, &out, []string{dir})
	in, err := rt.New(compile(t, "p.icn", source), rt.Config{
		Stdin: strings.NewReader("input\n"), Stdout: &out, Stderr: &out, Name: "p", Debug: s.Debugger,
	})
	if err != nil {
		t.Fatal(err)
	}
	in.Run([]string{"arg"})
	return out.String()
}

type echo struct {
	r   *strings.Reader
	out *bytes.Buffer
}

func (e *echo) Read(b []byte) (int, error) {
	n, err := e.r.Read(b)
	e.out.Write(b[:n])
	return n, err
}

func expect(t *testing.T, got, want string) {
	t.Helper()
	want = strings.TrimPrefix(want, "\n")
	if got != want {
		g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
		for i := range g {
			if i >= len(w) || g[i] != w[i] {
				t.Errorf("line %d is %q\nall of it:\n%s", i+1, g[i], got)
				return
			}
		}
		t.Errorf("it ends too soon:\n%s", got)
	}
}

const program = `record point(x, y)
global total
procedure main(args)
   local i, p
   p := point(1, "two")
   every i := 1 to 3 do
      total := add(i)
   while i > 1 do i -:= 1
   write(read())
   gen(2)
   write(p + 1)
end
procedure add(n)
   static sum
   initial sum := 10
   sum +:= n
   return sum
end
procedure gen(n)
   local c
   c := create add(1 to n)
   while write(@c)
end
`

func TestStepping(t *testing.T) {
	expect(t, session(t, program, "n\nn\n\ns\ns\ns\ns\nn\nn\ns\no\no\nc\n"), `
main(args = list_1(1) ["arg"]) at p.icn:3
3	procedure main(args)
(icon) n
5	   p := point(1, "two")
(icon) n
6	   every i := 1 to 3 do
(icon) 
7	      total := add(i)
(icon) s
add(n = 1) at p.icn:13
13	procedure add(n)
(icon) s
15	   initial sum := 10
(icon) s
16	   sum +:= n
(icon) s
17	   return sum
(icon) n
main(args = list_1(1) ["arg"]) at p.icn:6
6	   every i := 1 to 3 do
(icon) n
7	      total := add(i)
(icon) s
add(n = 2) at p.icn:13
13	procedure add(n)
(icon) o
main(args = list_1(1) ["arg"]) at p.icn:7
7	      total := add(i)
(icon) o
input
17
19

Run-time error 102
File p.icn; Line 11
numeric expected
offending value: record point_1(1,"two")
Traceback:
main(list_1 = ["arg"])
{record point_1(1,"two") + 1} from line 11 in p.icn
The program can't go on, but you can look at it. It is in main(args = list_1(1) ["arg"]) at p.icn:11
11	   write(p + 1)
(icon) c
The program can't go on after an error. Type quit to end it.
(icon) 
`)
}

func TestBreakpoints(t *testing.T) {
	expect(t, session(t, program, `b add if n = 2
b p:8 if i < 3
b p.icn:14
b 99
b nosuch
b 5 or 6
b other.icn:3
b 5 if )
b
c
w
u
p i
do
c
d 2
d 7
c
d
b gen
q
`), `
main(args = list_1(1) ["arg"]) at p.icn:3
3	procedure main(args)
(icon) b add if n = 2
Breakpoint 1 at p.icn:13 if n = 2
(icon) b p:8 if i < 3
Breakpoint 2 at p.icn:8 if i < 3
(icon) b p.icn:14
Breakpoint 3 at p.icn:15
(icon) b 99
There is no code at or after line 99 of p.icn.
(icon) b nosuch
There is no procedure or line "nosuch".
(icon) b 5 or 6
After the place, there can only be "if" and an expression.
(icon) b other.icn:3
The program has no source file "other.icn".
(icon) b 5 if )
That isn't an Icon expression: ")": invalid compound expression
(icon) b
Breakpoint 1 at p.icn:13 if n = 2
Breakpoint 2 at p.icn:8 if i < 3
Breakpoint 3 at p.icn:15
(icon) c
Breakpoint 3, in add(n = 1) at p.icn:15
15	   initial sum := 10
(icon) w
> add(n = 1) at p.icn:15
  main(args = list_1(1) ["arg"]) at p.icn:7
(icon) u
main(args = list_1(1) ["arg"]) at p.icn:7
7	      total := add(i)
(icon) p i
1
(icon) do
add(n = 1) at p.icn:15
15	   initial sum := 10
(icon) c
Breakpoint 1, in add(n = 2) at p.icn:13
13	procedure add(n)
(icon) d 2
(icon) d 7
There is no breakpoint 7.
(icon) c
input
17
Breakpoint 1, in add(n = 2) at p.icn:13 in co-expression_2
13	procedure add(n)
(icon) d
There are no breakpoints now.
(icon) b gen
Breakpoint 4 at p.icn:19
(icon) q
`)
}

// TestLoops checks that breakpoints work in loops, whether or not they are on
// one line, and that a condition with an error stops the program.
func TestLoops(t *testing.T) {
	expect(t, session(t, program, "b 8 if i < 3\nb 7 if i > 2 | i.x\nc\nd 2\nc\nc\nq\n"), `
main(args = list_1(1) ["arg"]) at p.icn:3
3	procedure main(args)
(icon) b 8 if i < 3
Breakpoint 1 at p.icn:8 if i < 3
(icon) b 7 if i > 2 | i.x
Breakpoint 2 at p.icn:7 if i > 2 | i.x
(icon) c
The condition of breakpoint 2 has an error: Error 107: record expected; offending value: 1
Breakpoint 2, in main(args = list_1(1) ["arg"]) at p.icn:7
7	      total := add(i)
(icon) d 2
(icon) c
Breakpoint 1, in main(args = list_1(1) ["arg"]) at p.icn:8
8	   while i > 1 do i -:= 1
(icon) c
Breakpoint 1, in main(args = list_1(1) ["arg"]) at p.icn:8
8	   while i > 1 do i -:= 1
(icon) q
`)
}

func TestExpressions(t *testing.T) {
	expect(t, session(t, program, `b 9
c
v
g
p p.y || "!"
p p.x := 7
p p
e p.x to 9
p [1, "a", 'b', 2.5, &null, [], set([2, 1])]
p p.nofield
p nosuch
p add(5)
p &fail
p stop("bye")
p write("hi")
p !&output
p (total := 100, image(create 1))
p
fly
3
c
g
p p.x
n
`), `
main(args = list_1(1) ["arg"]) at p.icn:3
3	procedure main(args)
(icon) b 9
Breakpoint 1 at p.icn:9
(icon) c
Breakpoint 1, in main(args = list_1(1) ["arg"]) at p.icn:9
9	   write(read())
(icon) v
args = list_1(1) ["arg"]
i = 1
p = record point_1(2) [x: 1, y: "two"]
(icon) g
total = 16
(icon) p p.y || "!"
"two!"
(icon) p p.x := 7
7
(icon) p p
record point_1(2) [x: 7, y: "two"]
(icon) e p.x to 9
7
8
9
(icon) p [1, "a", 'b', 2.5, &null, [], set([2, 1])]
list_4(7) [1, "a", 'b', 2.5, &null, list_2(0), set_1(2)]
(icon) p p.nofield
Error 207: invalid field name; offending value: record point_1(2)
(icon) p nosuch
There is no variable nosuch here.
(icon) p add(5)
21
(icon) p &fail
It failed.
(icon) p stop("bye")
bye
It tried to end the program, with status 1.
(icon) p write("hi")
hi
"hi"
(icon) p !&output
Error 212: attempt to read file not open for reading; offending value: &output
(icon) p (total := 100, image(create 1))
"co-expression_3(0)"
(icon) p
What is the expression?
(icon) fly
There is no command "fly". Type help for a list, or print and an expression.
(icon) 3
There is no command "3". Type help for a list, or print and an expression.
(icon) c
input
22
24

Run-time error 102
File p.icn; Line 11
numeric expected
offending value: record point_1(7,"two")
Traceback:
main(list_1 = ["arg"])
{record point_1(7,"two") + 1} from line 11 in p.icn
The program can't go on, but you can look at it. It is in main(args = list_1(1) ["arg"]) at p.icn:11
11	   write(p + 1)
(icon) g
total = 100
(icon) p p.x
7
(icon) n
The program can't go on after an error. Type quit to end it.
(icon) 
`)
}

func TestInterrupt(t *testing.T) {
	source := "procedure main()\n   local n\n   n := 0\n   repeat\n      n +:= 1\nend\n"
	var out bytes.Buffer
	s := New(strings.NewReader("c\np n > 0\nl\n"), &out, nil)
	in, err := rt.New(compile(t, "loop.icn", source), rt.Config{Stdout: &out, Stderr: &out, Debug: s.Debugger})
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(50*time.Millisecond, func() { s.Interrupt() })
	if status := in.Run(nil); status != 1 {
		t.Errorf("status %d", status)
	}
	expect(t, out.String(), `
main() at loop.icn:1
loop.icn:1 (the source isn't available)
(icon) Interrupted in main() at loop.icn:5
loop.icn:5 (the source isn't available)
(icon) 0
(icon) The source of loop.icn isn't available.
(icon) 
`)
}
