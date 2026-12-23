package engine

import (
	"fmt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestParseName(t *testing.T) {
	p := NewParser(" a b0 _0_ 123 ")
	name, ok := p.tryName()
	assert.True(t, ok && name == "a")
	name, ok = p.tryName()
	assert.True(t, ok && name == "b0")
	name, ok = p.tryName()
	assert.True(t, ok && name == "_0_")
	_, ok = p.tryName()
	assert.False(t, ok)
}

func TestParseKeyword(t *testing.T) {
	p := NewParser(" select  HELLO ")
	assert.False(t, p.tryKeyword("sel"))
	assert.True(t, p.tryKeyword("SELECT"))
	assert.True(t, p.tryKeyword("hello") && p.isEnd())

	p = NewParser(" select  HELLO ")
	assert.False(t, p.tryKeyword("select", "hi"))
	assert.True(t, p.tryKeyword("select", "hello") && p.isEnd())
}

func testParseValue(t *testing.T, s string, ref Cell) {
	p := NewParser(s)
	out := Cell{}
	err := p.parseValue(&out)
	assert.Nil(t, err)
	assert.True(t, p.isEnd())
	assert.Equal(t, ref, out)
}

func TestParseValue(t *testing.T) {
	testParseValue(t, " -123 ", Cell{Type: TypeI64, I64: -123})
	testParseValue(t, ` 'abc\'\"d' `, Cell{Type: TypeStr, Str: []byte("abc'\"d")})
	testParseValue(t, ` "abc\'\"d" `, Cell{Type: TypeStr, Str: []byte("abc'\"d")})
}

func testParseStmt(t *testing.T, s string, ref interface{}) {
	p := NewParser(s)
	out, err := p.parseStmt()
	assert.Nil(t, err)
	assert.True(t, p.isEnd())
	assert.Equal(t, ref, out)
}

func TestParseStmt(t *testing.T) {
	var stmt interface{}
	s := "select a from t where c=1;"
	stmt = &StmtSelect{
		table: "t",
		cols:  []interface{}{"a"},
		cond:  &ExprBinOp{op: OP_EQ, left: "c", right: &Cell{Type: TypeI64, I64: 1}},
	}
	testParseStmt(t, s, stmt)

	s = "select a,b_02 from T where c=1 and d='e';"
	stmt = &StmtSelect{
		table: "T",
		cols:  []interface{}{"a", "b_02"},
		cond: &ExprBinOp{op: OP_AND,
			left:  &ExprBinOp{op: OP_EQ, left: "c", right: &Cell{Type: TypeI64, I64: 1}},
			right: &ExprBinOp{op: OP_EQ, left: "d", right: &Cell{Type: TypeStr, Str: []byte("e")}},
		},
	}
	testParseStmt(t, s, stmt)

	s = "select a, b_02 from T where c = 1 and d = 'e' ; "
	testParseStmt(t, s, stmt)

	s = "create table t (a string, b int64, primary key (b));"
	stmt = &StmtCreatTable{
		table: "t",
		cols:  []Column{{"a", TypeStr}, {"b", TypeI64}},
		pkey:  []string{"b"},
	}
	testParseStmt(t, s, stmt)

	s = "insert into t values (1, 'hi');"
	stmt = &StmtInsert{
		table: "t",
		value: []Cell{{Type: TypeI64, I64: 1}, {Type: TypeStr, Str: []byte("hi")}},
	}
	testParseStmt(t, s, stmt)

	s = "update t set a = 1, b = 2 where c = 3 and d = 4;"
	stmt = &StmtUpdate{
		table: "t",
		value: []ExprAssign{{"a", &Cell{Type: TypeI64, I64: 1}}, {"b", &Cell{Type: TypeI64, I64: 2}}},
		cond: &ExprBinOp{op: OP_AND,
			left:  &ExprBinOp{op: OP_EQ, left: "c", right: &Cell{Type: TypeI64, I64: 3}},
			right: &ExprBinOp{op: OP_EQ, left: "d", right: &Cell{Type: TypeI64, I64: 4}},
		},
	}
	testParseStmt(t, s, stmt)

	s = "delete from t where c = 3 and d = 4;"
	stmt = &StmtDelete{
		table: "t",
		cond: &ExprBinOp{op: OP_AND,
			left:  &ExprBinOp{op: OP_EQ, left: "c", right: &Cell{Type: TypeI64, I64: 3}},
			right: &ExprBinOp{op: OP_EQ, left: "d", right: &Cell{Type: TypeI64, I64: 4}},
		},
	}
	testParseStmt(t, s, stmt)

	s = "delete from t where (c, d) >= (3, 4);"
	stmt = &StmtDelete{
		table: "t",
		cond: &ExprBinOp{op: OP_GE,
			left:  &ExprTuple{kids: []interface{}{"c", "d"}},
			right: &ExprTuple{kids: []interface{}{&Cell{Type: TypeI64, I64: 3}, &Cell{Type: TypeI64, I64: 4}}},
		},
	}
	testParseStmt(t, s, stmt)
}

func testParseExpr(t *testing.T, s string, expr interface{}) {
	p := NewParser(s)
	out, err := p.parseExpr()
	require.Nil(t, err)
	assert.Equal(t, expr, out)
	assert.True(t, p.isEnd())
}

func TestParseExpr(t *testing.T) {
	var expr interface{}

	testParseExpr(t, "a", "a")
	testParseExpr(t, "(a)", "a")
	testParseExpr(t, "1", &Cell{Type: TypeI64, I64: 1})

	s := "a + 1"
	expr = &ExprBinOp{op: OP_ADD, left: "a", right: &Cell{Type: TypeI64, I64: 1}}
	testParseExpr(t, s, expr)

	s = "a + 1 - b"
	expr = &ExprBinOp{op: OP_SUB,
		left:  &ExprBinOp{op: OP_ADD, left: "a", right: &Cell{Type: TypeI64, I64: 1}},
		right: "b",
	}
	testParseExpr(t, s, expr)

	s = "a + b * c"
	expr = &ExprBinOp{op: OP_ADD,
		left:  "a",
		right: &ExprBinOp{op: OP_MUL, left: "b", right: "c"},
	}
	testParseExpr(t, s, expr)

	s = "(a * b)"
	expr = &ExprBinOp{op: OP_MUL, left: "a", right: "b"}
	testParseExpr(t, s, expr)

	s = "(a + b) / c"
	expr = &ExprBinOp{op: OP_DIV,
		left:  &ExprBinOp{op: OP_ADD, left: "a", right: "b"},
		right: "c",
	}
	testParseExpr(t, s, expr)

	s = "f or e and not d = a + b * -c"
	expr = &ExprBinOp{op: OP_OR,
		left: "f", right: &ExprBinOp{op: OP_AND,
			left: "e", right: &ExprUnOp{op: OP_NOT,
				kid: &ExprBinOp{op: OP_EQ,
					left: "d", right: &ExprBinOp{op: OP_ADD,
						left: "a", right: &ExprBinOp{op: OP_MUL,
							left: "b", right: &ExprUnOp{op: OP_NEG,
								kid: "c"}}}}}}}
	testParseExpr(t, s, expr)

	s = "not not - - a"
	expr = &ExprUnOp{op: OP_NOT,
		kid: &ExprUnOp{op: OP_NOT,
			kid: &ExprUnOp{op: OP_NEG,
				kid: &ExprUnOp{op: OP_NEG,
					kid: "a"}}}}
	testParseExpr(t, s, expr)
}

func TestSQLExpressionsInSelectAndUpdate(t *testing.T) {
	db := openFreshDB(t)

	execSQL := func(sql string) (SQLResult, error) {
		parser := NewParser(sql)
		stmt, err := parser.parseStmt()
		require.Nil(t, err, sql)
		return db.ExecStmt(stmt)
	}
	mustExecSQL := func(sql string) SQLResult {
		result, err := execSQL(sql)
		require.Nil(t, err, sql)
		return result
	}

	mustExecSQL("create table t (d int64, a int64, b int64, c int64, name string, primary key (d));")
	mustExecSQL("insert into t values (123, 10, 3, 100, 'bob');")

	// SELECT computes expressions; the headers are the expressions as text.
	result := mustExecSQL("select a * 4 - b, d + c, name + '!' from t where d = 123;")
	assert.Equal(t, []string{"a * 4 - b", "d + c", "name + '!'"}, result.Header)
	assert.Equal(t, []Row{{intCell(37), intCell(223), strCell("bob!")}}, result.Values)

	// In UPDATE every right-hand side sees the OLD row: b gets the old a.
	result = mustExecSQL("update t set a = a - b, b = a, c = d + c where d = 123;")
	assert.Equal(t, 1, result.Updated)
	result = mustExecSQL("select a, b, c from t where d = 123;")
	assert.Equal(t, []Row{{intCell(7), intCell(10), intCell(223)}}, result.Values)

	// A row that does not exist gives no values.
	result = mustExecSQL("select a from t where d = 1;")
	assert.Empty(t, result.Values)

	badStatements := []string{
		"select nope from t where d = 123;",     // unknown column
		"select nope from t where d = 999;",     // unknown column, even if the row is missing
		"select a + name from t where d = 123;", // int64 + string
		"update t set name = a where d = 123;",  // an int64 value for a string column
		"update t set d = 1 where d = 123;",     // the primary key cannot change
		"update t set a = a / 0 where d = 123;", // division by zero
	}
	for _, sql := range badStatements {
		_, err := execSQL(sql)
		assert.NotNil(t, err, sql)
	}

	// None of the failed updates changed the row.
	result = mustExecSQL("select a, b, c from t where d = 123;")
	assert.Equal(t, []Row{{intCell(7), intCell(10), intCell(223)}}, result.Values)
}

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

// keysOf writes the first two columns of each row as text, like "2x".
func keysOf(rows []Row) []string {
	var keys []string
	for _, row := range rows {
		keys = append(keys, fmt.Sprintf("%d%s", row[0].I64, row[1].Str))
	}
	return keys
}

func TestSQLRangeQueries(t *testing.T) {
	db := openFreshDB(t)

	execSQL := func(sql string) (SQLResult, error) {
		parser := NewParser(sql)
		stmt, err := parser.parseStmt()
		require.Nil(t, err, sql)
		return db.ExecStmt(stmt)
	}
	mustExecSQL := func(sql string) SQLResult {
		result, err := execSQL(sql)
		require.Nil(t, err, sql)
		return result
	}

	mustExecSQL("create table t (a int64, b string, v int64, primary key (a, b));")
	for _, row := range []string{
		"(1, 'x', 10)", "(1, 'y', 11)", "(2, 'x', 20)", "(2, 'y', 21)", "(3, 'x', 30)", "(3, 'y', 31)",
	} {
		mustExecSQL("insert into t values " + row + ";")
	}

	queries := []struct {
		where string
		want  []string
	}{
		{"a > 1", []string{"2x", "2y", "3x", "3y"}},
		{"a = 2", []string{"2x", "2y"}},
		{"2 < a", []string{"3x", "3y"}},
		{"a > 1 and a < 3", []string{"2x", "2y"}},
		{"(a, b) > (1, 'y')", []string{"2x", "2y", "3x", "3y"}},
		{"(a, b) <= (2, 'x')", []string{"2x", "1y", "1x"}},
		{"a <= 2", []string{"2y", "2x", "1y", "1x"}},
		{"a = 3 and b < 'y'", []string{"3x"}},
		{"a = 2 and b > 'x'", []string{"2y"}},
		{"a = 3 and b = 'y'", []string{"3y"}},
		{"a >= 2 and v > 21", []string{"3x", "3y"}}, // range on the key, filter on v
		{"v = 11", []string{"1y"}},                  // no key condition: full scan
		{"a = 1 or a = 3", []string{"1x", "1y", "3x", "3y"}},
		{"not a = 2", []string{"1x", "1y", "3x", "3y"}},
		{"a > 10", nil},
	}
	for _, query := range queries {
		result := mustExecSQL("select a, b from t where " + query.where + ";")
		assert.Equal(t, query.want, keysOf(result.Values), query.where)
	}

	// UPDATE and DELETE use the same range scan.
	result := mustExecSQL("update t set v = v + 1 where a = 3;")
	assert.Equal(t, 2, result.Updated)
	result = mustExecSQL("select v from t where a = 3;")
	assert.Equal(t, []Row{{intCell(31)}, {intCell(32)}}, result.Values)

	// An error while computing the new rows leaves every row unchanged.
	_, err := execSQL("update t set v = 100 / (a - 2) where a >= 1;")
	assert.NotNil(t, err)
	result = mustExecSQL("select v from t where a > 0;")
	assert.Equal(t,
		[]Row{{intCell(10)}, {intCell(11)}, {intCell(20)}, {intCell(21)}, {intCell(31)}, {intCell(32)}},
		result.Values)

	result = mustExecSQL("delete from t where a < 2;")
	assert.Equal(t, 2, result.Updated)
	result = mustExecSQL("select a, b from t where a > 0;")
	assert.Equal(t, []string{"2x", "2y", "3x", "3y"}, keysOf(result.Values))

	// Bad conditions are errors.
	badQueries := []string{
		"select a from t where zzz = 1;", // unknown column
		"select a from t where b;",       // a string is not a condition
		"select a from t where (a, b);",  // a tuple on its own
	}
	for _, sql := range badQueries {
		_, err := execSQL(sql)
		assert.NotNil(t, err, sql)
	}
}
