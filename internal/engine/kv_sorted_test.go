package engine

import (
	"bytes"
	"math/rand"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
