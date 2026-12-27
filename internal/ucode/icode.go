package ucode

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// An executable file holds a linked program. It starts with a shell script,
// much like the one that the C version writes, that runs the rest of the file
// with iconx.

// icodeMagic comes before the encoded program. Change the number whenever
// Program or the instruction set changes.
const icodeMagic = "go-icon icode 1\n"

// scriptEnd is what follows the script, except for some padding in C Icon.
const scriptEnd = "\n[executable Icon binary follows]\n"

// padding comes between the script and the icode.
const padding = "\f\n\x00"

const script = `#!/bin/sh
IXBIN=%s
IXLCL=` + "`echo $0 | sed 's=[^/]*$=iconx='`" + `

[ -n "$ICONX" ] && exec "$ICONX" $0 ${1+"$@"}
[ -x "$IXLCL" ] && exec "$IXLCL" $0 ${1+"$@"}
[ -x "$IXBIN" ] && exec "$IXBIN" $0 ${1+"$@"}
exec iconx $0 ${1+"$@"}
`

// WriteIcode writes a program in the form that ReadIcode reads.
func (p *Program) WriteIcode(w io.Writer) error {
	if _, err := io.WriteString(w, icodeMagic); err != nil {
		return err
	}
	return gob.NewEncoder(w).Encode(p)
}

// ErrVersion says that a program was linked by an incompatible version.
var ErrVersion = errors.New("the program was linked by another version of go-icon")

// ReadIcode reads a program written by WriteIcode.
func ReadIcode(b []byte) (*Program, error) {
	code, ok := bytes.CutPrefix(b, []byte(icodeMagic))
	if !ok {
		return nil, ErrVersion
	}
	p := new(Program)
	if err := gob.NewDecoder(bytes.NewReader(code)).Decode(p); err != nil {
		return nil, fmt.Errorf("bad icode file: %v", err)
	}
	return p, nil
}

// WriteExecutable writes a program in the form that iconx runs. iconx is the
// usual location of that command, or empty.
func (p *Program) WriteExecutable(w io.Writer, iconx string) error {
	if iconx != "" {
		iconx = "'" + strings.ReplaceAll(iconx, "'", `'\''`) + "'"
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, script+scriptEnd+padding, iconx)
	if err := p.WriteIcode(&b); err != nil {
		return err
	}
	_, err := w.Write(b.Bytes())
	return err
}

// ErrNotExecutable says that a file was not written by WriteExecutable.
var ErrNotExecutable = errors.New("not an executable Icon program")

// ReadExecutable reads a program from a file written by WriteExecutable.
func ReadExecutable(name string) (*Program, error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	i := bytes.Index(b, []byte(scriptEnd))
	if i < 0 {
		return nil, ErrNotExecutable
	}
	code, ok := bytes.CutPrefix(b[i+len(scriptEnd):], []byte(padding))
	if !ok {
		return nil, ErrVersion
	}
	return ReadIcode(code)
}
