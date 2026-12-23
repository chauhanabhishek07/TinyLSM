package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fileSize(t *testing.T, fileName string) int64 {
	t.Helper()

	info, err := os.Stat(fileName)
	require.Nil(t, err)
	return info.Size()
}

func TestKVTransactionCommitAndAbort(t *testing.T) {
	kv := openFreshKV(t)

	tx := kv.NewTX()
	for _, key := range []string{"a", "b"} {
		updated, err := tx.Set([]byte(key), []byte("v"+key))
		require.True(t, updated && err == nil)
	}

	// The transaction sees its own changes. The KV does not, yet.
	val, found, err := tx.Get([]byte("a"))
	assert.True(t, string(val) == "va" && found && err == nil)
	_, found, err = kv.Get([]byte("a"))
	assert.True(t, !found && err == nil)

	require.Nil(t, tx.Commit())
	assert.Equal(t, []string{"a", "b"}, collectKeys(t, kv))

	// An aborted transaction leaves no trace.
	tx = kv.NewTX()
	_, err = tx.Set([]byte("c"), []byte("vc"))
	require.Nil(t, err)
	_, err = tx.Del([]byte("a"))
	require.Nil(t, err)
	tx.Abort()
	assert.Equal(t, []string{"a", "b"}, collectKeys(t, kv))

	// A transaction that has ended cannot be used again.
	assert.NotNil(t, tx.Commit())
	_, err = tx.Set([]byte("d"), []byte("vd"))
	assert.NotNil(t, err)
	tx.Abort() // harmless
}

func TestKVNestedTransactions(t *testing.T) {
	kv := openFreshKV(t)

	outer := kv.NewTX()
	_, err := outer.Set([]byte("a"), []byte("1"))
	require.Nil(t, err)

	inner := outer.NewTX()
	_, err = inner.Set([]byte("b"), []byte("2"))
	require.Nil(t, err)
	_, err = inner.Del([]byte("a"))
	require.Nil(t, err)

	// The inner transaction sees the outer one's changes and its own; the
	// outer one does not see the inner one's changes until it commits.
	_, found, _ := inner.Get([]byte("a"))
	assert.False(t, found)
	_, found, _ = outer.Get([]byte("a"))
	assert.True(t, found)
	_, found, _ = outer.Get([]byte("b"))
	assert.False(t, found)

	require.Nil(t, inner.Commit())
	_, found, _ = outer.Get([]byte("a"))
	assert.False(t, found)
	_, found, _ = outer.Get([]byte("b"))
	assert.True(t, found)

	// An aborted inner transaction loses only its own changes.
	aborted := outer.NewTX()
	_, err = aborted.Set([]byte("c"), []byte("3"))
	require.Nil(t, err)
	aborted.Abort()
	_, found, _ = outer.Get([]byte("c"))
	assert.False(t, found)

	// Nothing has reached the KV yet.
	assert.Empty(t, collectKeys(t, kv))

	require.Nil(t, outer.Commit())
	assert.Equal(t, []string{"b"}, collectKeys(t, kv))
}

func TestTransactionsThatChangeNothingWriteNothing(t *testing.T) {
	kv := openFreshKV(t)

	require.Nil(t, kv.NewTX().Commit())
	assert.Equal(t, int64(0), fileSize(t, kv.log.FileName))

	_, err := kv.Set([]byte("a"), []byte("1"))
	require.Nil(t, err)
	size := fileSize(t, kv.log.FileName)
	assert.Greater(t, size, int64(0))

	updated, err := kv.Set([]byte("a"), []byte("1")) // the same value again
	assert.True(t, !updated && err == nil)
	assert.Equal(t, size, fileSize(t, kv.log.FileName))
}

// A transaction of several keys must come back whole or not at all, wherever
// the log is cut short by a crash.
func TestTransactionIsAtomicWhereverTheLogIsCut(t *testing.T) {
	kv := &KV{Options: KVOptions{Dirpath: t.TempDir()}}
	require.Nil(t, kv.Open())
	t.Cleanup(func() { kv.Close() })

	_, err := kv.Set([]byte("k1"), []byte("v1"))
	require.Nil(t, err)
	sizeBefore := fileSize(t, kv.log.FileName)

	tx := kv.NewTX()
	for _, key := range []string{"k2", "k3", "k4"} {
		_, err := tx.Set([]byte(key), []byte("v"+key))
		require.Nil(t, err)
	}
	require.Nil(t, tx.Commit())
	sizeAfter := fileSize(t, kv.log.FileName)

	require.Nil(t, kv.Close())
	fullLog, err := os.ReadFile(kv.log.FileName)
	require.Nil(t, err)

	for cut := sizeBefore; cut <= sizeAfter; cut++ {
		require.Nil(t, os.WriteFile(kv.log.FileName, fullLog[:cut], 0o644))
		require.Nil(t, kv.Open())

		want := []string{"k1"}
		if cut == sizeAfter {
			want = []string{"k1", "k2", "k3", "k4"}
		}
		assert.Equal(t, want, collectKeys(t, kv), "log cut at byte %d of %d", cut, sizeAfter)
		require.Nil(t, kv.Close())
	}
}

func TestLogForgetsAFailedTransaction(t *testing.T) {
	log := Log{FileName: filepath.Join(t.TempDir(), "log")}
	require.Nil(t, log.Open())
	defer log.Close()

	writeTransaction := func(commit bool, keys ...string) {
		for _, key := range keys {
			require.Nil(t, log.Write(&Entry{key: []byte(key), val: []byte("v")}))
		}
		if commit {
			require.Nil(t, log.Commit())
		}
	}

	writeTransaction(true, "a", "b")
	// A transaction that fails before its commit, with more bytes than the next one.
	writeTransaction(false, "long-key-1", "long-key-2", "long-key-3")
	log.ResetTX()
	writeTransaction(true, "c")

	require.Nil(t, log.Close())
	require.Nil(t, log.Open())
	entries, err := log.Recover()
	require.Nil(t, err)

	var keys []string
	for _, entry := range entries {
		keys = append(keys, string(entry.key))
	}
	assert.Equal(t, []string{"a", "b", "c"}, keys)
	assert.Equal(t, log.committedOffset, fileSize(t, log.FileName)) // nothing of the failed transaction is left
}

func TestDBTransactionsSpanSeveralStatements(t *testing.T) {
	db := openFreshDB(t)
	_, mustExecSQL := sqlRunners(t, db)
	mustExecSQL("create table t (a int64, b int64, primary key (a), index (b));")
	mustExecSQL("insert into t values (1, 10);")

	execIn := func(tx *DBTX, sql string) (SQLResult, error) {
		return tx.ExecStmt(parseStmtText(t, sql))
	}
	countRows := func(where string) int {
		return len(mustExecSQL("select a from t where " + where + ";").Values)
	}

	// An aborted transaction: the statements inside see each other, nobody
	// else sees them, and nothing remains.
	tx := db.NewTX()
	_, err := execIn(tx, "insert into t values (2, 20);")
	require.Nil(t, err)
	result, err := execIn(tx, "select a from t where a >= 0;")
	require.Nil(t, err)
	assert.Equal(t, 2, len(result.Values))
	assert.Equal(t, 1, countRows("a >= 0"))
	tx.Abort()
	assert.Equal(t, 1, countRows("a >= 0"))

	// A committed transaction: all its statements take effect together.
	tx = db.NewTX()
	_, err = execIn(tx, "insert into t values (2, 20);")
	require.Nil(t, err)
	_, err = execIn(tx, "update t set b = 21 where a = 2;")
	require.Nil(t, err)
	require.Nil(t, tx.Commit())
	assert.Equal(t, 1, countRows("b = 21"))
	assert.Equal(t, 0, countRows("b = 20"))

	// A statement that fails changes nothing, and the transaction goes on.
	tx = db.NewTX()
	_, err = execIn(tx, "insert into t values (3, 30);")
	require.Nil(t, err)
	_, err = execIn(tx, "update t set b = 100 / (a - 3) where a >= 0;") // divides by zero for a = 3
	assert.NotNil(t, err)
	require.Nil(t, tx.Commit())
	assert.Equal(t, 3, countRows("a >= 0"))
	assert.Equal(t, 1, countRows("b = 30")) // the row of the first statement is untouched
}

// The row and its index entries are written in one transaction, so a crash
// can never leave one without the other.
func TestRowAndIndexEntriesAreWrittenAtomically(t *testing.T) {
	db := &DB{}
	db.KV.Options.Dirpath = t.TempDir()
	require.Nil(t, db.Open())
	t.Cleanup(func() { db.Close() })
	_, mustExecSQL := sqlRunners(t, db)

	mustExecSQL("create table t (a int64, b int64, primary key (a), index (b));")
	mustExecSQL("insert into t values (1, 10);")
	sizeBefore := fileSize(t, db.KV.log.FileName)
	mustExecSQL("insert into t values (2, 20);")
	sizeAfter := fileSize(t, db.KV.log.FileName)

	require.Nil(t, db.Close())
	fullLog, err := os.ReadFile(db.KV.log.FileName)
	require.Nil(t, err)

	for cut := sizeBefore; cut <= sizeAfter; cut++ {
		require.Nil(t, os.WriteFile(db.KV.log.FileName, fullLog[:cut], 0o644))
		require.Nil(t, db.Open())

		wantRows := 1
		if cut == sizeAfter {
			wantRows = 2
		}
		byPrimaryKey := mustExecSQL("select a from t where a >= 0;")
		byIndex := mustExecSQL("select a from t where b >= 0;")
		assert.Equal(t, wantRows, len(byPrimaryKey.Values), "log cut at byte %d", cut)
		assert.Equal(t, wantRows, len(byIndex.Values), "log cut at byte %d", cut)
		require.Nil(t, db.Close())
	}
}