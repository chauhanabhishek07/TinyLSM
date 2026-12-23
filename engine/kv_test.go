package engine

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestKVBasic(t *testing.T) {
	kv := KV{Options: KVOptions{Dirpath: "test_db", LogShreshold: 1}}
	defer os.RemoveAll(kv.Options.Dirpath)

	os.RemoveAll(kv.Options.Dirpath)
	err := kv.Open()
	assert.Nil(t, err)
	defer kv.Close()

	updated, err := kv.Set([]byte("k1"), []byte("v1"))
	assert.True(t, updated && err == nil)

	val, ok, err := kv.Get([]byte("k1"))
	assert.True(t, string(val) == "v1" && ok && err == nil)

	_, ok, err = kv.Get([]byte("xxx"))
	assert.True(t, !ok && err == nil)

	updated, err = kv.Del([]byte("xxx"))
	assert.True(t, !updated && err == nil)

	updated, err = kv.Del([]byte("k1"))
	assert.True(t, updated && err == nil)

	_, ok, err = kv.Get([]byte("xxx"))
	assert.True(t, !ok && err == nil)

	updated, err = kv.Set([]byte("k2"), []byte("v2"))
	assert.True(t, updated && err == nil)

	updated, err = kv.Set([]byte("k3"), []byte("v3"))
	assert.True(t, updated && err == nil)

	// reopen
	kv.Close()
	err = kv.Open()
	require.Nil(t, err)

	_, ok, err = kv.Get([]byte("k1"))
	assert.True(t, !ok && err == nil)
	val, ok, err = kv.Get([]byte("k2"))
	assert.True(t, string(val) == "v2" && ok && err == nil)

	// compact
	err = kv.Compact()
	require.Nil(t, err)

	_, ok, err = kv.Get([]byte("k1"))
	assert.True(t, !ok && err == nil)
	val, ok, err = kv.Get([]byte("k2"))
	assert.True(t, string(val) == "v2" && ok && err == nil)

	updated, err = kv.Set([]byte("k2"), []byte("v2"))
	assert.True(t, !updated && err == nil)

	updated, err = kv.Del([]byte("k3"))
	assert.True(t, updated && err == nil)
	_, ok, err = kv.Get([]byte("k3"))
	assert.True(t, !ok && err == nil)

	// reopen
	kv.Close()
	err = kv.Open()
	require.Nil(t, err)

	_, ok, err = kv.Get([]byte("k1"))
	assert.True(t, !ok && err == nil)
	val, ok, err = kv.Get([]byte("k2"))
	assert.True(t, string(val) == "v2" && ok && err == nil)
	_, ok, err = kv.Get([]byte("k3"))
	assert.True(t, !ok && err == nil)
}

func TestKVReopen(t *testing.T) {
	path := "test_db"
	defer os.RemoveAll(path)

	for mode := 0; mode < 3; mode++ {
		os.RemoveAll(path)
		kv := KV{Options: KVOptions{Dirpath: path, LogShreshold: 1}}
		err := kv.Open()
		require.Nil(t, err)

		N := 20
		for i := 0; i < N; i++ {
			key := []byte(fmt.Sprintf("data%d", i))
			updated, err := kv.Set(key, key)
			require.Nil(t, err)
			require.True(t, updated)

			if mode == 0 || mode == 1 {
				err = kv.Compact()
				require.Nil(t, err)
			}
			if mode == 1 || mode == 2 {
				err = kv.Close()
				require.Nil(t, err)
				err = kv.Open()
				require.Nil(t, err)
			}

			for j := 0; j < i; j++ {
				key := []byte(fmt.Sprintf("data%d", j))
				val, ok, err := kv.Get(key)
				assert.True(t, err == nil && ok && string(val) == string(key))
			}
		}

		err = kv.Close()
		require.Nil(t, err)
	}
}

func TestKVUpdateMode(t *testing.T) {
	kv := KV{}
	kv.Options.Dirpath = "test_db"
	defer os.RemoveAll(kv.Options.Dirpath)

	os.RemoveAll(kv.Options.Dirpath)
	err := kv.Open()
	assert.Nil(t, err)
	defer kv.Close()

	updated, err := kv.SetEx([]byte("k1"), []byte("v1"), ModeUpdate)
	assert.True(t, !updated && err == nil)

	updated, err = kv.SetEx([]byte("k1"), []byte("v1"), ModeUpdate)
	assert.True(t, !updated && err == nil)

	updated, err = kv.SetEx([]byte("k1"), []byte("v1"), ModeInsert)
	assert.True(t, updated && err == nil)

	updated, err = kv.SetEx([]byte("k1"), []byte("xx"), ModeInsert)
	assert.True(t, !updated && err == nil)

	updated, err = kv.SetEx([]byte("k1"), []byte("yy"), ModeUpdate)
	assert.True(t, updated && err == nil)

	updated, err = kv.SetEx([]byte("k1"), []byte("zz"), ModeUpsert)
	assert.True(t, updated && err == nil)

	updated, err = kv.SetEx([]byte("k2"), []byte("tt"), ModeUpsert)
	assert.True(t, updated && err == nil)
}

func TestKVRecovery(t *testing.T) {
	kv := KV{}
	kv.Options.Dirpath = "test_db"

	prepare := func() {
		os.RemoveAll(kv.Options.Dirpath)

		err := kv.Open()
		assert.Nil(t, err)
		defer kv.Close()

		updated, err := kv.Set([]byte("k1"), []byte("v1"))
		assert.True(t, updated && err == nil)

		tx := kv.NewTX()
		updated, err = tx.Set([]byte("k3"), []byte("v3"))
		assert.True(t, updated && err == nil)
		updated, err = tx.Set([]byte("k2"), []byte("v2"))
		assert.True(t, updated && err == nil)
		err = tx.Commit()
		require.Nil(t, err)
	}

	prepare()
	// simulate truncated log
	fp, _ := os.OpenFile(kv.log.FileName, os.O_RDWR, 0o644)
	st, _ := fp.Stat()
	fp.Truncate(st.Size() - 1)
	fp.Close()
	// reopen
	err := kv.Open()
	assert.Nil(t, err)
	// test
	val, ok, err := kv.Get([]byte("k1"))
	assert.True(t, string(val) == "v1" && ok && err == nil)
	_, ok, err = kv.Get([]byte("k2")) // bad
	assert.True(t, !ok && err == nil)
	_, ok, err = kv.Get([]byte("k3")) // bad
	assert.True(t, !ok && err == nil)
	kv.Close()

	prepare()
	// simulate bad checksum
	fp, _ = os.OpenFile(kv.log.FileName, os.O_RDWR, 0o644)
	st, _ = fp.Stat()
	fp.WriteAt([]byte{0}, st.Size()-1)
	fp.Close()
	// reopen
	err = kv.Open()
	assert.Nil(t, err)
	// test
	val, ok, err = kv.Get([]byte("k1"))
	assert.True(t, string(val) == "v1" && ok && err == nil)
	_, ok, err = kv.Get([]byte("k2")) // bad
	assert.True(t, !ok && err == nil)
	_, ok, err = kv.Get([]byte("k3")) // bad
	assert.True(t, !ok && err == nil)
	kv.Close()
}

func TestEntryEncode(t *testing.T) {
	ent := Entry{key: []byte("k1"), val: []byte("xxx")}
	data := []byte{0xe9, 0xec, 0x4d, 0x9e, 2, 0, 0, 0, 3, 0, 0, 0, 0, 'k', '1', 'x', 'x', 'x'}

	assert.Equal(t, data, ent.Encode())

	decoded := Entry{}
	err := decoded.Decode(bytes.NewBuffer(data))
	assert.Nil(t, err)
	assert.Equal(t, ent, decoded)

	ent = Entry{key: []byte("k1"), val: []byte{}, op: EntryDel}
	data = []byte{0x4c, 0xd0, 0xfe, 0xe5, 2, 0, 0, 0, 0, 0, 0, 0, 1, 'k', '1'}

	assert.Equal(t, data, ent.Encode())

	decoded = Entry{}
	err = decoded.Decode(bytes.NewBuffer(data))
	assert.Nil(t, err)
	assert.Equal(t, ent, decoded)
}

func TestKVSeek(t *testing.T) {
	kv := KV{}
	kv.Options.Dirpath = "test_db"
	defer os.RemoveAll(kv.Options.Dirpath)

	os.RemoveAll(kv.Options.Dirpath)
	err := kv.Open()
	assert.Nil(t, err)
	defer kv.Close()

	keys := []string{"c", "e", "g"}
	vals := []string{"3", "5", "7"}
	for i := range keys {
		_, _ = kv.Set([]byte(keys[i]), []byte(vals[i]))
	}
	// err = kv.Compact()
	// require.Nil(t, err)

	tx := kv.NewTX()
	iter, err := tx.Seek([]byte("a"))
	require.Nil(t, err)
	for i := range keys {
		assert.True(t, iter.Valid())
		assert.Equal(t, []byte(keys[i]), iter.Key())
		assert.Equal(t, []byte(vals[i]), iter.Val())
		err = iter.Next()
		require.Nil(t, err)
	}
	assert.False(t, iter.Valid())

	err = iter.Prev()
	require.Nil(t, err)
	for i := len(keys) - 1; i >= 0; i-- {
		assert.True(t, iter.Valid())
		assert.Equal(t, []byte(keys[i]), iter.Key())
		assert.Equal(t, []byte(vals[i]), iter.Val())
		err = iter.Prev()
		require.Nil(t, err)
	}
	assert.False(t, iter.Valid())

	iter, err = tx.Seek([]byte("f"))
	require.Nil(t, err)
	assert.True(t, iter.Valid())
	assert.Equal(t, []byte("g"), iter.Key())

	iter, err = tx.Seek([]byte("g"))
	require.Nil(t, err)
	assert.True(t, iter.Valid())
	assert.Equal(t, []byte("g"), iter.Key())

	iter, err = tx.Seek([]byte("h"))
	require.Nil(t, err)
	assert.False(t, iter.Valid())
	tx.Abort()
}

func TestKVSnapshot(t *testing.T) {
	kv := KV{}
	kv.Options.Dirpath = "test_db"
	defer os.RemoveAll(kv.Options.Dirpath)

	os.RemoveAll(kv.Options.Dirpath)
	err := kv.Open()
	require.Nil(t, err)
	defer kv.Close()

	updated, err := kv.Set([]byte("k1"), []byte("v1"))
	assert.True(t, updated && err == nil)
	updated, err = kv.Set([]byte("k2"), []byte("v2"))
	assert.True(t, updated && err == nil)

	tx1, tx2 := kv.NewTX(), kv.NewTX()
	val, ok, err := tx1.Get([]byte("k1"))
	assert.True(t, string(val) == "v1" && ok && err == nil)
	val, ok, err = tx1.Get([]byte("k2"))
	assert.True(t, string(val) == "v2" && ok && err == nil)

	updated, err = tx2.Del([]byte("k1"))
	assert.True(t, updated && err == nil)
	updated, err = tx2.Set([]byte("k2"), []byte("xxx"))
	assert.True(t, updated && err == nil)

	val, ok, err = tx1.Get([]byte("k1"))
	assert.True(t, string(val) == "v1" && ok && err == nil)
	val, ok, err = tx1.Get([]byte("k2"))
	assert.True(t, string(val) == "v2" && ok && err == nil)

	_, ok, err = tx2.Get([]byte("k1"))
	assert.True(t, !ok && err == nil)
	val, ok, err = tx2.Get([]byte("k2"))
	assert.True(t, string(val) == "xxx" && ok && err == nil)

	err = tx2.Commit()
	require.Nil(t, err)

	_, ok, err = kv.Get([]byte("k1"))
	assert.True(t, !ok && err == nil)
	val, ok, err = kv.Get([]byte("k2"))
	assert.True(t, string(val) == "xxx" && ok && err == nil)

	val, ok, err = tx1.Get([]byte("k1"))
	assert.True(t, string(val) == "v1" && ok && err == nil)
	val, ok, err = tx1.Get([]byte("k2"))
	assert.True(t, string(val) == "v2" && ok && err == nil)
	tx1.Abort()
}

func TestTXConflict(t *testing.T) {
	kv := KV{}
	kv.Options.Dirpath = "test_db"
	defer os.RemoveAll(kv.Options.Dirpath)

	os.RemoveAll(kv.Options.Dirpath)
	err := kv.Open()
	require.Nil(t, err)
	defer kv.Close()

	updated, err := kv.Set([]byte("k1"), []byte("v1"))
	assert.True(t, updated && err == nil)

	tx1, tx2 := kv.NewTX(), kv.NewTX()
	updated, err = tx1.Set([]byte("k1"), []byte("x"))
	assert.True(t, updated && err == nil)
	updated, err = tx2.Set([]byte("k1"), []byte("y"))
	assert.True(t, updated && err == nil)

	err = tx1.Commit()
	assert.Nil(t, err)
	err = tx2.Commit()
	assert.Equal(t, ErrTXConflict, err)

	updated, err = kv.Set([]byte("k1"), []byte("z"))
	assert.True(t, updated && err == nil)
}

func TestKVAutoCompact(t *testing.T) {
	kv := KV{}
	kv.Options.Dirpath = "test_db"
	kv.Options.LogShreshold = 1
	kv.Options.AutoCompact = true
	defer os.RemoveAll(kv.Options.Dirpath)

	os.RemoveAll(kv.Options.Dirpath)
	err := kv.Open()
	require.Nil(t, err)

	N := 20
	for i := 0; i < N; i++ {
		data := fmt.Sprintf("k%d", i)
		updated, err := kv.Set([]byte(data), []byte(data))
		assert.True(t, updated && err == nil)
	}
	kv.Close()

	time.Sleep(time.Millisecond * 10)
	assert.True(t, kv.version > 10)
}

func TestKVClosing(t *testing.T) {
	kv := KV{}
	kv.Options.Dirpath = "test_db"
	kv.Options.AutoCompact = true
	defer os.RemoveAll(kv.Options.Dirpath)

	os.RemoveAll(kv.Options.Dirpath)
	err := kv.Open()
	require.Nil(t, err)

	updated, err := kv.Set([]byte("k1"), []byte("v1"))
	require.True(t, updated && err == nil)

	t0 := time.Now()
	started := make(chan struct{}, 1)
	go func() {
		tx := kv.NewTX()
		defer tx.Abort()
		started <- struct{}{}
		time.Sleep(20 * time.Millisecond)
		val, ok, err := kv.Get([]byte("k1"))
		assert.True(t, err == nil && ok && string(val) == "v1")
	}()
	<-started

	err = kv.Close()
	require.Nil(t, err)
	duration := time.Since(t0).Milliseconds()
	assert.True(t, duration >= 20)
}

// openFreshKV opens an empty KV in a temporary directory.
func openFreshKV(t *testing.T) *KV {
	t.Helper()

	kv := &KV{Options: KVOptions{Dirpath: t.TempDir()}}
	require.Nil(t, kv.Open())

	// This runs before the temporary directory is removed (it was registered
	// later): on Windows the files must be closed first.
	t.Cleanup(func() { kv.Close() })
	return kv
}

// collectKeys walks the whole KV and returns its keys in iteration order.
func collectKeys(t *testing.T, kv *KV) []string {
	t.Helper()

	var keys []string
	for iter, err := kv.Seek(nil); err == nil && iter.Valid(); err = iter.Next() {
		keys = append(keys, string(iter.Key()))
	}
	return keys
}

func TestFindKeyPositionMatchesStandardLibrary(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	randomKey := func() []byte {
		key := make([]byte, random.Intn(3)) // 0 to 2 bytes long
		for i := range key {
			key[i] = byte('a' + random.Intn(4))
		}
		return key
	}

	for round := 0; round < 300; round++ {
		var keys [][]byte
		for count := random.Intn(8); count > 0; count-- {
			keys = append(keys, randomKey())
		}
		slices.SortFunc(keys, bytes.Compare)
		keys = slices.CompactFunc(keys, bytes.Equal)

		for probe := 0; probe < 20; probe++ {
			target := randomKey()
			wantPos, wantFound := slices.BinarySearchFunc(keys, target, bytes.Compare)
			gotPos, gotFound := findKeyPosition(keys, target)

			assert.Equal(t, wantPos, gotPos, "keys %q, target %q", keys, target)
			assert.Equal(t, wantFound, gotFound, "keys %q, target %q", keys, target)
		}
	}
}

func TestIteratorSeekAndStep(t *testing.T) {
	kv := openFreshKV(t)
	for _, key := range []string{"c", "a", "e", "g"} { // inserted out of order
		kv.Set([]byte(key), []byte("v"+key))
	}
	assert.Equal(t, []string{"a", "c", "e", "g"}, collectKeys(t, kv))

	// Seeking a missing key lands on the next larger one.
	iter, err := kv.Seek([]byte("d"))
	require.Nil(t, err)
	require.True(t, iter.Valid())
	assert.Equal(t, []byte("e"), iter.Key())
	assert.Equal(t, []byte("ve"), iter.Val())

	// Walk off the end, then step back in.
	require.Nil(t, iter.Next())
	assert.Equal(t, []byte("g"), iter.Key())
	require.Nil(t, iter.Next())
	assert.False(t, iter.Valid())
	require.Nil(t, iter.Next()) // stays out of range, does not run away
	require.Nil(t, iter.Prev())
	assert.Equal(t, []byte("g"), iter.Key())

	// Walk off the front, then step back in.
	iter, err = kv.Seek([]byte(""))
	require.Nil(t, err)
	assert.Equal(t, []byte("a"), iter.Key())
	require.Nil(t, iter.Prev())
	assert.False(t, iter.Valid())
	require.Nil(t, iter.Next())
	assert.Equal(t, []byte("a"), iter.Key())

	// Seeking beyond the last key is out of range.
	iter, err = kv.Seek([]byte("z"))
	require.Nil(t, err)
	assert.False(t, iter.Valid())
}

func TestSortedOrderSurvivesReopen(t *testing.T) {
	kv := openFreshKV(t)
	for _, key := range []string{"b", "c", "a"} {
		kv.Set([]byte(key), []byte("old"))
	}
	kv.Set([]byte("b"), []byte("new"))
	kv.Del([]byte("c"))

	require.Nil(t, kv.Close())
	require.Nil(t, kv.Open())

	assert.Equal(t, []string{"a", "b"}, collectKeys(t, kv))
	val, found, err := kv.Get([]byte("b"))
	assert.True(t, string(val) == "new" && found && err == nil)
}

func TestSetCopiesTheKey(t *testing.T) {
	kv := openFreshKV(t)

	key := []byte("a")
	kv.Set(key, []byte("1"))
	key[0] = 'z' // the caller reuses its buffer

	_, found, _ := kv.Get([]byte("a"))
	assert.True(t, found)
	_, found, _ = kv.Get([]byte("z"))
	assert.False(t, found)
}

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

func openKVWith(t *testing.T, options KVOptions) *KV {
	t.Helper()

	options.Dirpath = t.TempDir()
	kv := &KV{Options: options}
	require.Nil(t, kv.Open())
	t.Cleanup(func() { kv.Close() })
	return kv
}

// A running transaction must keep reading the files that compaction has
// replaced, and the files must be deleted once it ends.
func TestTransactionKeepsReadingFilesThatCompactionReplaced(t *testing.T) {
	kv := openKVWith(t, KVOptions{LogShreshold: 1})

	_, err := kv.Set([]byte("a"), []byte("old"))
	require.Nil(t, err)
	require.Nil(t, kv.Compact())

	tx := kv.NewTX()
	for i := 0; i < 8; i++ {
		_, err := kv.Set([]byte(fmt.Sprintf("key%d", i)), []byte("x"))
		require.Nil(t, err)
		require.Nil(t, kv.Compact())
	}
	_, err = kv.Set([]byte("a"), []byte("new"))
	require.Nil(t, err)
	require.Nil(t, kv.Compact())

	val, found, err := tx.Get([]byte("a"))
	assert.True(t, found && err == nil && string(val) == "old")
	_, found, err = tx.Get([]byte("key0"))
	assert.True(t, !found && err == nil)
	assert.NotEmpty(t, kv.retired) // merges have replaced files that tx may read

	tx.Abort()
	assert.Empty(t, kv.retired)

	val, found, err = kv.Get([]byte("a"))
	assert.True(t, found && err == nil && string(val) == "new")

	files, err := filepath.Glob(filepath.Join(kv.Options.Dirpath, sstablePrefix+"*"))
	require.Nil(t, err)
	assert.Equal(t, len(kv.main), len(files)) // no replaced file is left on disk
}

func TestHistoryIsKeptOnlyWhileSomeoneCanConflict(t *testing.T) {
	kv := openKVWith(t, KVOptions{})

	long := kv.NewTX()
	for i := 0; i < 3; i++ {
		_, err := kv.Set([]byte(fmt.Sprintf("k%d", i)), []byte("v"))
		require.Nil(t, err)
	}
	assert.Equal(t, 3, len(kv.history)) // `long` could still conflict with them

	long.Abort()
	assert.Empty(t, kv.history)
	assert.Empty(t, kv.ongoing)

	_, err := kv.Set([]byte("k"), []byte("v")) // nobody else runs: nothing recorded
	require.Nil(t, err)
	assert.Empty(t, kv.history)
}

func TestConflictsOnlyBetweenTransactionsThatChangeTheSameKey(t *testing.T) {
	kv := openKVWith(t, KVOptions{})
	_, err := kv.Set([]byte("shared"), []byte("0"))
	require.Nil(t, err)

	// Different keys: both commits succeed.
	tx1, tx2 := kv.NewTX(), kv.NewTX()
	_, err = tx1.Set([]byte("a"), []byte("1"))
	require.Nil(t, err)
	_, err = tx2.Set([]byte("b"), []byte("2"))
	require.Nil(t, err)
	assert.Nil(t, tx1.Commit())
	assert.Nil(t, tx2.Commit())

	// A transaction that only reads never conflicts, whatever happens meanwhile.
	reader := kv.NewTX()
	_, _, err = reader.Get([]byte("shared"))
	require.Nil(t, err)
	_, err = kv.Set([]byte("shared"), []byte("1"))
	require.Nil(t, err)
	assert.Nil(t, reader.Commit())

	// A failed commit ends the transaction.
	loser, winner := kv.NewTX(), kv.NewTX()
	_, err = loser.Set([]byte("shared"), []byte("loser"))
	require.Nil(t, err)
	_, err = winner.Set([]byte("shared"), []byte("winner"))
	require.Nil(t, err)
	require.Nil(t, winner.Commit())
	assert.Equal(t, ErrTXConflict, loser.Commit())
	assert.NotNil(t, loser.Commit())
	assert.Empty(t, kv.ongoing)

	val, _, err := kv.Get([]byte("shared"))
	require.Nil(t, err)
	assert.Equal(t, "winner", string(val))
}

func incrementCounter(kv *KV, key []byte) error {
	for {
		tx := kv.NewTX()
		val, _, err := tx.Get(key)
		if err != nil {
			tx.Abort()
			return err
		}

		count, _ := strconv.Atoi(string(val)) // a missing counter counts as 0
		if _, err := tx.Set(key, []byte(strconv.Itoa(count+1))); err != nil {
			tx.Abort()
			return err
		}

		err = tx.Commit()
		if errors.Is(err, ErrTXConflict) {
			continue // someone else got in first: read again and retry
		}
		return err
	}
}

// Read-modify-write from many goroutines, with compaction running in the
// background. No increment may be lost. Run it with -race if you can.
func TestConcurrentIncrementsLoseNothing(t *testing.T) {
	kv := openKVWith(t, KVOptions{LogShreshold: 5, AutoCompact: true})
	key := []byte("counter")

	const workers, perWorker = 8, 25
	failures := make(chan error, workers)
	var group sync.WaitGroup
	for w := 0; w < workers; w++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for i := 0; i < perWorker; i++ {
				if err := incrementCounter(kv, key); err != nil {
					failures <- err
					return
				}
			}
		}()
	}
	group.Wait()
	close(failures)
	for err := range failures {
		require.Nil(t, err)
	}

	val, found, err := kv.Get(key)
	require.True(t, found && err == nil)
	assert.Equal(t, strconv.Itoa(workers*perWorker), string(val))
}

// A write made after recovering from a torn tail must survive another restart.
func TestKVWriteAfterRecovery(t *testing.T) {
	kv := KV{Options: KVOptions{Dirpath: t.TempDir()}}

	// two entries, then tear the last byte off the log
	assert.Nil(t, kv.Open())
	kv.Set([]byte("k1"), []byte("v1"))
	kv.Set([]byte("k2"), []byte("v2"))
	kv.Close()

	fp, _ := os.OpenFile(kv.log.FileName, os.O_RDWR, 0o644)
	st, _ := fp.Stat()
	fp.Truncate(st.Size() - 1)
	fp.Close()

	// recover, then write a new entry
	assert.Nil(t, kv.Open())
	updated, err := kv.Set([]byte("k3"), []byte("v3"))
	assert.True(t, updated && err == nil)
	kv.Close()

	// restart again: k3 must still be there, torn k2 must not
	assert.Nil(t, kv.Open())
	defer kv.Close()
	val, ok, err := kv.Get([]byte("k3"))
	assert.True(t, string(val) == "v3" && ok && err == nil)
	_, ok, err = kv.Get([]byte("k2"))
	assert.True(t, !ok && err == nil)
}
