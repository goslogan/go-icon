package ucode

// Program is a fully linked Icon program. It is immutable once built, so one
// Program can be loaded by any number of interpreters.
type Program struct {
	Globals  []Global // Globals[0] is main
	Procs    []*Proc
	Records  []*Record
	Fields   []string // field names, indexed by field id
	NStatics int
	Trace    bool // tracing requested at translation time

	// ProfileLines gives the line that each OpLine instruction refers to. It
	// is empty unless the program was linked for profiling.
	ProfileLines []SourceLine
}

// SourceLine is a line of a source file.
type SourceLine struct {
	File string
	Line int
}

// GlobalKind says how a global variable is initialized.
type GlobalKind uint8

const (
	GlobalVar GlobalKind = iota
	GlobalProc
	GlobalRecord
	GlobalBuiltin
)

// Global is a global variable. Index refers to Procs or Records.
type Global struct {
	Name  string
	Kind  GlobalKind
	Index int
}

// Record is a record declaration. FieldIDs parallels Fields.
type Record struct {
	Name     string
	Fields   []string
	FieldIDs []int
}

// Proc is a linked procedure. Variables are addressed by a single index that
// runs over the arguments and then the dynamic locals.
type Proc struct {
	Name        string
	NParam      int // negative if the last parameter takes a variable list
	Locals      []string
	Statics     []string
	FirstStatic int
	Code        []Instr
	Consts      []Const
	Lines       []LineEntry
	Files       []FileEntry
}

// NArgs returns the number of formal parameters.
func (p *Proc) NArgs() int {
	if p.NParam < 0 {
		return -p.NParam
	}
	return p.NParam
}

// Instr is one instruction. Jump targets are absolute code indexes.
type Instr struct {
	Op Op
	A  int32
}

// ConstKind distinguishes constants.
type ConstKind uint8

const (
	ConstInt ConstKind = iota
	ConstBigInt
	ConstReal
	ConstString
	ConstCset
	ConstKeyword
)

// Const is a literal, or a keyword name used by OpKeywd.
type Const struct {
	Kind ConstKind
	Int  int64
	Real float64
	Str  string // string or cset contents, big integer literal, keyword name
}

// LineEntry gives the source position in effect from PC onward.
type LineEntry struct {
	PC, Line, Col int
}

// FileEntry gives the source file in effect from PC onward.
type FileEntry struct {
	PC   int
	Name string
}
