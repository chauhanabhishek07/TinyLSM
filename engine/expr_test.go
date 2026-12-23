package engine

import (
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func testEval(t *testing.T, schema *Schema, row Row, s string, expected Cell) {
	p := NewParser(s)
	expr, err := p.parseExpr()
	require.Nil(t, err)
	require.True(t, p.isEnd())

	out, err := evalExpr(schema, row, expr)
	require.Nil(t, err)
	assert.Equal(t, expected, *out)
}

func makeCell(v interface{}) Cell {
	switch val := v.(type) {
	case int:
		return Cell{Type: TypeI64, I64: int64(val)}
	case string:
		return Cell{Type: TypeStr, Str: []byte(val)}
	default:
		panic("unreachable")
	}
}

func makeRow(vs ...interface{}) (row Row) {
	for _, v := range vs {
		row = append(row, makeCell(v))
	}
	return row
}

func TestEval(t *testing.T) {
	schema := &Schema{
		Table: "t",
		Cols: []Column{
			{"a", TypeStr},
			{"b", TypeStr},
			{"c", TypeI64},
			{"d", TypeI64},
		},
		Indices: [][]int{{0}},
	}

	row := makeRow("A", "B", 3, 4)
	testEval(t, schema, row, "a + b", makeCell("AB"))
	testEval(t, schema, row, "c - d", makeCell(-1))
	testEval(t, schema, row, "c * d - d * c + d", makeCell(4))
	testEval(t, schema, row, "d or c and not d = c", makeCell(1))
}

func exprTestSchema() *Schema {
	return &Schema{
		Table: "t",
		Cols: []Column{
			{Name: "a", Type: TypeI64},
			{Name: "b", Type: TypeI64},
			{Name: "s", Type: TypeStr},
		},
		Indices: [][]int{{0}},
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
		"unknown column":            "nope",
		"division by zero":          &ExprBinOp{op: OP_DIV, left: "a", right: "b"},
		"mixed types":               &ExprBinOp{op: OP_ADD, left: "a", right: "s"},
		"comparing different types": &ExprBinOp{op: OP_EQ, left: "a", right: "s"},
		"minus on strings":          &ExprBinOp{op: OP_SUB, left: "s", right: "s"},
		"and on strings":            &ExprBinOp{op: OP_AND, left: "s", right: "s"},
		"negating a string":         &ExprUnOp{op: OP_NEG, kid: "s"},
		"unknown node type":         3.5,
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
