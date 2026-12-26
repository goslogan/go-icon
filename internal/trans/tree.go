package trans

type nodeKind uint8

const (
	nEmpty nodeKind = iota
	nActivat
	nAlt
	nApply
	nAugop
	nBar
	nBinop
	nBreak
	nCase
	nCcls  // case clause
	nClist // case clauses
	nConj
	nCreate
	nCset
	nElist // expressions separated by commas
	nField
	nId
	nIf
	nInt
	nInvok
	nKey
	nLimit
	nList
	nLoop // while, until, every, repeat, and suspend
	nNext
	nNot
	nOp // operator token
	nProc
	nReal
	nRes // reserved word token
	nRet
	nScan
	nSect
	nSlist // expressions separated by semicolons
	nStr
	nTo
	nToBy
	nUnop
)

// node is a node of the parse tree.
type node struct {
	kind nodeKind
	loc  location
	str  string // name or text of a leaf
	val  int    // token type, or index of an identifier or constant
	kids []*node
}

// tree makes a node with the location of another one.
func tree(kind nodeKind, at *node, kids ...*node) *node {
	n := &node{kind: kind, kids: kids}
	if at != nil { // it can be nil after a syntax error
		n.loc = at.loc
	}
	return n
}

// Symbol flags, as they appear in ucode.
const (
	flagGlobal   = 01
	flagProc     = 04
	flagRecord   = 010
	flagDynamic  = 020
	flagStatic   = 040
	flagArgument = 01000
	flagInt      = 02000
	flagReal     = 04000
	flagStr      = 010000
	flagCset     = 020000
)

type symbol struct {
	name  string
	flag  int
	nargs int
}

// symbolKey identifies a symbol. The kind tells constants of different types
// apart.
type symbolKey struct {
	name string
	kind int
}

// symbolTable numbers symbols in the order in which they are added.
type symbolTable struct {
	list  []symbol
	index map[symbolKey]int
}

// add returns the index of a symbol, adding it if it is new.
func (t *symbolTable) add(name string, kind int) int {
	k := symbolKey{name, kind}
	i, ok := t.index[k]
	if !ok {
		i = len(t.list)
		if t.index == nil {
			t.index = map[symbolKey]int{}
		}
		t.index[k] = i
		t.list = append(t.list, symbol{name: name, flag: kind})
	}
	return i
}

func (t *symbolTable) clear() {
	t.list = t.list[:0]
	clear(t.index)
}

// symbols holds what the declarations of a file have introduced. The locals and
// constants are those of the current procedure; the fields of a record count
// as locals.
type symbols struct {
	globals, locals, consts symbolTable
	links                   []string
	invocable               []string // the last one comes first
}

func (s *symbols) addInvocable(name string) {
	s.invocable = append([]string{name}, s.invocable...)
}
