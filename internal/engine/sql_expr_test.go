package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
		"select nope from t where d = 123;",         // unknown column
		"select nope from t where d = 999;",         // unknown column, even if the row is missing
		"select a + name from t where d = 123;",     // int64 + string
		"update t set name = a where d = 123;",      // an int64 value for a string column
		"update t set d = 1 where d = 123;",         // the primary key cannot change
		"update t set a = a / 0 where d = 123;",     // division by zero
	}
	for _, sql := range badStatements {
		_, err := execSQL(sql)
		assert.NotNil(t, err, sql)
	}

	// None of the failed updates changed the row.
	result = mustExecSQL("select a, b, c from t where d = 123;")
	assert.Equal(t, []Row{{intCell(7), intCell(10), intCell(223)}}, result.Values)
}