package engine

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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