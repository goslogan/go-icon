# go-icon - an attempt to port the icon programming language from c to go

## Status

`iconx` links and runs the ucode files (`.u1` and `.u2`) written by the C
version of `icont`, so for now that is still needed to translate programs:

    icont -c prog.icn
    go build -o bin/iconx ./cmd/iconx
    bin/iconx -L /path/to/icon/lib prog [args...]

`-L` (or `IPATH`) says where to find library files named in `link`
declarations. Setting `TRACE=-1` turns on tracing.

Not done yet:

- a Go translator, to replace `icont`
- graphics, `loadfunc`, `fattrib`, and the keyboard functions
- `&dump`, and icont's other options

Differences from the C version:

- `&regions` and `&storage` produce zeros, because Go manages memory.
  `&collections` counts calls of `collect`, and `&allocated` counts only
  big integers.
- `&features` lists only what is supported.
- Recursion can go much deeper before error 301, stack overflow.

## Layout

- `internal/ucode`: reads and links ucode, producing a `Program`
- `internal/rt`: the runtime. `vm.go` is the interpreter; its opening comment
  explains how generators and backtracking work. All state is in an `Interp`,
  so that it can become an embeddable library.
- `cmd/iconx`: the command

## Tests

`go test ./...` runs the programs in `internal/rt/testdata` and compares their
output with that of the C version. They are from Icon's `tests/general`, except
for `edge1` and `edge2`. To add one, put `prog.icn` there, run `icont -c
prog.icn`, and save the output of the C version (standard output and standard
error together) as `prog.std`. Input, if any, goes in `prog.dat`.
