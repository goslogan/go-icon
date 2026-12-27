# go-icon - an attempt to port the icon programming language from c to go

## Status

`icont`, `iconx`, and `icon` replace the C programs of the same name:

    go build -o bin/ ./cmd/...
    bin/icont prog.icn              # makes prog
    ./prog [args...]

`icont` takes the options of the C version, including `-c` to make ucode
(`.u1` and `.u2`) files, which are the same as those that C `icont` makes.
Each option also has a long form; `icont --help` lists them.

`icon` runs a source file directly:

    bin/icon prog.icn [args...]
    bin/icon -P 'procedure main(); write("hello"); end'

It doesn't need the other two. `icont` does the same if it is called `icon`, for
example through a symbolic link.

`icongo` turns an Icon program into the source of a Go program, in the current
directory or the one that `-o` names:

    bin/icongo -o hello hello.icn
    cd hello
    go mod tidy
    go build                        # makes hello

The result is a single executable file that needs neither Icon nor any other file.
It has the interpreter in it, with the compiled program and everything that it
links. As usual with Go, setting `GOOS` and `GOARCH` builds it for another system.
If the directory is already part of a Go module, `icongo` leaves `go.mod` alone,
and says how to add what is needed. After changing the Icon program, run `icongo`
again.

`icon2go` converts an Icon program into Go source code, with a Go function for each
procedure. It is used in the same way as `icongo`:

    bin/icon2go -o hello hello.icn

The result doesn't have an interpreter in it, and runs faster. `main.go` has the
program, and `lines.go` says which lines of the Icon program it came from, so that
error messages can. After changing `main.go`, run-time errors in the functions
that have changed can give the wrong lines; without `lines.go`, they give none.

`icon2go` needs the source of the files that the program links, not their ucode. It
looks for them beside the program and in the directories of `LPATH` and `IPATH`.
There are some differences from `iconx`:

- `TRACE` works only if the program mentions `&trace`, or was converted with `-t`,
  because tracing needs extra code. `&error` also makes the code longer, and the
  functions `display`, `name`, and `variable` make it slower.
- `"display"(1)` and the like, which call those functions by name, work only if the
  program also mentions one of them as usual.
- An error in an expression that is spread over several lines is reported at the
  line that has the operator. `iconx`, like C Icon, sometimes gives a later one.
- There is no debugger. Use `iconx -d` before converting the program.

`IPATH` and `LPATH` say where to look for linked ucode files and for `$include`
files, after the current directory. The `lib` directory next to `bin` is searched
last. This repository doesn't include the Icon program library; to use an existing
one, set `IPATH` to its directory of ucode files. Setting `TRACE=-1` turns on
tracing.

### Debugging

`iconx -d` runs a program in a debugger. It needs no special compilation, only the
source files if you want to see them:

    icont prog.icn
    iconx -d prog [args...]

It stops at the start of `main`. `help` lists the commands: the main ones are
`step`, `next`, `break`, `continue`, `print`, and `variables`, and one letter is
enough for most. `print` takes any Icon expression, which can use and change the
variables of the program and call its procedures; so does the condition in
`break 12 if x > 3`. Interrupting the program with Control-C stops it in the
debugger, and so does a run-time error, after which you can still look around.

Commands come from the terminal, or from the file that `--commands` names.

Not done yet:

- graphics, `loadfunc`, `fattrib`, and the keyboard functions
- `&dump`

Differences from the C version:

- Executable files are not interchangeable: each `iconx` runs only those of its
  own `icont`. Ucode files are.
- `icon`, and `icont` with `-x`, `-X`, or `-P`, run the program themselves
  instead of starting `iconx`, and make no temporary files.
- The preprocessor defines only the symbols for what is supported, so not
  `_DYNAMIC_LOADING`, `_EXTERNAL_VALUES`, or `_KEYBOARD_FUNCTIONS`.
- Profiles (`-p` and `ICONPROFILE`) measure elapsed time, not processor time.
- `&regions` and `&storage` produce zeros, because Go manages memory.
  `&collections` counts calls of `collect`, and `&allocated` counts only
  big integers.
- `&features` lists only what is supported.
- Recursion can go much deeper before error 301, stack overflow.

## Using Icon from Go

The package `github.com/goslogan/go-icon` lets Go programs run Icon code:

    go get github.com/goslogan/go-icon

```go
prog, err := icon.Compile("words.icn", `
procedure words(s)
   local w
   s ? while tab(upto(&letters)) do {
      w := tab(many(&letters))
      suspend w
      }
end`)
// ...
in, err := prog.New(icon.Config{Stdout: os.Stdout})
// ...
defer in.Close()
for w, err := range in.Generate(ctx, "words", "to be or not") {
	// ...
}
```

`Main` runs a whole program, `Call` gets the first result of a procedure, and
`Generate` gets all of them. Icon code can call Go functions that are listed in a
`Compiler`. Contexts can interrupt a program, but not a single long operation,
such as reading from a slow `Stdin` or multiplying huge integers.

Unless `Config.Access` says otherwise, programs can't use files, commands, or
environment variables. That is not enough to make hostile code safe to run,
because nothing limits the memory that it uses. While a program is compiled,
`$include` and `link` can read only what is in the directories in `Compiler.Path`,
and with `CompileFiles`, those that the source files are in.

## Layout

- The top directory: the library. `access.go` decides what programs can reach.

- `internal/trans`: the translator, from the preprocessor to the code generator.
  `tables.go` has the parse tables that yacc made for the C version, so that
  syntax errors get the same messages; `gentables.go` extracts them. `gogen.go`,
  `goexpr.go`, and `goanalysis.go` generate Go code instead of ucode, for
  `icon2go`; the opening comment of `gogen.go` explains how.
- `internal/ucode`: links ucode, producing a `Program`, and reads and writes
  executable files
- `internal/rt`: the runtime. `vm.go` is the interpreter; its opening comment
  explains how generators and backtracking work. `optimize.go` improves code
  when it is loaded, and `host.go` has calls between Go and Icon. All state is in
  an `Interp`.
- `internal/command`: what the commands have in common
- `internal/icont`: the `icont` and `icon` commands
- `internal/debug`: the debugger's commands. `internal/rt/debug.go` has what they
  need from the interpreter.
- `internal/gosrc`: what `icongo` and `icon2go` have in common
- `runner`: runs the programs that `icongo` embeds
- `compiled`: what the Go code that `icon2go` writes needs. It is a thin layer over
  `internal/rt/compiled.go`, and the built-in generators, such as `to` and `tab`,
  are in `internal/rt/iterate.go`. `internal/rt/goframes.go` makes error messages and
  traces for them.
- `cmd`: the commands

## Tests

GitHub runs the tests on Linux, macOS, and Windows for each push to `main` and each
pull request.

`go test ./...` runs the programs in `internal/rt/testdata` and compares their
output with that of the C version. It also translates them and compares the
result with the ucode files there, which C `icont` made. They are from Icon's
`tests/general`, except for `edge1`, `edge2`, `edge3`, `optimize`, and `shell`. To add one, put `prog.icn`
there, run C `icont -c prog.icn`, and save the output of the C version (standard
output and standard error together) as `prog.std`. Input, if any, goes in
`prog.dat`.

The test of `icon2go` converts and builds the same programs, and the ones in
`cmd/icon2go/testdata`.

`internal/trans/testdata/errors.txt` has incorrect programs and the messages that
C `icont` gives for them. `tpp.icn` is Icon's own test of the preprocessor.

## Licence

This is in the public domain, under the [Unlicense](LICENSE).

It is a port of the [C implementation of Icon](https://github.com/gtownsend/icon),
by Ralph E. Griswold and others at the University of Arizona, which is also in the
public domain. That comes with this statement:

> This material is in the public domain.  You may use and copy this material
> freely.  This privilege extends to modifications, although any modified
> version of this system given to a third party should clearly identify your
> modifications as well as the original source.
>
> The responsibility for the use of this material resides entirely with you.
> We make no warranty of any kind concerning this material, nor do we make
> any claim as to the suitability of Icon for any application.
