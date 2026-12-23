package engine

import (
	"bytes"
	"fmt"
	"math/rand"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sqlRunners returns functions that run SQL text on a database: one that
// returns the error, and one that requires success.
func sqlRunners(t *testing.T, db *DB) (func(string) (SQLResult, error), func(string) SQLResult) {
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
	return execSQL, mustExecSQL
}

func TestCreateTableBuildsIndices(t *testing.T) {
	db := openFreshDB(t)
	execSQL, mustExecSQL := sqlRunners(t, db)

	// The example from the course text.
	mustExecSQL("create table t (a string, b string, c string, d string, primary key (a), index (b, c), index (c));")
	schema, err := db.GetSchema("t")
	require.Nil(t, err)
	assert.Equal(t, [][]int{{0}, {1, 2, 0}, {2, 0}}, schema.Indices)

	// An index that already holds the whole primary key gets nothing added.
	mustExecSQL("create table u (a int64, b int64, primary key (a, b), index (b, a));")
	schema, err = db.GetSchema("u")
	require.Nil(t, err)
	assert.Equal(t, [][]int{{0, 1}, {1, 0}}, schema.Indices)

	badTables := []string{
		"create table v (a int64, primary key (a), index (zzz));",           // unknown column
		"create table v (a int64, b int64, primary key (a), index (b, b));", // column twice
		"create table v (a int64, primary key (a), index ());",              // no columns
	}
	for _, sql := range badTables {
		_, err := execSQL(sql)
		assert.NotNil(t, err, sql)
	}
	_, err = db.GetSchema("v")
	assert.NotNil(t, err) // none of them was created
}

func TestIndexEntriesFollowTheRows(t *testing.T) {
	db := openFreshDB(t)
	_, mustExecSQL := sqlRunners(t, db)
	mustExecSQL("create table t (a int64, b int64, primary key (a), index (b));")
	schema, err := db.GetSchema("t")
	require.Nil(t, err)

	// countKeys counts the KV entries of one index of the table.
	countKeys := func(indexNo int) int {
		prefix := schema.keyPrefix(indexNo)
		count := 0
		iter, err := db.KV.Seek(prefix)
		for ; err == nil && iter.Valid() && bytes.HasPrefix(iter.Key(), prefix); err = iter.Next() {
			count++
		}
		require.Nil(t, err)
		return count
	}
	selectKeys := func(where string) []int64 {
		result := mustExecSQL("select a from t where " + where + ";")
		var keys []int64
		for _, row := range result.Values {
			keys = append(keys, row[0].I64)
		}
		return keys
	}

	mustExecSQL("insert into t values (1, 10);")
	mustExecSQL("insert into t values (2, 20);")
	assert.Equal(t, 2, countKeys(0))
	assert.Equal(t, 2, countKeys(1))

	// A duplicate insert changes nothing, in the index either.
	result := mustExecSQL("insert into t values (1, 99);")
	assert.Equal(t, 0, result.Updated)
	assert.Equal(t, 2, countKeys(1))
	assert.Empty(t, selectKeys("b = 99"))

	// Updating an indexed column moves the entry.
	result = mustExecSQL("update t set b = 11 where a = 1;")
	assert.Equal(t, 1, result.Updated)
	assert.Equal(t, 2, countKeys(1))
	assert.Empty(t, selectKeys("b = 10"))
	assert.Equal(t, []int64{1}, selectKeys("b = 11"))

	// An update that changes nothing writes nothing.
	result = mustExecSQL("update t set b = 11 where a = 1;")
	assert.Equal(t, 0, result.Updated)

	// Deleting a row removes its entries.
	result = mustExecSQL("delete from t where a = 2;")
	assert.Equal(t, 1, result.Updated)
	assert.Equal(t, 1, countKeys(0))
	assert.Equal(t, 1, countKeys(1))
	assert.Empty(t, selectKeys("b = 20"))

	// Upsert inserts a missing row, and replaces an existing one.
	changed, err := db.Upsert(&schema, Row{intCell(2), intCell(20)})
	assert.True(t, changed && err == nil)
	assert.Equal(t, 2, countKeys(1))

	changed, err = db.Upsert(&schema, Row{intCell(2), intCell(21)})
	assert.True(t, changed && err == nil)
	assert.Equal(t, 2, countKeys(1))
	assert.Equal(t, []int64{2}, selectKeys("b = 21"))
	assert.Empty(t, selectKeys("b = 20"))
}

// A crash in the middle of a change can leave index entries behind that do
// not match any row. Queries must skip them.
func TestIndexQueriesSkipStaleEntries(t *testing.T) {
	db := openFreshDB(t)
	_, mustExecSQL := sqlRunners(t, db)
	mustExecSQL("create table t (a int64, b int64, primary key (a), index (b));")
	mustExecSQL("insert into t values (1, 10);")
	schema, err := db.GetSchema("t")
	require.Nil(t, err)

	// One entry for a row that does not exist, and one with an outdated value.
	for _, row := range []Row{{intCell(5), intCell(10)}, {intCell(1), intCell(3)}} {
		_, err := db.KV.Set(row.EncodeKey(&schema, 1), nil)
		require.Nil(t, err)
	}

	result := mustExecSQL("select a, b from t where b >= 0;")
	assert.Equal(t, []Row{{intCell(1), intCell(10)}}, result.Values)

	result = mustExecSQL("select a, b from t where b = 3;")
	assert.Empty(t, result.Values)

	result = mustExecSQL("select a, b from t where b = 10;")
	assert.Equal(t, []Row{{intCell(1), intCell(10)}}, result.Values)
}

func TestMakeRangeChoosesTheBestIndex(t *testing.T) {
	schema := &Schema{
		Table:   "t",
		Cols:    []Column{{Name: "a", Type: TypeI64}, {Name: "b", Type: TypeI64}, {Name: "c", Type: TypeI64}},
		Indices: [][]int{{0}, {1, 0}, {2, 1, 0}}, // (a), (b, a), (c, b, a)
	}

	cases := []struct {
		cond      string
		wantIndex int
	}{
		{"a = 1", 0},
		{"b = 2", 1},
		{"b = 2 and a > 0", 1},      // prefix on b, then a: better than a alone
		{"c = 3 and b = 2", 2},      // a prefix of two columns
		{"c > 1", 2},                // only the third index starts with c
		{"a > 1 and b > 1", 0},      // a tie: the primary key wins
		{"a + 1 = 2", 0},            // nothing to narrow with
		{"b = 2 or a = 1", 0},       // an OR cannot be narrowed
	}
	for _, c := range cases {
		got := makeRange(schema, parseExprText(t, c.cond))
		assert.Equal(t, c.wantIndex, got.IndexNo, c.cond)
	}

	// The whole request for an index: equality, lower bound, upper bound.
	assert.Equal(t,
		RangeReq{IndexNo: 1, StartCmp: OP_GE, Start: []Cell{intCell(2)}, StopCmp: OP_LE, Stop: []Cell{intCell(2)}},
		*makeRange(schema, parseExprText(t, "b = 2")))
	assert.Equal(t,
		RangeReq{IndexNo: 1, StartCmp: OP_GE, Start: []Cell{intCell(2)}, StopCmp: OP_LE},
		*makeRange(schema, parseExprText(t, "b >= 2")))
	assert.Equal(t, // only an upper bound: downward
		RangeReq{IndexNo: 1, StartCmp: OP_LT, Start: []Cell{intCell(3)}, StopCmp: OP_GE},
		*makeRange(schema, parseExprText(t, "b < 3")))
}

// Random changes and queries, checked against a model. The queries use
// the primary key, each index, and a full scan.
func TestRandomIndexedOperationsMatchAModel(t *testing.T) {
	random := rand.New(rand.NewSource(5))
	db := openFreshDB(t)
	_, mustExecSQL := sqlRunners(t, db)
	mustExecSQL("create table t (a int64, b int64, c int64, primary key (a), index (b), index (c, b));")

	type values struct{ b, c int64 }
	model := map[int64]values{}

	conditions := []struct {
		where string
		match func(v values) bool
	}{
		{"a >= 0", func(v values) bool { return true }},
		{"b = 1", func(v values) bool { return v.b == 1 }},
		{"b >= 2", func(v values) bool { return v.b >= 2 }},
		{"b < 2", func(v values) bool { return v.b < 2 }},
		{"c = 1 and b >= 1", func(v values) bool { return v.c == 1 && v.b >= 1 }},
		{"c > 1", func(v values) bool { return v.c > 1 }},
		{"b = 0 or c = 3", func(v values) bool { return v.b == 0 || v.c == 3 }}, // a full scan
	}

	check := func(where string) {
		for _, condition := range conditions {
			var want []int64
			for a, v := range model {
				if condition.match(v) {
					want = append(want, a)
				}
			}
			sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })

			result := mustExecSQL("select a from t where " + condition.where + ";")
			var got []int64
			for _, row := range result.Values {
				got = append(got, row[0].I64)
			}
			sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })

			require.Equal(t, want, got, "%s: where %s", where, condition.where)
		}
	}

	for step := 0; step < 300; step++ {
		where := fmt.Sprintf("step %d", step)
		a, b, c := int64(random.Intn(10)), int64(random.Intn(4)), int64(random.Intn(4))

		switch random.Intn(3) {
		case 0:
			result := mustExecSQL(fmt.Sprintf("insert into t values (%d, %d, %d);", a, b, c))
			_, exists := model[a]
			require.Equal(t, rowsAffected(!exists), result.Updated, where)
			if !exists {
				model[a] = values{b, c}
			}

		case 1:
			result := mustExecSQL(fmt.Sprintf("update t set b = %d, c = %d where a = %d;", b, c, a))
			old, exists := model[a]
			require.Equal(t, rowsAffected(exists && old != values{b, c}), result.Updated, where)
			if exists {
				model[a] = values{b, c}
			}

		case 2:
			result := mustExecSQL(fmt.Sprintf("delete from t where a = %d;", a))
			_, exists := model[a]
			require.Equal(t, rowsAffected(exists), result.Updated, where)
			delete(model, a)
		}
		check(where)
	}
}