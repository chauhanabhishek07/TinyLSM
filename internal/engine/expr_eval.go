package engine

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"slices"
)

// There is no boolean type. Comparisons and logic produce int64 values:
// 1 for true and 0 for false. When a value is used as a condition, 0 is
// false and anything else is true.

// evalExpr computes the value of an expression for one row. It evaluates
// the sub-expressions first and then applies the operator, so it works
// from the leaves of the tree up to the root. The result is always a new
// cell, never a pointer into the row or the expression.
func evalExpr(schema *Schema, row Row, expr Expr) (*Cell, error) {
	switch node := expr.(type) {
	case string:
		return evalColumn(schema, row, node)

	case *Cell:
		constant := *node
		return &constant, nil

	case *ExprUnOp:
		operand, err := evalExpr(schema, row, node.kid)
		if err != nil {
			return nil, err
		}
		return evalUnOp(node.op, operand)

	case *ExprTuple:
		return nil, errors.New("a tuple can only be used on both sides of a comparison, as in (a, b) > (1, 2)")

	case *ExprBinOp:
		_, leftIsTuple := node.left.(*ExprTuple)
		_, rightIsTuple := node.right.(*ExprTuple)
		if leftIsTuple || rightIsTuple {
			return evalTupleComparison(schema, row, node)
		}
		left, err := evalExpr(schema, row, node.left)
		if err != nil {
			return nil, err
		}
		right, err := evalExpr(schema, row, node.right)
		if err != nil {
			return nil, err
		}
		return evalBinOp(node.op, left, right)

	default:
		return nil, fmt.Errorf("cannot evaluate an expression of type %T", expr)
	}
}

// evalColumn returns a copy of the cell of the named column.
func evalColumn(schema *Schema, row Row, name string) (*Cell, error) {
	colIndex := slices.IndexFunc(schema.Cols, func(column Column) bool {
		return column.Name == name
	})
	if colIndex < 0 {
		return nil, fmt.Errorf("unknown column %q", name)
	}

	hasValue := colIndex < len(row) && row[colIndex].Type == schema.Cols[colIndex].Type
	if !hasValue {
		return nil, fmt.Errorf("column %q has no value in this row", name)
	}

	cell := row[colIndex]
	return &cell, nil
}

// evalUnOp applies "-" or "not" to an already-computed operand.
func evalUnOp(op ExprOp, operand *Cell) (*Cell, error) {
	if operand.Type != TypeI64 {
		return nil, fmt.Errorf("operator %s needs an int64 operand", op)
	}

	switch op {
	case OP_NEG:
		return newI64Cell(-operand.I64), nil
	case OP_NOT:
		return newBoolCell(operand.I64 == 0), nil
	default:
		return nil, fmt.Errorf("operator %s is not a one-operand operator", op)
	}
}

// evalBinOp applies an operator to two already-computed operands, which
// must have the same type.
func evalBinOp(op ExprOp, left, right *Cell) (*Cell, error) {
	if left.Type != right.Type {
		return nil, fmt.Errorf("operator %s needs two operands of the same type", op)
	}

	switch op {
	case OP_ADD, OP_SUB, OP_MUL, OP_DIV:
		return evalArithmetic(op, left, right)
	case OP_EQ, OP_NE, OP_LT, OP_LE, OP_GT, OP_GE:
		return evalComparison(op, left, right)
	case OP_AND, OP_OR:
		return evalLogic(op, left, right)
	default:
		return nil, fmt.Errorf("operator %s is not a two-operand operator", op)
	}
}

func evalArithmetic(op ExprOp, left, right *Cell) (*Cell, error) {
	switch left.Type {
	case TypeI64:
		return evalIntArithmetic(op, left.I64, right.I64)
	case TypeStr:
		return evalStrArithmetic(op, left.Str, right.Str)
	default:
		return nil, fmt.Errorf("operands have unknown type %d", left.Type)
	}
}

func evalIntArithmetic(op ExprOp, left, right int64) (*Cell, error) {
	switch op {
	case OP_ADD:
		return newI64Cell(left + right), nil
	case OP_SUB:
		return newI64Cell(left - right), nil
	case OP_MUL:
		return newI64Cell(left * right), nil
	case OP_DIV:
		if right == 0 {
			return nil, errors.New("division by zero")
		}
		return newI64Cell(left / right), nil
	default:
		return nil, fmt.Errorf("operator %s is not arithmetic", op)
	}
}

// evalStrArithmetic supports only +, which joins two strings.
func evalStrArithmetic(op ExprOp, left, right []byte) (*Cell, error) {
	if op != OP_ADD {
		return nil, fmt.Errorf("operator %s is not supported on strings (only + joins them)", op)
	}
	joined := append(slices.Clone(left), right...)
	return &Cell{Type: TypeStr, Str: joined}, nil
}

// evalComparison compares two cells and returns 1 or 0.
func evalComparison(op ExprOp, left, right *Cell) (*Cell, error) {
	order, err := compareCells(left, right)
	if err != nil {
		return nil, err
	}
	holds, err := orderSatisfies(op, order)
	if err != nil {
		return nil, err
	}
	return newBoolCell(holds), nil
}

// compareCells compares two integers numerically or two strings byte by
// byte. The result is negative if left < right, zero if they are equal and
// positive if left > right.
func compareCells(left, right *Cell) (int, error) {
	if left.Type != right.Type {
		return 0, fmt.Errorf("cannot compare a %s with a %s", left.Type, right.Type)
	}

	switch left.Type {
	case TypeI64:
		return cmp.Compare(left.I64, right.I64), nil
	case TypeStr:
		return bytes.Compare(left.Str, right.Str), nil
	default:
		return 0, fmt.Errorf("cannot compare values of unknown type %d", left.Type)
	}
}

// orderSatisfies reports whether a comparison operator holds, given how
// the left side compares to the right side (see compareCells).
func orderSatisfies(op ExprOp, order int) (bool, error) {
	switch op {
	case OP_EQ:
		return order == 0, nil
	case OP_NE:
		return order != 0, nil
	case OP_LT:
		return order < 0, nil
	case OP_LE:
		return order <= 0, nil
	case OP_GT:
		return order > 0, nil
	case OP_GE:
		return order >= 0, nil
	default:
		return false, fmt.Errorf("operator %s is not a comparison", op)
	}
}

// evalTupleComparison compares two tuples element by element, like tuples
// in Python: the first pair that differs decides. "(a, b) > (1, 2)" is
// true when a > 1, or when a = 1 and b > 2.
func evalTupleComparison(schema *Schema, row Row, node *ExprBinOp) (*Cell, error) {
	left, leftIsTuple := node.left.(*ExprTuple)
	right, rightIsTuple := node.right.(*ExprTuple)
	if !leftIsTuple || !rightIsTuple {
		return nil, errors.New("a tuple can only be compared with another tuple")
	}
	if len(left.kids) != len(right.kids) {
		return nil, errors.New("tuples of different lengths cannot be compared")
	}

	order := 0
	for i := range left.kids {
		leftCell, err := evalExpr(schema, row, left.kids[i])
		if err != nil {
			return nil, err
		}
		rightCell, err := evalExpr(schema, row, right.kids[i])
		if err != nil {
			return nil, err
		}

		pairOrder, err := compareCells(leftCell, rightCell)
		if err != nil {
			return nil, err
		}
		if pairOrder != 0 {
			order = pairOrder
			break
		}
	}

	holds, err := orderSatisfies(node.op, order)
	if err != nil {
		return nil, err
	}
	return newBoolCell(holds), nil
}

// evalLogic applies "and" / "or" to two int64 operands, where 0 is false
// and anything else is true.
func evalLogic(op ExprOp, left, right *Cell) (*Cell, error) {
	if left.Type != TypeI64 {
		return nil, fmt.Errorf("operator %s needs int64 operands (0 is false, anything else is true)", op)
	}

	leftIsTrue, rightIsTrue := left.I64 != 0, right.I64 != 0
	if op == OP_AND {
		return newBoolCell(leftIsTrue && rightIsTrue), nil
	}
	return newBoolCell(leftIsTrue || rightIsTrue), nil
}

func newI64Cell(value int64) *Cell {
	return &Cell{Type: TypeI64, I64: value}
}

func newBoolCell(value bool) *Cell {
	if value {
		return newI64Cell(1)
	}
	return newI64Cell(0)
}
