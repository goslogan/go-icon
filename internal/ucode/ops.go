// Package ucode reads the .u1/.u2 files written by icont and links them into
// a Program that the runtime can load. It replaces the linker half of icont
// (src/icont/l*.c), but produces structured instructions instead of icode.
package ucode

// Op is a linked instruction opcode.
type Op uint8

// Operators come first, in the order of src/h/odefs.h, so that they can index
// the runtime's operator table directly.
const (
	OpNone Op = iota
	OpAsgn
	OpBang
	OpCat
	OpCompl
	OpDiff
	OpDiv
	OpEqv
	OpInter
	OpLconcat
	OpLexeq
	OpLexge
	OpLexgt
	OpLexle
	OpLexlt
	OpLexne
	OpMinus
	OpMod
	OpMult
	OpNeg
	OpNeqv
	OpNonnull
	OpNull
	OpNumber
	OpNumeq
	OpNumge
	OpNumgt
	OpNumle
	OpNumlt
	OpNumne
	OpPlus
	OpPower
	OpRandom
	OpRasgn
	OpRefresh
	OpRswap
	OpSect
	OpSize
	OpSubsc
	OpSwap
	OpTabmat
	OpToby
	OpUnions
	OpValue
	NumOperators // one past the last operator

	OpBscan
	OpCcase
	OpChfail
	OpCoact
	OpCofail
	OpCoret
	OpCreate
	OpDup
	OpEfail
	OpEret
	OpEscan
	OpEsusp
	OpField
	OpGoto
	OpInit
	OpInvoke
	OpApply
	OpKeywd
	OpLimit
	OpLlist
	OpLsusp
	OpMark
	OpMark0
	OpPfail
	OpPnull
	OpPop
	OpPret
	OpPsusp
	OpPush1
	OpPushn1
	OpSdup
	OpUnmark
	OpConst  // push constant A
	OpArg    // push reference to argument or local A
	OpStatic // push reference to static A
	OpGlobal // push reference to global A
	OpLine   // count a visit to line A of ProfileLines
	NumOps   // one past the last instruction
)

// operand describes what follows an opcode in a .u1 file.
type operand uint8

const (
	argNone operand = iota
	argLabel
	argInt
	argConst
	argField
	argKeyword
	argVar
	argInvoke
)

type opInfo struct {
	op  Op
	arg operand
}

var ops = map[string]opInfo{
	"asgn": {OpAsgn, 0}, "bang": {OpBang, 0}, "cat": {OpCat, 0},
	"compl": {OpCompl, 0}, "diff": {OpDiff, 0}, "div": {OpDiv, 0},
	"eqv": {OpEqv, 0}, "inter": {OpInter, 0}, "lconcat": {OpLconcat, 0},
	"lexeq": {OpLexeq, 0}, "lexge": {OpLexge, 0}, "lexgt": {OpLexgt, 0},
	"lexle": {OpLexle, 0}, "lexlt": {OpLexlt, 0}, "lexne": {OpLexne, 0},
	"minus": {OpMinus, 0}, "mod": {OpMod, 0}, "mult": {OpMult, 0},
	"neg": {OpNeg, 0}, "neqv": {OpNeqv, 0}, "nonnull": {OpNonnull, 0},
	"null": {OpNull, 0}, "number": {OpNumber, 0}, "numeq": {OpNumeq, 0},
	"numge": {OpNumge, 0}, "numgt": {OpNumgt, 0}, "numle": {OpNumle, 0},
	"numlt": {OpNumlt, 0}, "numne": {OpNumne, 0}, "plus": {OpPlus, 0},
	"power": {OpPower, 0}, "random": {OpRandom, 0}, "rasgn": {OpRasgn, 0},
	"refresh": {OpRefresh, 0}, "rswap": {OpRswap, 0}, "sect": {OpSect, 0},
	"size": {OpSize, 0}, "subsc": {OpSubsc, 0}, "swap": {OpSwap, 0},
	"tabmat": {OpTabmat, 0}, "toby": {OpToby, 0}, "unions": {OpUnions, 0},
	"value": {OpValue, 0},

	"bscan": {OpBscan, 0}, "ccase": {OpCcase, 0}, "coact": {OpCoact, 0},
	"cofail": {OpCofail, 0}, "coret": {OpCoret, 0}, "dup": {OpDup, 0},
	"efail": {OpEfail, 0}, "eret": {OpEret, 0}, "escan": {OpEscan, 0},
	"esusp": {OpEsusp, 0}, "limit": {OpLimit, 0}, "lsusp": {OpLsusp, 0},
	"mark0": {OpMark0, 0}, "pfail": {OpPfail, 0}, "pnull": {OpPnull, 0},
	"pop": {OpPop, 0}, "pret": {OpPret, 0}, "psusp": {OpPsusp, 0},
	"push1": {OpPush1, 0}, "pushn1": {OpPushn1, 0}, "sdup": {OpSdup, 0},
	"unmark": {OpUnmark, 0},

	"chfail": {OpChfail, argLabel}, "create": {OpCreate, argLabel},
	"goto": {OpGoto, argLabel}, "init": {OpInit, argLabel},
	"mark": {OpMark, argLabel},

	"cset": {OpConst, argConst}, "real": {OpConst, argConst},
	"int": {OpConst, argConst}, "str": {OpConst, argConst},

	"field": {OpField, argField}, "keywd": {OpKeywd, argKeyword},
	"llist": {OpLlist, argInt}, "invoke": {OpInvoke, argInvoke},
	"var": {OpNone, argVar},
}
