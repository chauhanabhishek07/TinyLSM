package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parseStmtText(t *testing.T, sql string) any {
	t.Helper()

	parser := NewParser(sql)
	stmt, err := parser.parseStmt()
	require.Nil(t, err, sql)
	require.True(t, parser.isEnd(), sql)
	return stmt
}

func TestParseWhereIsAnExpression(t *testing.T) {
	assert.Equal(t,
		&StmtSelect{
			table: "t",
			cols:  []Expr{"a"},
			cond:  &ExprBinOp{op: OP_GT, left: "c", right: newI64Cell(1)},
		},
		parseStmtText(t, "select a from t where c > 1;"))

	assert.Equal(t,
		&StmtUpdate{
			table: "t",
			cond: &ExprBinOp{op: OP_OR,
				left:  &ExprBinOp{op: OP_EQ, left: "b", right: newI64Cell(2)},
				right: &ExprBinOp{op: OP_EQ, left: "c", right: newI64Cell(3)}},
			value: []ExprAssign{{column: "a", expr: newI64Cell(1)}},
		},
		parseStmtText(t, "update t set a = 1 where b = 2 or c = 3;"))

	assert.Equal(t,
		&StmtDelete{
			table: "t",
			cond:  &ExprUnOp{op: OP_NOT, kid: &ExprBinOp{op: OP_EQ, left: "a", right: newI64Cell(1)}},
		},
		parseStmtText(t, "delete from t where not a = 1;"))
}

func TestParseWhereRejectsBadInput(t *testing.T) {
	badStatements := []string{
		"select a from t;",              // no WHERE
		"select a from t where a = 1",   // no semicolon
		"select a from t where ;",       // empty condition
		"delete from t where a = ;",     // incomplete condition
	}
	for _, sql := range badStatements {
		parser := NewParser(sql)
		_, err := parser.parseStmt()
		assert.NotNil(t, err, sql)
	}
}

func TestMatchAllEq(t *testing.T) {
	conditions, ok := matchAllEq(parseExprText(t, "a = 1 and b = 'x' and c = -2"), nil)
	require.True(t, ok)
	assert.Equal(t, []NamedCell{
		{column: "a", value: *newI64Cell(1)},
		{column: "b", value: Cell{Type: TypeStr, Str: []byte("x")}},
		{column: "c", value: *newI64Cell(-2)},
	}, conditions)

	notAllEq := []string{"a = 1 or b = 2", "a > 1", "a = b", "not a = 1", "a = 1 and b"}
	for _, text := range notAllEq {
		_, ok := matchAllEq(parseExprText(t, text), nil)
		assert.False(t, ok, text)
	}
}