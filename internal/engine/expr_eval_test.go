package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func exprTestSchema() *Schema {
	return &Schema{
		Table: "t",
		Cols: []Column{
			{Name: "a", Type: TypeI64},
			{Name: "b", Type: TypeI64},
			{Name: "s", Type: TypeStr},
		},
		PKey: []int{0},
	}
}

func TestEvalExprArithmetic(t *testing.T) {
	schema := exprTestSchema()
	row := Row{intCell(10), intCell(5), strCell("ab")}

	evaluate := func(expr Expr) *Cell {
		result, err := evalExpr(schema, row, expr)
		require.Nil(t, err)
		return result
	}

	assert.Equal(t, &Cell{Type: TypeI64, I64: 12}, evaluate(parseAddExpr(t, "a + b - 3")))
	assert.Equal(t, &Cell{Type: TypeI64, I64: 3}, evaluate(parseAddExpr(t, "a - b - 2"))) // (10-5)-2, not 10-(5-2)

	product := &ExprBinOp{op: OP_MUL, left: "a", right: "b"}                       // 50
	quotient := &ExprBinOp{op: OP_DIV, left: "a", right: &Cell{Type: TypeI64, I64: 3}} // 3
	assert.Equal(t, &Cell{Type: TypeI64, I64: 53},
		evaluate(&ExprBinOp{op: OP_ADD, left: product, right: quotient}))

	// + joins strings
	assert.Equal(t, &Cell{Type: TypeStr, Str: []byte("abcd")},
		evaluate(&ExprBinOp{op: OP_ADD, left: "s", right: &Cell{Type: TypeStr, Str: []byte("cd")}}))
}

func TestEvalExprRejectsBadExpressions(t *testing.T) {
	schema := exprTestSchema()
	row := Row{intCell(10), intCell(0), strCell("ab")}

	badExprs := map[string]Expr{
		"unknown column":    "nope",
		"division by zero":  &ExprBinOp{op: OP_DIV, left: "a", right: "b"},
		"mixed types":       &ExprBinOp{op: OP_ADD, left: "a", right: "s"},
		"minus on strings":  &ExprBinOp{op: OP_SUB, left: "s", right: "s"},
		"comparison not yet": &ExprBinOp{op: OP_EQ, left: "a", right: "b"},
		"unknown node type": 3.5,
	}
	for name, expr := range badExprs {
		_, err := evalExpr(schema, row, expr)
		assert.NotNil(t, err, name)
	}

	// A row whose cell was never filled in has no value for that column.
	_, err := evalExpr(schema, schema.NewRow(), "a")
	assert.NotNil(t, err)
}

func TestEvalExprReturnsIndependentCells(t *testing.T) {
	schema := exprTestSchema()
	row := Row{intCell(10), intCell(5), strCell("ab")}
	constant := &Cell{Type: TypeI64, I64: 1}

	fromColumn, err := evalExpr(schema, row, "a")
	require.Nil(t, err)
	fromColumn.I64 = 99
	assert.Equal(t, int64(10), row[0].I64) // the row did not change

	fromConstant, err := evalExpr(schema, row, constant)
	require.Nil(t, err)
	fromConstant.I64 = 99
	assert.Equal(t, int64(1), constant.I64) // the expression did not change
}