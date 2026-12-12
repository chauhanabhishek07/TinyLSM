package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parseAddExpr parses a whole string as an expression.
func parseAddExpr(t *testing.T, text string) Expr {
	t.Helper()

	parser := NewParser(text)
	expr, err := parser.parseAdd()
	require.Nil(t, err, "input: %q", text)
	require.True(t, parser.isEnd(), "unparsed input left in %q", text)
	return expr
}

func TestExprParseOperandsAndChains(t *testing.T) {
	assert.Equal(t, "a", parseAddExpr(t, " a "))
	assert.Equal(t, &Cell{Type: TypeI64, I64: 7}, parseAddExpr(t, "7"))

	assert.Equal(t,
		&ExprBinOp{op: OP_ADD, left: "a", right: "b"},
		parseAddExpr(t, "a + b"))

	// a - b - c means (a - b) - c
	assert.Equal(t,
		&ExprBinOp{op: OP_SUB,
			left:  &ExprBinOp{op: OP_SUB, left: "a", right: "b"},
			right: "c"},
		parseAddExpr(t, "a - b - c"))

	// a + b - 3 from the course text
	assert.Equal(t,
		&ExprBinOp{op: OP_SUB,
			left:  &ExprBinOp{op: OP_ADD, left: "a", right: "b"},
			right: &Cell{Type: TypeI64, I64: 3}},
		parseAddExpr(t, "a + b - 3"))
}

func TestExprParseSpacingAndNegativeNumbers(t *testing.T) {
	assert.Equal(t, parseAddExpr(t, "a + b - 3"), parseAddExpr(t, "a+b-3"))

	// A minus sign in front of a number belongs to the number.
	assert.Equal(t,
		&ExprBinOp{op: OP_SUB, left: "a", right: &Cell{Type: TypeI64, I64: -3}},
		parseAddExpr(t, "a - -3"))

	// String constants are operands too.
	assert.Equal(t,
		&ExprBinOp{op: OP_ADD, left: "s", right: &Cell{Type: TypeStr, Str: []byte("x")}},
		parseAddExpr(t, "s + 'x'"))
}

func TestExprParseRejectsBadInput(t *testing.T) {
	badInputs := []string{
		"",        // nothing to parse
		"+",       // operator without operands
		"a +",     // missing right operand
		"a + ( b", // parentheses are not supported yet
		"a - 'x",  // unterminated string
	}
	for _, text := range badInputs {
		parser := NewParser(text)
		_, err := parser.parseAdd()
		assert.NotNil(t, err, "input: %q", text)
	}
}