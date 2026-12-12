package engine

import "fmt"

// ExprOp identifies an operator in an expression. The numbers are
// arbitrary; only the names matter.
type ExprOp uint8

const (
	OP_ADD ExprOp = 1  // +
	OP_SUB ExprOp = 2  // -
	OP_MUL ExprOp = 3  // *
	OP_DIV ExprOp = 4  // /
	OP_EQ  ExprOp = 5  // =
	OP_AND ExprOp = 10 // and
	OP_LE  ExprOp = 12 // <=
	OP_GE  ExprOp = 13 // >=
	OP_LT  ExprOp = 14 // <
	OP_GT  ExprOp = 15 // >
)

// String returns the operator as written in SQL, for error messages.
func (op ExprOp) String() string {
	switch op {
	case OP_ADD:
		return "+"
	case OP_SUB:
		return "-"
	case OP_MUL:
		return "*"
	case OP_DIV:
		return "/"
	case OP_EQ:
		return "="
	case OP_AND:
		return "and"
	case OP_LE:
		return "<="
	case OP_GE:
		return ">="
	case OP_LT:
		return "<"
	case OP_GT:
		return ">"
	default:
		return fmt.Sprintf("operator#%d", uint8(op))
	}
}

// isOrderingComparison reports whether op is one of <=, >=, <, >, the
// comparisons a range query can start or stop at.
func (op ExprOp) isOrderingComparison() bool {
	switch op {
	case OP_LE, OP_GE, OP_LT, OP_GT:
		return true
	}
	return false
}

// Expr is an expression tree. It is one of:
//
//	string       a column name
//	*Cell        a constant value
//	*ExprBinOp   an operator applied to two sub-expressions
type Expr = any

// ExprBinOp applies an operator to a left and a right operand, each of
// which is itself an Expr. For example, "a + b - 3" is:
//
//	&ExprBinOp{op: OP_SUB,
//	    left:  &ExprBinOp{op: OP_ADD, left: "a", right: "b"},
//	    right: &Cell{Type: TypeI64, I64: 3}}
type ExprBinOp struct {
	op    ExprOp
	left  Expr
	right Expr
}