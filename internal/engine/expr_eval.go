package engine

import (
	"errors"
	"fmt"
	"slices"
)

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

	case *ExprBinOp:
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

// evalBinOp applies an operator to two already-computed operands, which
// must have the same type.
func evalBinOp(op ExprOp, left, right *Cell) (*Cell, error) {
	if left.Type != right.Type {
		return nil, fmt.Errorf("operator %s needs two operands of the same type", op)
	}

	switch left.Type {
	case TypeI64:
		return evalIntBinOp(op, left.I64, right.I64)
	case TypeStr:
		return evalStrBinOp(op, left.Str, right.Str)
	default:
		return nil, fmt.Errorf("operands have unknown type %d", left.Type)
	}
}

func evalIntBinOp(op ExprOp, left, right int64) (*Cell, error) {
	var result int64
	switch op {
	case OP_ADD:
		result = left + right
	case OP_SUB:
		result = left - right
	case OP_MUL:
		result = left * right
	case OP_DIV:
		if right == 0 {
			return nil, errors.New("division by zero")
		}
		result = left / right
	default:
		return nil, fmt.Errorf("operator %s is not supported on int64 values yet", op)
	}
	return &Cell{Type: TypeI64, I64: result}, nil
}

// evalStrBinOp supports only +, which joins two strings.
func evalStrBinOp(op ExprOp, left, right []byte) (*Cell, error) {
	if op != OP_ADD {
		return nil, fmt.Errorf("operator %s is not supported on strings (only + joins them)", op)
	}
	joined := append(slices.Clone(left), right...)
	return &Cell{Type: TypeStr, Str: joined}, nil
}