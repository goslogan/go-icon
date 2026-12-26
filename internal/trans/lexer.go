package trans

// token describes a reserved word or operator.
type token struct {
	word  string
	typ   int
	flags uint8
}

// A newline between a token that can end an expression and one that can begin
// an expression is taken as a semicolon.
const (
	isBeginner = 1 << iota
	isEnder
)

// location is a place in the source.
type location struct {
	file      string
	line, col int
}

// lexer divides the preprocessed source into tokens. It follows
// src/common/yylex.h.
type lexer struct {
	*report
	pp *preprocessor

	line, col int
	peeked    int // character pushed back, or 0

	loc      location // of the current token
	val      *node    // value of the current token
	c        int      // the character after the last token
	lastEnds bool     // the last token can end an expression
	atEOF    bool

	// The token to return after a semicolon has been inserted.
	pending    *token
	pendingVal *node
}

var (
	reservedWords = map[string]*token{}
	operatorTable = map[string]*token{}
	// operatorPrefix holds every proper prefix of an operator.
	operatorPrefix = map[string]bool{}
	tokenWords     = map[int]string{}

	tokEOF    = &token{"end-of-file", tokEOFX, 0}
	tokIdent  = &token{"identifier", tokIDENT, isBeginner | isEnder}
	tokInt    = &token{"integer-literal", tokINTLIT, isBeginner | isEnder}
	tokReal   = &token{"real-literal", tokREALLIT, isBeginner | isEnder}
	tokString = &token{"string-literal", tokSTRINGLIT, isBeginner | isEnder}
	tokCset   = &token{"cset-literal", tokCSETLIT, isBeginner | isEnder}
)

func init() {
	for i := range reserved {
		t := &reserved[i]
		if t.typ > tokEOFX { // the others are not words
			reservedWords[t.word] = t
		}
		tokenWords[t.typ] = t.word
	}
	for i := range operators {
		t := &operators[i]
		operatorTable[t.word] = t
		for n := 1; n < len(t.word); n++ {
			operatorPrefix[t.word[:n]] = true
		}
		if tokenWords[t.typ] == "" {
			tokenWords[t.typ] = t.word
		}
	}
}

func newLexer(rep *report, pp *preprocessor, file string) *lexer {
	return &lexer{report: rep, pp: pp, line: 1, c: '\n', loc: location{file: file}}
}

// fatal reports an error at the current token.
func (l *lexer) fatal(msg, what string) { l.errorAt(l.loc.file, l.loc.line, what, msg) }

// next returns the next character, keeping track of the position.
func (l *lexer) next() int {
	if c := l.peeked; c != 0 {
		l.peeked = 0
		return c
	}
	c := l.pp.next()
	switch c {
	case eof:
		if l.col == 0 {
			l.line = 0
			break
		}
		// Supply a final newline.
		c = '\n'
		l.line++
		l.col = 0
		l.peeked = eof
	case '\n':
		l.line++
		l.col = 0
	case '\t':
		l.col = l.col | 7 + 1
	case '\b':
		if l.col > 0 {
			l.col--
		}
	default:
		l.col++
	}
	return c
}

func (l *lexer) leaf(k nodeKind, s string) *node { return &node{kind: k, loc: l.loc, str: s} }

func (l *lexer) opNode(typ int) *node { return &node{kind: nOp, loc: l.loc, val: typ} }

// token returns the type of the next token, leaving its value in l.val.
func (l *lexer) token() int {
	if t := l.pending; t != nil {
		l.val, l.loc = l.pendingVal, l.pendingVal.loc
		l.pending = nil
		return l.accept(t)
	}
	newline := false
	for {
		c := l.c
		semi := location{l.loc.file, l.line, l.col} // where a semicolon would go
		if c == '\n' {
			semi.line--
		}
		if c = l.skipSpace(c, &newline); c == eof {
			l.loc.line, l.loc.col = l.line, l.col
			l.val = nil
			if l.atEOF {
				return 0
			}
			l.atEOF = true
			l.c = eof
			return l.accept(tokEOF)
		}
		l.loc.line, l.loc.col = l.line, l.col

		var t *token
		switch {
		case isAlpha(c) || c == '_':
			t = l.identifier(c)
		case isDigit(c) || c == '.':
			t = l.number(c)
		case c == '"' || c == '\'':
			t = l.quoted(c)
		default:
			if t = l.operator(c); t == nil {
				continue
			}
			l.val = l.opNode(t.typ)
		}
		if newline && l.lastEnds && t.flags&isBeginner != 0 {
			l.pending, l.pendingVal = t, l.val
			l.loc = semi
			l.val = l.opNode(tokSEMICOL)
			return tokSEMICOL
		}
		return l.accept(t)
	}
}

func (l *lexer) accept(t *token) int {
	l.lastEnds = t.flags&isEnder != 0
	return t.typ
}

// skipSpace passes over white space and comments, starting with c, and obeys
// any "#line" that starts a line.
func (l *lexer) skipSpace(c int, newline *bool) int {
	toEOL := func() {
		for c != eof && c != '\n' {
			c = l.next()
		}
	}
	for c == '#' || isSpace(c) {
		switch c {
		case '#':
			toEOL()
		case '\n':
			*newline = true
			if c = l.next(); c != '#' {
				break
			}
			i := 0
			for ; i < len("line"); i++ {
				if c = l.next(); c != int("line"[i]) {
					break
				}
			}
			if i == len("line") {
				c = l.hashLine()
			}
			toEOL()
		default:
			c = l.next()
		}
	}
	return c
}

// hashLine reads the operands of "#line", returning the character after them.
func (l *lexer) hashLine() int {
	blanks := func(c int) int {
		for c == ' ' || c == '\t' {
			c = l.next()
		}
		return c
	}
	c := blanks(l.next())
	if !isDigit(c) {
		l.fatal("no line number in #line directive", "")
		return c
	}
	n := 0
	for ; isDigit(c); c = l.next() {
		n = n*10 + c - '0'
	}
	l.line = n
	if c = blanks(c); c == eof || c == '\n' {
		return c
	}
	const noQuote = "'\"' missing from file name in #line directive"
	if c != '"' {
		l.fatal(noQuote, "")
		return c
	}
	var name []byte
	for c = l.next(); c != '"' && c != eof && c != '\n'; c = l.next() {
		name = append(name, byte(c))
	}
	if c != '"' {
		l.fatal(noQuote, "")
		return c
	}
	l.loc.file = string(name)
	return l.next()
}

func (l *lexer) identifier(c int) *token {
	var b []byte
	for ; isIdent(c); c = l.next() {
		b = append(b, byte(c))
	}
	l.c = c
	s := string(b)
	if t := reservedWords[s]; t != nil {
		l.val = &node{kind: nRes, loc: l.loc, val: t.typ}
		return t
	}
	l.val = l.leaf(nId, s)
	return tokIdent
}

// digitValue returns the value of a digit or letter.
func digitValue(c int) int {
	if isDigit(c) {
		return c - '0'
	}
	return c&0x1f + 9
}

// number reads a numeric literal starting with c, or the "." operator.
func (l *lexer) number(c int) *token {
	b := []byte{byte(c)}
	next := func() {
		c = l.next()
	}
	take := func() {
		b = append(b, byte(c))
		next()
	}
	digits := func() {
		for isDigit(c) {
			take()
		}
	}
	isReal := false
	if c == '.' {
		next()
		if !isDigit(c) {
			l.c = c
			t := operatorTable["."]
			l.val = l.opNode(t.typ)
			return t
		}
		isReal = true
		digits()
	} else {
		radix := digitValue(c)
		for next(); isDigit(c); take() {
			// Limit the value just to avoid overflow; it's too big anyway.
			radix = min(radix*10+digitValue(c), 1<<20)
		}
		if c == 'r' || c == 'R' {
			if radix < 2 || radix > 36 {
				l.fatal("invalid radix for integer literal", "")
			}
			take()
			return l.radixDigits(b, c, radix)
		}
		if c == '.' {
			isReal = true
			take()
			digits()
		}
	}
	if c == 'e' || c == 'E' {
		isReal = true
		take()
		if c == '+' || c == '-' {
			take()
		}
		if !isDigit(c) {
			l.fatal("invalid real literal", "")
		}
		digits()
	}
	l.c = c
	if isReal {
		l.val = l.leaf(nReal, string(b))
		return tokReal
	}
	l.val = l.leaf(nInt, string(b))
	return tokInt
}

// radixDigits reads the digits of an integer literal such as 16rFF. b holds
// what precedes them, and c is the first.
func (l *lexer) radixDigits(b []byte, c, radix int) *token {
	if !(isDigit(c) || isAlpha(c)) || digitValue(c) >= radix {
		l.fatal("invalid integer literal", "")
	} else {
		reported := false
		for b, c = append(b, byte(c)), l.next(); isDigit(c) || isAlpha(c); b, c = append(b, byte(c)), l.next() {
			if digitValue(c) >= radix && !reported {
				l.fatal("invalid digit in integer literal", "")
				reported = true
				radix = digitValue('z')
			}
		}
	}
	l.c = c
	l.val = l.leaf(nInt, string(b))
	return tokInt
}

// quoted reads a string or cset literal.
func (l *lexer) quoted(quote int) *token {
	var b []byte
	// If the last thing on a line but white space is an underscore, the
	// literal continues on the next line. cut is where it was, or -1.
	cut := -1
	c := l.next()
	for c != quote && c != '\n' && c != eof {
		if c == '_' {
			cut = len(b)
		} else if !isSpace(c) {
			cut = -1
		}
		if c == '\\' {
			if c = l.escape(); c == eof {
				break
			}
		}
		b = append(b, byte(c))
		c = l.next()
		if c == '\n' && cut >= 0 {
			b = b[:cut]
			for c = l.next(); c != eof && isSpace(c); c = l.next() {
			}
		}
	}
	l.c = c
	if c == quote {
		l.c = ' '
	} else {
		l.fatal("unclosed quote", "")
	}
	if quote == '"' {
		l.val = l.leaf(nStr, string(b))
		return tokString
	}
	l.val = l.leaf(nCset, string(b))
	return tokCset
}

// escape reads what follows a backslash and returns the character it means.
func (l *lexer) escape() int {
	c := l.next()
	switch c {
	case 'b', 'B':
		return '\b'
	case 'd', 'D':
		return 0x7f
	case 'e', 'E':
		return 0x1b
	case 'f', 'F':
		return '\f'
	case 'l', 'n', 'L', 'N':
		return '\n'
	case 'r', 'R':
		return '\r'
	case 't', 'T':
		return '\t'
	case 'v', 'V':
		return '\v'
	case '8', '9':
		return c - '0'
	case '^':
		if c = l.next(); c == eof {
			return 0xff
		}
		return c & 0x1f
	case 'x':
		n := 0
		for range 2 {
			c := l.next()
			if c == eof {
				return 0xff
			}
			isHex := isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
			if !isHex {
				l.peeked = c
				break
			}
			n = n<<4 | digitValue(c)
		}
		return n
	}
	if c < '0' || c > '7' {
		return c
	}
	n := 0
	for range 3 {
		n = n<<3 + c - '0'
		if c = l.next(); c == eof {
			return 0xff
		}
		if c < '0' || c > '7' {
			break
		}
	}
	l.peeked = c
	return n & 0xff
}

// operator reads the longest operator starting with c. It returns nil if there
// isn't one.
func (l *lexer) operator(c int) *token {
	l.c = ' '
	s := string([]byte{byte(c)})
	for operatorPrefix[s] {
		c = l.next()
		if c != eof {
			longer := s + string([]byte{byte(c)})
			if operatorPrefix[longer] || operatorTable[longer] != nil {
				s = longer
				continue
			}
		}
		t := operatorTable[s]
		if t != nil {
			l.c = c
			return t
		}
		break
	}
	if t := operatorTable[s]; t != nil {
		return t
	}
	l.fatal("invalid character", "")
	return nil
}
