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
		"select a from t;",            // no WHERE
		"select a from t where a = 1", // no semicolon
		"select a from t where ;",     // empty condition
		"delete from t where a = ;",   // incomplete condition
	}
	for _, sql := range badStatements {
		parser := NewParser(sql)
		_, err := parser.parseStmt()
		assert.NotNil(t, err, sql)
	}
}

func TestMakeRange(t *testing.T) {
	schema := &Schema{
		Table: "t",
		Cols: []Column{
			{Name: "a", Type: TypeI64},
			{Name: "b", Type: TypeStr},
			{Name: "v", Type: TypeI64},
		},
		Indices: [][]int{{0, 1}}, // (a, b)
	}
	wholeTable := RangeReq{StartCmp: OP_GE, StopCmp: OP_LE}

	cases := []struct {
		cond string
		want RangeReq
	}{
		{"a = 1",
			RangeReq{StartCmp: OP_GE, Start: []Cell{intCell(1)}, StopCmp: OP_LE, Stop: []Cell{intCell(1)}}},
		{"a = 1 and b = 'x'",
			RangeReq{StartCmp: OP_GE, Start: []Cell{intCell(1), strCell("x")}, StopCmp: OP_LE, Stop: []Cell{intCell(1), strCell("x")}}},
		{"(a, b) = (1, 'x')",
			RangeReq{StartCmp: OP_GE, Start: []Cell{intCell(1), strCell("x")}, StopCmp: OP_LE, Stop: []Cell{intCell(1), strCell("x")}}},
		{"a > 1",
			RangeReq{StartCmp: OP_GT, Start: []Cell{intCell(1)}, StopCmp: OP_LE}},
		{"a >= 1 and a < 5",
			RangeReq{StartCmp: OP_GE, Start: []Cell{intCell(1)}, StopCmp: OP_LT, Stop: []Cell{intCell(5)}}},
		{"5 > a", // turned around into: a < 5, which scans downward from 5
			RangeReq{StartCmp: OP_LT, Start: []Cell{intCell(5)}, StopCmp: OP_GE}},
		{"a = 1 and b > 'x'",
			RangeReq{StartCmp: OP_GT, Start: []Cell{intCell(1), strCell("x")}, StopCmp: OP_LE, Stop: []Cell{intCell(1)}}},
		{"(a, b) > (1, 'x')",
			RangeReq{StartCmp: OP_GT, Start: []Cell{intCell(1), strCell("x")}, StopCmp: OP_LE}},
		{"(a, b) <= (1, 'x')",
			RangeReq{StartCmp: OP_LE, Start: []Cell{intCell(1), strCell("x")}, StopCmp: OP_GE}},
		{"a > 1 and v = 5", // the non-key part is left to the row filter
			RangeReq{StartCmp: OP_GT, Start: []Cell{intCell(1)}, StopCmp: OP_LE}},
		{"a = 1 and b < 'x'",
			RangeReq{StartCmp: OP_LT, Start: []Cell{intCell(1), strCell("x")}, StopCmp: OP_GE, Stop: []Cell{intCell(1)}}},

		// Conditions that cannot narrow the scan get the whole table.
		{"b = 'x'", wholeTable}, // not the first key column
		{"v = 5", wholeTable},   // not a key column
		{"a = 1 or a = 2", wholeTable},
		{"not a = 1", wholeTable},
		{"a > 'x'", wholeTable}, // wrong type for the column
	}

	for _, c := range cases {
		got := makeRange(schema, parseExprText(t, c.cond))
		assert.Equal(t, c.want, *got, c.cond)
	}
}
