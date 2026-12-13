package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parseExprText parses a whole string as an expression.
func parseExprText(t *testing.T, text string) Expr {
	t.Helper()

	parser := NewParser(text)
	expr, err := parser.parseExpr()
	require.Nil(t, err, "input: %q", text)
	require.True(t, parser.isEnd(), "unparsed input left in %q", text)
	return expr
}

func TestExprParseOperandsAndChains(t *testing.T) {
	assert.Equal(t, "a", parseExprText(t, " a "))
	assert.Equal(t, &Cell{Type: TypeI64, I64: 7}, parseExprText(t, "7"))

	assert.Equal(t,
		&ExprBinOp{op: OP_ADD, left: "a", right: "b"},
		parseExprText(t, "a + b"))

	// a - b - c means (a - b) - c
	assert.Equal(t,
		&ExprBinOp{op: OP_SUB,
			left:  &ExprBinOp{op: OP_SUB, left: "a", right: "b"},
			right: "c"},
		parseExprText(t, "a - b - c"))

	assert.Equal(t,
		&ExprBinOp{op: OP_SUB,
			left:  &ExprBinOp{op: OP_ADD, left: "a", right: "b"},
			right: &Cell{Type: TypeI64, I64: 3}},
		parseExprText(t, "a + b - 3"))
}

func TestExprParseSpacingAndNegativeNumbers(t *testing.T) {
	assert.Equal(t, parseExprText(t, "a + b - 3"), parseExprText(t, "a+b-3"))

	// A minus sign directly in front of a number belongs to the number.
	assert.Equal(t,
		&ExprBinOp{op: OP_SUB, left: "a", right: &Cell{Type: TypeI64, I64: -3}},
		parseExprText(t, "a - -3"))
	assert.Equal(t,
		&Cell{Type: TypeI64, I64: -9223372036854775808},
		parseExprText(t, "-9223372036854775808"))

	// Strings are operands too.
	assert.Equal(t,
		&ExprBinOp{op: OP_ADD, left: "s", right: &Cell{Type: TypeStr, Str: []byte("x")}},
		parseExprText(t, "s + 'x'"))
}

func TestExprParsePriorityAndParentheses(t *testing.T) {
	// * binds tighter than +
	assert.Equal(t,
		&ExprBinOp{op: OP_ADD, left: "a", right: &ExprBinOp{op: OP_MUL, left: "b", right: "c"}},
		parseExprText(t, "a + b * c"))
	assert.Equal(t,
		&ExprBinOp{op: OP_SUB,
			left:  &ExprBinOp{op: OP_MUL, left: "a", right: "b"},
			right: &ExprBinOp{op: OP_DIV, left: "c", right: "d"}},
		parseExprText(t, "a * b - c / d"))

	// within one level, operators group to the left
	assert.Equal(t,
		&ExprBinOp{op: OP_DIV, left: &ExprBinOp{op: OP_MUL, left: "a", right: "b"}, right: "c"},
		parseExprText(t, "a * b / c"))

	// parentheses override priority
	assert.Equal(t,
		&ExprBinOp{op: OP_MUL, left: &ExprBinOp{op: OP_ADD, left: "a", right: "b"}, right: "c"},
		parseExprText(t, "(a + b) * c"))
	assert.Equal(t, parseExprText(t, "a + b"), parseExprText(t, "((a + b))"))
}

func TestExprParseAllOperators(t *testing.T) {
	// f or e and not d = a + b * -c, from the course text
	assert.Equal(t,
		&ExprBinOp{op: OP_OR, left: "f", right: &ExprBinOp{op: OP_AND,
			left: "e", right: &ExprUnOp{op: OP_NOT,
				kid: &ExprBinOp{op: OP_EQ,
					left: "d", right: &ExprBinOp{op: OP_ADD,
						left: "a", right: &ExprBinOp{op: OP_MUL,
							left: "b", right: &ExprUnOp{op: OP_NEG,
								kid: "c"}}}}}}},
		parseExprText(t, "f or e and not d = a + b * -c"))

	// prefix operators can repeat
	assert.Equal(t,
		&ExprUnOp{op: OP_NOT, kid: &ExprUnOp{op: OP_NOT, kid: "a"}},
		parseExprText(t, "not not a"))
	assert.Equal(t,
		&ExprBinOp{op: OP_MUL, left: &ExprUnOp{op: OP_NEG, kid: "a"}, right: "b"},
		parseExprText(t, "-a * b"))

	// every comparison operator, with and without spaces
	comparisons := map[string]ExprOp{
		"=": OP_EQ, "<>": OP_NE, "!=": OP_NE, "<": OP_LT, "<=": OP_LE, ">": OP_GT, ">=": OP_GE,
	}
	for text, op := range comparisons {
		expected := &ExprBinOp{op: op, left: "a", right: "b"}
		assert.Equal(t, expected, parseExprText(t, "a "+text+" b"), text)
		assert.Equal(t, expected, parseExprText(t, "a"+text+"b"), text)
	}

	// words must match as whole words: "notes" is a column, not "not es"
	assert.Equal(t,
		&ExprBinOp{op: OP_AND, left: "notes", right: "orders"},
		parseExprText(t, "notes and orders"))
}

func TestExprParseRejectsBadInput(t *testing.T) {
	badInputs := []string{
		"",       // nothing to parse
		"+",      // operator without operands
		"a +",    // missing right operand
		"a +* b", // two operators in a row
		"(a + b", // parenthesis never closed
		"()",     // empty parentheses
		"a and",  // missing right operand
		"not",    // missing operand
		"a = ",   // missing right operand
		"a - 'x", // unterminated string
	}
	for _, text := range badInputs {
		parser := NewParser(text)
		_, err := parser.parseExpr()
		assert.NotNil(t, err, "input: %q", text)
	}
}
