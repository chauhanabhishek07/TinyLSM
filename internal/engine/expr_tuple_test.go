package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExprParseTuples(t *testing.T) {
	assert.Equal(t,
		&ExprBinOp{op: OP_GT,
			left:  &ExprTuple{kids: []Expr{"a", "b"}},
			right: &ExprTuple{kids: []Expr{newI64Cell(123), newI64Cell(0)}}},
		parseExprText(t, "(a, b) > (123, 0)"))

	// one expression in parentheses is not a tuple
	assert.Equal(t, "a", parseExprText(t, "(a)"))
	assert.Equal(t, &ExprBinOp{op: OP_ADD, left: "a", right: "b"}, parseExprText(t, "(a + b)"))

	// elements can be expressions
	assert.Equal(t,
		&ExprTuple{kids: []Expr{&ExprBinOp{op: OP_ADD, left: "a", right: newI64Cell(1)}, "b"}},
		parseExprText(t, "(a + 1, b)"))

	for _, text := range []string{"(a, b", "(a,)", "(, b)", "(a b)"} {
		parser := NewParser(text)
		_, err := parser.parseExpr()
		assert.NotNil(t, err, text)
	}
}

func TestExprStringWithTuples(t *testing.T) {
	tree := parseExprText(t, "(a, b) > (1, 'x')")
	assert.Equal(t, "(a, b) > (1, 'x')", exprString(tree))
	assert.Equal(t, tree, parseExprText(t, exprString(tree)))
}

func TestEvalTupleComparison(t *testing.T) {
	schema := exprTestSchema()
	row := Row{intCell(10), intCell(5), strCell("ab")}

	evaluate := func(text string) int64 {
		result, err := evalExpr(schema, row, parseExprText(t, text))
		require.Nil(t, err, text)
		return result.I64
	}

	assert.Equal(t, int64(1), evaluate("(a, b) > (10, 4)")) // a equal, then 5 > 4
	assert.Equal(t, int64(0), evaluate("(a, b) > (10, 5)")) // all equal
	assert.Equal(t, int64(1), evaluate("(a, b) >= (10, 5)"))
	assert.Equal(t, int64(1), evaluate("(a, b) < (11, 0)"))    // the first element decides
	assert.Equal(t, int64(1), evaluate("(a, s) = (10, 'ab')")) // elements may have different types
	assert.Equal(t, int64(1), evaluate("(a, b) <> (10, 6)"))

	// This is NOT the same as "a > 9 and b > 100": the first element decides.
	assert.Equal(t, int64(1), evaluate("(a, b) > (9, 100)"))
	assert.Equal(t, int64(0), evaluate("a > 9 and b > 100"))

	badExprs := []string{
		"(a, b) > 1",         // tuple against a number
		"(a, b) > (1, 2, 3)", // different lengths
		"(a, b) + (1, 2)",    // not a comparison
		"(a, b)",             // a tuple on its own
	}
	for _, text := range badExprs {
		_, err := evalExpr(schema, row, parseExprText(t, text))
		assert.NotNil(t, err, text)
	}
}
