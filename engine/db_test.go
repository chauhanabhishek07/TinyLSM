package engine

import (
	"bytes"
	"fmt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"math/rand"
	"os"
	"slices"
	"sort"
	"testing"
)

func TestTableByPKey(t *testing.T) {
	db := DB{}
	db.KV.Options.Dirpath = "test_db"
	defer os.RemoveAll(db.KV.Options.Dirpath)

	os.RemoveAll(db.KV.Options.Dirpath)
	err := db.Open()
	assert.Nil(t, err)
	defer db.Close()

	schema := &Schema{
		Table: "link",
		Cols: []Column{
			{Name: "time", Type: TypeI64},
			{Name: "src", Type: TypeStr},
			{Name: "dst", Type: TypeStr},
		},
		Indices: [][]int{{1, 2}}, // (src, dst)
	}

	row := Row{
		Cell{Type: TypeI64, I64: 123},
		Cell{Type: TypeStr, Str: []byte("a")},
		Cell{Type: TypeStr, Str: []byte("b")},
	}
	ok, err := db.Select(schema, row)
	assert.True(t, !ok && err == nil)

	updated, err := db.Insert(schema, row)
	assert.True(t, updated && err == nil)

	out := Row{
		Cell{},
		Cell{Type: TypeStr, Str: []byte("a")},
		Cell{Type: TypeStr, Str: []byte("b")},
	}
	ok, err = db.Select(schema, out)
	assert.True(t, ok && err == nil)
	assert.Equal(t, row, out)

	row[0].I64 = 456
	updated, err = db.Update(schema, row)
	assert.True(t, updated && err == nil)

	ok, err = db.Select(schema, out)
	assert.True(t, ok && err == nil)
	assert.Equal(t, row, out)

	deleted, err := db.Delete(schema, row)
	assert.True(t, deleted && err == nil)

	ok, err = db.Select(schema, row)
	assert.True(t, !ok && err == nil)
}

func parseStmt(t *testing.T, s string) interface{} {
	p := NewParser(s)
	stmt, err := p.parseStmt()
	require.Nil(t, err)
	return stmt
}

func TestSQLByPKey(t *testing.T) {
	db := DB{}
	db.KV.Options.Dirpath = "test_db"
	defer os.RemoveAll(db.KV.Options.Dirpath)

	os.RemoveAll(db.KV.Options.Dirpath)
	err := db.Open()
	assert.Nil(t, err)
	defer db.Close()

	s := "create table link (time int64, src string, dst string, primary key (src, dst));"
	_, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)

	s = "insert into link values (123, 'bob', 'alice');"
	r, err := db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, 1, r.Updated)

	s = "select time from link where dst = 'alice' and src = 'bob';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{{Cell{Type: TypeI64, I64: 123}}}, r.Values)

	s = "update link set time = 456 where dst = 'alice' and src = 'bob';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, 1, r.Updated)

	s = "select time from link where dst = 'alice' and src = 'bob';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{{Cell{Type: TypeI64, I64: 456}}}, r.Values)

	s = "insert into link values (123, 'cde', 'fgh');"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, 1, r.Updated)

	s = "select time from link where src >= 'b';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{{makeCell(456)}, {makeCell(123)}}, r.Values)

	s = "select time from link where 'b' <= src;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{{makeCell(456)}, {makeCell(123)}}, r.Values)

	s = "select time from link where src <= 'z';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{{makeCell(123)}, {makeCell(456)}}, r.Values)

	s = "select time from link where 'cde' > src;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{{makeCell(456)}}, r.Values)

	s = "select time from link where (src, dst) >= ('bob', 'alice');"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{{makeCell(456)}, {makeCell(123)}}, r.Values)

	s = "select time from link where (src, dst) >= ('bob', 'alicf');"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{{makeCell(123)}}, r.Values)

	// reopen
	err = db.Close()
	require.Nil(t, err)
	db = DB{}
	db.KV.Options.Dirpath = "test_db"
	err = db.Open()
	require.Nil(t, err)

	s = "delete from link where src = 'bob' and dst = 'alice';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, 1, r.Updated)

	s = "select time from link where dst = 'alice' and src = 'bob';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, 0, len(r.Values))
}

func TestIterByPKey(t *testing.T) {
	db := DB{}
	db.KV.Options.Dirpath = "test_db"
	defer os.RemoveAll(db.KV.Options.Dirpath)

	os.RemoveAll(db.KV.Options.Dirpath)
	err := db.Open()
	assert.Nil(t, err)
	defer db.Close()

	schema := &Schema{
		Table: "t",
		Cols: []Column{
			{Name: "k", Type: TypeI64},
			{Name: "v", Type: TypeI64},
		},
		Indices: [][]int{{0}},
	}

	N := int64(10)
	sorted := []int64{}
	for i := int64(0); i < N; i += 2 {
		sorted = append(sorted, i)
		row := Row{
			Cell{Type: TypeI64, I64: i},
			Cell{Type: TypeI64, I64: i},
		}
		updated, err := db.Insert(schema, row)
		require.True(t, updated && err == nil)
	}

	tx := db.NewTX()
	for i := int64(-1); i < N+1; i++ {
		row := Row{
			Cell{Type: TypeI64, I64: i},
			Cell{},
		}

		out := []int64{}
		iter, err := tx.Seek(schema, row)
		for ; err == nil && iter.Valid(); err = iter.Next() {
			out = append(out, iter.Row()[1].I64)
		}
		require.Nil(t, err)

		expected := []int64{}
		for j := i; j < N; j++ {
			if j >= 0 && j%2 == 0 {
				expected = append(expected, j)
			}
		}
		assert.Equal(t, expected, out)
	}

	drainIter := func(req *RangeReq) (out []int64) {
		iter, err := tx.Range(schema, req)
		for ; err == nil && iter.Valid(); err = iter.Next() {
			out = append(out, iter.Row()[1].I64)
		}
		require.Nil(t, err)
		return
	}
	testReq := func(req *RangeReq, i int64, j int64, desc bool) {
		out := drainIter(req)
		expected := rangeQuery(sorted, i, j, desc)
		require.Equal(t, expected, out)
	}
	tx.Abort()

	for i := int64(-1); i < N+1; i++ {
		for j := int64(-1); j < N+1; j++ {
			req := &RangeReq{
				StartCmp: OP_GE,
				StopCmp:  OP_LE,
				Start:    []Cell{{Type: TypeI64, I64: i}},
				Stop:     []Cell{{Type: TypeI64, I64: j}},
			}
			testReq(req, i, j, false)

			req = &RangeReq{
				StartCmp: OP_LE,
				StopCmp:  OP_GE,
				Start:    []Cell{{Type: TypeI64, I64: i}},
				Stop:     []Cell{{Type: TypeI64, I64: j}},
			}
			testReq(req, i, j, true)

			req = &RangeReq{
				StartCmp: OP_GT,
				StopCmp:  OP_LT,
				Start:    []Cell{{Type: TypeI64, I64: i}},
				Stop:     []Cell{{Type: TypeI64, I64: j}},
			}
			testReq(req, i+1, j-1, false)

			req = &RangeReq{
				StartCmp: OP_LT,
				StopCmp:  OP_GT,
				Start:    []Cell{{Type: TypeI64, I64: i}},
				Stop:     []Cell{{Type: TypeI64, I64: j}},
			}
			testReq(req, i-1, j+1, true)
		}
	}

	for i := int64(-1); i < N+1; i++ {
		req := &RangeReq{
			StartCmp: OP_GE,
			StopCmp:  OP_LE,
			Start:    []Cell{{Type: TypeI64, I64: i}},
			Stop:     nil,
		}
		testReq(req, i, N, false)

		req = &RangeReq{
			StartCmp: OP_LE,
			StopCmp:  OP_GE,
			Start:    []Cell{{Type: TypeI64, I64: i}},
			Stop:     nil,
		}
		testReq(req, i, -1, true)
	}
}

func rangeQuery(sorted []int64, start int64, stop int64, desc bool) (out []int64) {
	for _, v := range sorted {
		if !desc && start <= v && v <= stop {
			out = append(out, v)
		} else if desc && stop <= v && v <= start {
			out = append(out, v)
		}
	}
	if desc {
		slices.Reverse(out)
	}
	return out
}

func TestTableExpr(t *testing.T) {
	db := DB{}
	db.KV.Options.Dirpath = "test_db"
	defer os.RemoveAll(db.KV.Options.Dirpath)

	os.RemoveAll(db.KV.Options.Dirpath)
	err := db.Open()
	assert.Nil(t, err)
	defer db.Close()

	s := `
		create table t (
			a int64, b int64, c string, d string,
			index (b),
			index (a, d),
			primary key (d)
		);
	`
	_, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)

	schema, err := db.GetSchema("t")
	require.Nil(t, err)
	expected := Schema{
		Table: "t",
		Cols:  []Column{{"a", TypeI64}, {"b", TypeI64}, {"c", TypeStr}, {"d", TypeStr}},
		Indices: [][]int{
			{3},
			{1, 3},
			{0, 3},
		},
	}
	assert.Equal(t, expected, schema)

	s = "insert into t values (1, 2, 'a', 'b');"
	r, err := db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, 1, r.Updated)

	s = "select a * 4 - b, d + c from t where d = 'b';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{makeRow(2, "ba")}, r.Values)

	s = "update t set a = a - b, b = a, c = d + c where d = 'b';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, 1, r.Updated)

	s = "select a, b, c, d from t where d = 'b';"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{makeRow(-1, 1, "ba", "b")}, r.Values)
}

func TestTableIndices(t *testing.T) {
	db := DB{}
	db.KV.Options.Dirpath = "test_db"
	defer os.RemoveAll(db.KV.Options.Dirpath)

	os.RemoveAll(db.KV.Options.Dirpath)
	err := db.Open()
	assert.Nil(t, err)
	defer db.Close()

	s := `
		create table t (
			a int64, b int64,
			index (b),
			primary key (a)
		);
	`
	_, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)

	schema, err := db.GetSchema("t")
	require.Nil(t, err)
	expected := Schema{
		Table: "t",
		Cols:  []Column{{"a", TypeI64}, {"b", TypeI64}},
		Indices: [][]int{
			{0},
			{1, 0},
		},
	}
	assert.Equal(t, expected, schema)

	s = "insert into t values (1, 2);"
	r, err := db.ExecStmt(parseStmt(t, s))
	require.True(t, err == nil && r.Updated == 1)
	s = "insert into t values (2, 2);"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.True(t, err == nil && r.Updated == 1)
	s = "insert into t values (0, 3);"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.True(t, err == nil && r.Updated == 1)
	s = "insert into t values (1, 2);"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.True(t, err == nil && r.Updated == 0)
	// (1, 2), (2, 2), (0, 3)

	s = "select a, b from t where a >= 0;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{makeRow(0, 3), makeRow(1, 2), makeRow(2, 2)}, r.Values)

	s = "select a, b from t where b > 2;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{makeRow(0, 3)}, r.Values)

	s = "select a, b from t where b >= 2;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{makeRow(1, 2), makeRow(2, 2), makeRow(0, 3)}, r.Values)

	s = "update t set b = b - a where b < 3;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.True(t, err == nil && r.Updated == 2)
	// (1, 1), (2, 0), (0, 3)

	s = "select a, b from t where a >= 0;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{makeRow(0, 3), makeRow(1, 1), makeRow(2, 0)}, r.Values)

	s = "select a, b from t where b < 3;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{makeRow(1, 1), makeRow(2, 0)}, r.Values)

	s = "delete from t where b >= 1;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.True(t, err == nil && r.Updated == 2)
	// (2, 0)

	s = "select a, b from t where a >= 0;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{makeRow(2, 0)}, r.Values)

	s = "select a, b from t where b >= 0;"
	r, err = db.ExecStmt(parseStmt(t, s))
	require.Nil(t, err)
	require.Equal(t, []Row{makeRow(2, 0)}, r.Values)
}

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
		{"b = 2 and a > 0", 1}, // prefix on b, then a: better than a alone
		{"c = 3 and b = 2", 2}, // a prefix of two columns
		{"c > 1", 2},           // only the third index starts with c
		{"a > 1 and b > 1", 0}, // a tie: the primary key wins
		{"a + 1 = 2", 0},       // nothing to narrow with
		{"b = 2 or a = 1", 0},  // an OR cannot be narrowed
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

func openFreshDB(t *testing.T) *DB {
	t.Helper()

	db := &DB{}
	db.KV.Options.Dirpath = t.TempDir()
	require.Nil(t, db.Open())

	t.Cleanup(func() { db.Close() })
	return db
}
func intCell(n int64) Cell  { return Cell{Type: TypeI64, I64: n} }
func strCell(s string) Cell { return Cell{Type: TypeStr, Str: []byte(s)} }

func TestRangeWithKeyPrefixes(t *testing.T) {
	db := openFreshDB(t)
	schema := &Schema{
		Table:   "pairs",
		Cols:    []Column{{Name: "a", Type: TypeI64}, {Name: "b", Type: TypeStr}},
		Indices: [][]int{{0, 1}},
	}
	for _, a := range []int64{-1, 1, 2, 3} {
		for _, b := range []string{"x", "y"} {
			inserted, err := db.Insert(schema, Row{intCell(a), strCell(b)})
			require.True(t, inserted && err == nil)
		}
	}

	// runRange returns the rows of a range as strings like "2x".
	runRange := func(req *RangeReq) []string {
		iter, err := db.Range(schema, req)
		require.Nil(t, err)

		var rows []string
		for ; err == nil && iter.Valid(); err = iter.Next() {
			row := iter.Row()
			rows = append(rows, fmt.Sprintf("%d%s", row[0].I64, row[1].Str))
		}
		require.Nil(t, err)
		return rows
	}

	// a >= 2, using only the first key column
	assert.Equal(t, []string{"2x", "2y", "3x", "3y"}, runRange(&RangeReq{
		StartCmp: OP_GE, Start: []Cell{intCell(2)}, StopCmp: OP_LE,
	}))
	// a > 2: skips every row whose a is 2
	assert.Equal(t, []string{"3x", "3y"}, runRange(&RangeReq{
		StartCmp: OP_GT, Start: []Cell{intCell(2)}, StopCmp: OP_LE,
	}))
	// 1 <= a <= 2
	assert.Equal(t, []string{"1x", "1y", "2x", "2y"}, runRange(&RangeReq{
		StartCmp: OP_GE, Start: []Cell{intCell(1)}, StopCmp: OP_LE, Stop: []Cell{intCell(2)},
	}))
	// 1 < a < 3
	assert.Equal(t, []string{"2x", "2y"}, runRange(&RangeReq{
		StartCmp: OP_GT, Start: []Cell{intCell(1)}, StopCmp: OP_LT, Stop: []Cell{intCell(3)},
	}))
	// a <= 2, downward to the start of the table (negative numbers sort first)
	assert.Equal(t, []string{"2y", "2x", "1y", "1x", "-1y", "-1x"}, runRange(&RangeReq{
		StartCmp: OP_LE, Start: []Cell{intCell(2)}, StopCmp: OP_GE,
	}))
	// (a, b) > (2, "x"), using the full key
	assert.Equal(t, []string{"2y", "3x", "3y"}, runRange(&RangeReq{
		StartCmp: OP_GT, Start: []Cell{intCell(2), strCell("x")}, StopCmp: OP_LE,
	}))
	// (a, b) < (2, "y"), downward
	assert.Equal(t, []string{"2x", "1y", "1x", "-1y", "-1x"}, runRange(&RangeReq{
		StartCmp: OP_LT, Start: []Cell{intCell(2), strCell("y")}, StopCmp: OP_GE,
	}))
}

func TestRangeRejectsBadRequests(t *testing.T) {
	db := openFreshDB(t)
	schema := &Schema{
		Table:   "t",
		Cols:    []Column{{Name: "k", Type: TypeI64}},
		Indices: [][]int{{0}},
	}

	badRequests := map[string]*RangeReq{
		"both bounds point the same way": {StartCmp: OP_GE, StopCmp: OP_GT},
		"unknown operator":               {StartCmp: ExprOp(99), StopCmp: OP_LE},
		"wrong value type":               {StartCmp: OP_GE, StopCmp: OP_LE, Start: []Cell{strCell("x")}},
		"too many key values":            {StartCmp: OP_GE, StopCmp: OP_LE, Start: []Cell{intCell(1), intCell(2)}},
	}
	for name, req := range badRequests {
		_, err := db.Range(schema, req)
		assert.NotNil(t, err, name)
	}
}

func TestKVRangeBounds(t *testing.T) {
	kv := openFreshKV(t)
	for _, key := range []string{"c", "e", "g"} {
		kv.Set([]byte(key), []byte(key))
	}

	collect := func(start, stop string, desc bool) []string {
		iter, err := kv.Range([]byte(start), []byte(stop), desc)
		require.Nil(t, err)

		var keys []string
		for ; err == nil && iter.Valid(); err = iter.Next() {
			keys = append(keys, string(iter.Key()))
		}
		require.Nil(t, err)
		return keys
	}

	assert.Equal(t, []string{"c", "e", "g"}, collect("a", "z", false))
	assert.Equal(t, []string{"e"}, collect("d", "f", false))
	assert.Equal(t, []string{"e", "g"}, collect("e", "g", false)) // both ends inclusive
	assert.Empty(t, collect("a", "b", false))

	assert.Equal(t, []string{"g", "e", "c"}, collect("z", "a", true))
	assert.Equal(t, []string{"e", "c"}, collect("f", "c", true))
	assert.Equal(t, []string{"g", "e"}, collect("g", "e", true)) // both ends inclusive
	assert.Empty(t, collect("b", "a", true))
}

func TestDecodeStrKeyRejectsBadInput(t *testing.T) {
	badInputs := [][]byte{
		{},                      // nothing at all: no terminator
		{'a', 'b'},              // no terminator
		{'a', 0x01},             // escape byte at the very end
		{'a', 0x01, 0x03, 0x00}, // escape followed by an invalid code
	}
	for _, data := range badInputs {
		_, _, err := decodeStrKey(data)
		assert.NotNil(t, err, "input: %v", data)
	}
}

func TestExecRunsSQLText(t *testing.T) {
	db := openFreshDB(t)

	_, err := db.Exec("create table t (a int64, b string, primary key (a));")
	require.Nil(t, err)
	result, err := db.Exec("insert into t values (1, 'x');")
	require.Nil(t, err)
	assert.Equal(t, 1, result.Updated)

	result, err = db.Exec("select b from t where a = 1;")
	require.Nil(t, err)
	assert.Equal(t, []Row{makeRow("x")}, result.Values)

	_, err = db.Exec("select b from t where a = 1; extra")
	assert.NotNil(t, err)
	_, err = db.Exec("not sql")
	assert.NotNil(t, err)
}
