package engine

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
