package engine

import (
	"fmt"
	"strconv"
	"strings"
)

// Priority levels, lowest first. They match the parser functions and decide
// where parentheses are needed when an expression is written as text.
const (
	priorityOr = iota + 1
	priorityAnd
	priorityNot
	priorityCmp
	priorityAdd
	priorityMul
	priorityNeg
)

func binaryPriority(op ExprOp) int {
	switch op {
	case OP_OR:
		return priorityOr
	case OP_AND:
		return priorityAnd
	case OP_EQ, OP_NE, OP_LT, OP_LE, OP_GT, OP_GE:
		return priorityCmp
	case OP_ADD, OP_SUB:
		return priorityAdd
	case OP_MUL, OP_DIV:
		return priorityMul
	default:
		panic(fmt.Sprintf("operator %s is not a two-operand operator", op))
	}
}

// exprString writes an expression back as SQL text, adding parentheses only
// where the shape of the tree needs them. It is used for result headers.
func exprString(expr Expr) string {
	return formatExpr(expr, 0)
}

// columnHeaders returns the header of each result column of a SELECT.
func columnHeaders(exprs []Expr) []string {
	headers := make([]string, len(exprs))
	for i, expr := range exprs {
		headers[i] = exprString(expr)
	}
	return headers
}

// formatExpr writes expr. minPriority is the lowest priority that may
// appear here without parentheses.
func formatExpr(expr Expr, minPriority int) string {
	switch node := expr.(type) {
	case string:
		return node

	case *Cell:
		return formatConstant(node)

	case *ExprUnOp:
		priority, text := priorityNot, "not "
		if node.op == OP_NEG {
			priority, text = priorityNeg, "-"
		}

		kidText := formatExpr(node.kid, priority)
		if node.op == OP_NEG && strings.HasPrefix(kidText, "-") {
			kidText = " " + kidText // write "- -3", not "--3"
		}
		return parenthesizeIf(priority < minPriority, text+kidText)

	case *ExprBinOp:
		priority := binaryPriority(node.op)
		// Operators of one level group to the left, so only a right operand
		// of the same priority needs parentheses.
		text := formatExpr(node.left, priority) + " " + node.op.String() + " " + formatExpr(node.right, priority+1)
		return parenthesizeIf(priority < minPriority, text)
	case *ExprTuple:
		parts := make([]string, len(node.kids))
		for i, kid := range node.kids {
			parts[i] = formatExpr(kid, 0)
		}
		return "(" + strings.Join(parts, ", ") + ")"
	default:
		return fmt.Sprintf("<%T>", expr)
	}
}

func parenthesizeIf(needed bool, text string) string {
	if needed {
		return "(" + text + ")"
	}
	return text
}

// formatConstant writes a constant the way the parser reads it.
func formatConstant(cell *Cell) string {
	if cell.Type == TypeI64 {
		return strconv.FormatInt(cell.I64, 10)
	}
	escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(string(cell.Str))
	return "'" + escaped + "'"
}
