package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Writing an expression as text and parsing it again must give the same tree.
func TestExprStringRoundTrips(t *testing.T) {
	texts := []string{
		"a + b * c",
		"(a + b) * c",
		"a - (b - c)",
		"a - b - c",
		"f or e and not d = a + b * -c",
		"not (a or b)",
		"-(a + b) * 2",
		"a - -3",
		`a <> 'it\'s'`,
	}
	for _, text := range texts {
		tree := parseExprText(t, text)
		printed := exprString(tree)
		assert.Equal(t, tree, parseExprText(t, printed), "%q was printed as %q", text, printed)
	}
}

func TestExprStringOnlyAddsNeededParentheses(t *testing.T) {
	assert.Equal(t, "a * 4 - b", exprString(parseExprText(t, "(a * 4) - b")))
	assert.Equal(t, "(a - b) * 4", exprString(parseExprText(t, "(a - b) * 4")))
	assert.Equal(t, "a - (b - c)", exprString(parseExprText(t, "a - (b - c)")))
}
