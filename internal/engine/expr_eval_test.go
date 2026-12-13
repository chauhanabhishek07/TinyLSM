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

	evaluate := func(text string) *Cell {
		result, err := evalExpr(schema, row, parseExprText(t, text))
		require.Nil(t, err, text)
		return result
	}

	assert.Equal(t, newI64Cell(12), evaluate("a + b - 3"))
	assert.Equal(t, newI64Cell(3), evaluate("a - b - 2")) // (10 - 5) - 2, not 10 - (5 - 2)
	assert.Equal(t, newI64Cell(53), evaluate("a * b + a / 3"))
	assert.Equal(t, newI64Cell(30), evaluate("(a + b) * 2"))
	assert.Equal(t, newI64Cell(-10), evaluate("-a"))
	assert.Equal(t, &Cell{Type: TypeStr, Str: []byte("abcd")}, evaluate("s + 'cd'"))
}

func TestEvalExprComparisonsAndLogic(t *testing.T) {
	schema := exprTestSchema()
	row := Row{intCell(10), intCell(5), strCell("ab")}

	evaluate := func(text string) int64 {
		result, err := evalExpr(schema, row, parseExprText(t, text))
		require.Nil(t, err, text)
		require.Equal(t, TypeI64, result.Type, text)
		return result.I64
	}

	assert.Equal(t, int64(1), evaluate("a > b"))
	assert.Equal(t, int64(0), evaluate("a < b"))
	assert.Equal(t, int64(1), evaluate("a = 10"))
	assert.Equal(t, int64(1), evaluate("a <> b"))
	assert.Equal(t, int64(1), evaluate("a >= 10 and b <= 5"))
	assert.Equal(t, int64(0), evaluate("a < b or b < 0"))
	assert.Equal(t, int64(1), evaluate("not a < b"))
	assert.Equal(t, int64(1), evaluate("s = 'ab'"))
	assert.Equal(t, int64(1), evaluate("s < 'b'")) // strings compare byte by byte
}

func TestEvalExprRejectsBadExpressions(t *testing.T) {
	schema := exprTestSchema()
	row := Row{intCell(10), intCell(0), strCell("ab")}

	badExprs := map[string]Expr{
		"unknown column":              "nope",
		"division by zero":            &ExprBinOp{op: OP_DIV, left: "a", right: "b"},
		"mixed types":                 &ExprBinOp{op: OP_ADD, left: "a", right: "s"},
		"comparing different types":   &ExprBinOp{op: OP_EQ, left: "a", right: "s"},
		"minus on strings":            &ExprBinOp{op: OP_SUB, left: "s", right: "s"},
		"and on strings":              &ExprBinOp{op: OP_AND, left: "s", right: "s"},
		"negating a string":           &ExprUnOp{op: OP_NEG, kid: "s"},
		"unknown node type":           3.5,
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