package trans

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// eof is what the character functions return at the end of the input.
const eof = -1

// preprocessor expands $define symbols and carries out directives. It follows
// src/common/ipp.c. Source locations are passed on to the lexical analyzer as
// "#line" comments.
type preprocessor struct {
	*report
	path  []string // where to look for included files
	open  func(name string) (io.ReadCloser, error)
	files []*ppFile
	defs  map[string]*definition
	// ifdepth is the number of $ifs that are open.
	ifdepth int

	ppBuffer
	stack []ppBuffer // text interrupted by the expansion of a symbol
}

type ppFile struct {
	name    string
	line    int
	r       *bufio.Reader
	closer  io.Closer
	ifdepth int
}

type definition struct {
	val   string
	inUse bool // being expanded, so not to be expanded again
}

// ppBuffer is text waiting to be read. Text before stop has been checked for
// symbols that need to be expanded.
type ppBuffer struct {
	text      string
	pos, stop int
	defn      *definition // the symbol this is the expansion of
}

func isSpace(c int) bool { return c == ' ' || c >= '\t' && c <= '\r' }
func isDigit(c int) bool { return c >= '0' && c <= '9' }
func isLower(c int) bool { return c >= 'a' && c <= 'z' }
func isAlpha(c int) bool { return isLower(c) || c >= 'A' && c <= 'Z' }
func isIdent(c int) bool { return isAlpha(c) || isDigit(c) || c == '_' }
func isPunct(c int) bool { return c > ' ' && c < 0x7f && !isAlpha(c) && !isDigit(c) }

// at returns the character at s[i], or 0 beyond the end.
func at(s string, i int) int {
	if i < len(s) {
		return int(s[i])
	}
	return 0
}

func newPreprocessor(rep *report, name string, r io.Reader, opt *Options) *preprocessor {
	p := &preprocessor{report: rep, path: opt.Path, open: opt.Open, defs: map[string]*definition{}}
	if p.open == nil {
		p.open = func(name string) (io.ReadCloser, error) { return os.Open(name) }
	}
	for _, d := range opt.Defines {
		p.defs[d] = &definition{val: "1"}
	}
	p.push(name, r, nil)
	return p
}

func (p *preprocessor) push(name string, r io.Reader, c io.Closer) {
	p.files = append(p.files, &ppFile{name: name, r: bufio.NewReader(r), closer: c, ifdepth: p.ifdepth})
	p.pushLine()
}

func (p *preprocessor) file() *ppFile { return p.files[len(p.files)-1] }

// ready makes s the text to read, needing no expansion.
func (p *preprocessor) ready(s string) {
	p.ppBuffer = ppBuffer{text: s, stop: len(s)}
}

// pushLine tells the lexical analyzer where it is.
func (p *preprocessor) pushLine() {
	f := p.file()
	p.ready(fmt.Sprintf("#line %d \"%s\"\n", f.line, f.name))
}

// fatal reports an error. what is the offending text, if any.
func (p *preprocessor) fatal(msg, what string) {
	f := p.file()
	p.errorAt(f.name, f.line, strings.TrimSuffix(what, "\n"), msg)
}

// next returns the next preprocessed character.
func (p *preprocessor) next() int {
	for {
		if p.pos < p.stop {
			c := p.text[p.pos]
			p.pos++
			return int(c)
		}
		if p.pos < len(p.text) {
			if c, ok := p.scan(); ok {
				return c
			}
			continue
		}
		if n := len(p.stack); n > 0 {
			p.defn.inUse = false
			p.ppBuffer = p.stack[n-1]
			p.stack = p.stack[:n-1]
			continue
		}
		f := p.file()
		s, ok := f.readLine()
		if ok {
			p.line(s)
			continue
		}
		if f.ifdepth != p.ifdepth {
			p.fatal("unterminated $if", "")
			p.ifdepth = f.ifdepth
		}
		if f.closer != nil {
			f.closer.Close()
		}
		if len(p.files) == 1 {
			return eof
		}
		p.files = p.files[:len(p.files)-1]
		p.pushLine()
	}
}

// scan checks more of the text for symbols. It returns the next character, or
// false if it found a symbol and replaced it.
func (p *preprocessor) scan() (int, bool) {
	s, i := p.text, p.pos
	c := at(s, i)
	if isAlpha(c) || c == '_' {
		for i++; isIdent(at(s, i)); i++ {
		}
		if d := p.defs[s[p.pos:i]]; d != nil && !d.inUse {
			d.inUse = true
			p.pos, p.stop = i, i
			p.stack = append(p.stack, p.ppBuffer)
			p.ppBuffer = ppBuffer{text: d.val, defn: d}
			return 0, false
		}
		p.stop = i
		p.pos++
		return c, true
	}
	// Go as far as the next identifier, skipping over numbers, comments, and
	// quoted literals.
	for i < len(s) {
		switch k := at(s, i); {
		case isAlpha(k) || k == '_':
			p.stop = i
			p.pos++
			return c, true
		case isDigit(k):
			i = skipNumber(s, i)
		case k == '#':
			i = len(s)
		case k == '"' || k == '\'':
			if i = matchQuote(s, i); i < len(s) {
				i++
			}
		default:
			i++
		}
	}
	p.stop = len(s)
	p.pos++
	return c, true
}

// readLine reads a line, which always ends with a newline.
func (f *ppFile) readLine() (string, bool) {
	s, _ := f.r.ReadString('\n')
	if s == "" {
		return "", false
	}
	f.line++
	if s[len(s)-1] != '\n' {
		s += "\n"
	}
	return s, true
}

func isHashLine(s string) bool { return strings.HasPrefix(s, "#line ") }

// directiveAt returns the position after the $ if s is a directive.
func directiveAt(s string) (int, bool) {
	i := 0
	for isSpace(at(s, i)) {
		i++
	}
	return i + 1, at(s, i) == '$' && !isPunct(at(s, i+1))
}

func (p *preprocessor) line(s string) {
	if i, ok := directiveAt(s); ok {
		p.directive(s[i:], false)
	} else if isHashLine(s) {
		p.directive(s[1:], true)
	} else {
		p.ppBuffer = ppBuffer{text: s}
	}
}

// directive carries out a directive, given the text after the $.
func (p *preprocessor) directive(s string, hash bool) {
	p.ready("\n") // in place of the directive
	cmd, s := splitIdent(skipSpace(s))
	s = skipSpace(s)
	msg := ""
	switch cmd {
	case "define":
		msg = p.define(s)
	case "undef":
		msg = p.undef(s)
	case "ifdef":
		msg = p.ifdef(s, true)
	case "ifndef":
		msg = p.ifdef(s, false)
	case "else", "endif":
		if p.ifdepth <= p.file().ifdepth {
			msg = "unexpected $" + cmd
			break
		}
		if s != "" {
			p.fatal("extraneous arguments on $else/$endif", s)
		}
		if cmd == "else" {
			p.skip(false, true)
		} else {
			p.ifdepth--
		}
	case "include":
		msg = p.include(s)
	case "line":
		msg = p.setLine(s)
		if hash {
			msg = "" // it was just an ordinary comment
		}
	case "error":
		p.fatal("explicit $error", s)
	default:
		p.fatal("invalid preprocessing directive", cmd)
	}
	if msg != "" {
		p.fatal(msg, "")
	}
}

func (p *preprocessor) define(s string) string {
	name, rest := splitName(s)
	if name == "" {
		return "$define: missing name"
	}
	if at(rest, 0) == '(' {
		return "$define: \"(\" after name requires preceding space"
	}
	val := skipSpace(rest)
	i := 0
	for ; i < len(val) && val[i] != '#'; i++ {
		if val[i] == '"' || val[i] == '\'' {
			if i = matchQuote(val, i); i >= len(val) {
				return "$define: unterminated literal"
			}
		}
	}
	val = strings.TrimRight(val[:i], " \t\n\v\f\r")
	if d := p.defs[name]; d == nil {
		p.defs[name] = &definition{val: val}
	} else if d.val != val {
		p.fatal("value redefined", name)
	}
	return ""
}

func (p *preprocessor) undef(s string) string {
	name, rest := splitName(s)
	if name == "" {
		return "$undef: missing name"
	}
	if skipSpace(rest) != "" {
		return "$undef: too many arguments"
	}
	delete(p.defs, name)
	return ""
}

func (p *preprocessor) ifdef(s string, want bool) string {
	p.ifdepth++
	name, rest := splitName(s)
	if name == "" {
		return "$ifdef/$ifndef: missing name"
	}
	if skipSpace(rest) != "" {
		return "$ifdef/$ifndef: too many arguments"
	}
	if (p.defs[name] != nil) != want {
		p.skip(true, true)
	}
	return ""
}

func (p *preprocessor) include(s string) string {
	name, rest := splitFileName(s)
	if name == "" {
		return "$include: invalid file name"
	}
	if skipSpace(rest) != "" {
		return "$include: too many arguments"
	}
	for _, dir := range append([]string{""}, p.path...) {
		full := joinPath(dir, name)
		f, err := p.open(full)
		if err != nil {
			continue
		}
		for _, open := range p.files {
			if open.name == full {
				f.Close()
				p.fatal("circular include", full)
				return ""
			}
		}
		p.push(full, f, f)
		return ""
	}
	p.fatal("cannot open", name)
	return ""
}

// joinPath puts a directory before the last element of a file name. As in C
// Icon, any directory that the name already has is replaced.
func joinPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return strings.TrimSuffix(dir, "/") + "/" + filepath.Base(name)
}

func (p *preprocessor) setLine(s string) string {
	if !isDigit(at(s, 0)) {
		return "$line: no line number"
	}
	n, i := 0, 0
	for ; isDigit(at(s, i)); i++ {
		n = n*10 + at(s, i) - '0'
	}
	s = skipSpace(s[i:])
	f := p.file()
	name := f.name
	if c := at(s, 0); isAlpha(c) || c == '_' || c == '"' {
		if name, s = splitFileName(s); name == "" {
			return "$line: invalid file name"
		}
	}
	if skipSpace(s) != "" {
		return "$line: too many arguments"
	}
	f.line, f.name = n, name
	p.pushLine()
	return ""
}

// skip passes over code up to $endif, or $else if stopAtElse is set. If report
// is set it then gives the lexical analyzer the new location.
func (p *preprocessor) skip(stopAtElse, report bool) {
	f := p.file()
	for {
		s, ok := f.readLine()
		if !ok {
			return // next will report the unterminated $if
		}
		if isHashLine(s) {
			p.directive(s[1:], true)
			continue
		}
		i, ok := directiveAt(s)
		if !ok {
			continue
		}
		cmd, s := splitIdent(skipSpace(s[i:]))
		s = skipSpace(s)
		switch {
		case strings.HasPrefix(cmd, "if"):
			p.ifdepth++
			p.skip(false, false)
		case cmd == "line":
			p.setLine(s)
		case cmd == "endif" || cmd == "else" && stopAtElse:
			if s != "" {
				p.fatal("extraneous arguments on $else/$endif", s)
			}
			if cmd == "endif" {
				p.ifdepth--
			}
			if report {
				p.pushLine()
			}
			return
		}
	}
}

// skipSpace removes leading white space. A comment counts as space.
func skipSpace(s string) string {
	i := 0
	for isSpace(at(s, i)) {
		i++
	}
	if at(s, i) == '#' {
		return ""
	}
	return s[i:]
}

func splitIdent(s string) (ident, rest string) {
	i := 0
	for isIdent(at(s, i)) {
		i++
	}
	return s[:i], s[i:]
}

// splitName is splitIdent for a name, which can't start with a digit.
func splitName(s string) (name, rest string) {
	if isDigit(at(s, 0)) {
		return "", s
	}
	return splitIdent(s)
}

// splitFileName splits off a file name, which may be quoted.
func splitFileName(s string) (name, rest string) {
	if at(s, 0) != '"' {
		return splitIdent(s)
	}
	end := matchQuote(s, 0)
	if end >= len(s) {
		return "", ""
	}
	var b []byte
	for i := 1; i < end; i++ {
		if s[i] == '\\' {
			i++
		}
		b = append(b, s[i])
	}
	return string(b), s[end+1:]
}

// matchQuote returns the position of the quote that matches s[i], or len(s).
func matchQuote(s string, i int) int {
	q := s[i]
	for i++; i < len(s) && s[i] != q; i++ {
		if s[i] == '\\' {
			i++
		}
	}
	return min(i, len(s))
}

// skipNumber returns the position after the numeric literal at s[i].
func skipNumber(s string, i int) int {
	digits := func() {
		for i++; isDigit(at(s, i)); i++ {
		}
	}
	digits()
	if c := at(s, i); c == 'r' || c == 'R' {
		for i++; isAlpha(at(s, i)) || isDigit(at(s, i)); i++ {
		}
		return i
	}
	if at(s, i) == '.' {
		digits()
	}
	if c := at(s, i); c == 'e' || c == 'E' {
		if c := at(s, i+1); c == '+' || c == '-' {
			i++
		}
		digits()
	}
	return i
}
