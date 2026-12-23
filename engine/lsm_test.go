package engine

import (
	"fmt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestGrowthFactorDefault(t *testing.T) {
	assert.Equal(t, float32(2), KVOptions{}.growthFactor())
	assert.Equal(t, float32(2), KVOptions{GrowthFactor: 1}.growthFactor())
	assert.Equal(t, float32(4), KVOptions{GrowthFactor: 4}.growthFactor())
}

func TestNoDeletedSortedKVSkipsMarkersIncludingTheFirstOne(t *testing.T) {
	arr := &SortedArray{}
	arr.Push([]byte("a"), nil, true)
	arr.Push([]byte("b"), []byte("1"), false)
	arr.Push([]byte("c"), nil, true)
	arr.Push([]byte("d"), []byte("2"), false)
	source := NoDeletedSortedKV{arr}

	keysOf := func(iter SortedKVIter, err error) []string {
		require.Nil(t, err)
		var keys []string
		for ; err == nil && iter.Valid(); err = iter.Next() {
			keys = append(keys, string(iter.Key()))
		}
		require.Nil(t, err)
		return keys
	}

	assert.Equal(t, []string{"b", "d"}, keysOf(source.Iter()))
	assert.Equal(t, []string{"d"}, keysOf(source.Seek([]byte("c"))))
	assert.Equal(t, 4, source.EstimatedSize()) // still an upper bound
}

// Random sets, deletes, compactions and reopens, checked against a map.
func TestRandomOperationsMatchAModel(t *testing.T) {
	random := rand.New(rand.NewSource(11))
	dir := t.TempDir()
	kv := openKVWithOptions(t, KVOptions{Dirpath: dir, LogShreshold: 3, GrowthFactor: 2})

	var allKeys []string
	for i := 0; i < 15; i++ {
		allKeys = append(allKeys, fmt.Sprintf("k%02d", i))
	}
	model := map[string]string{}

	check := func(where string) {
		for _, key := range allKeys {
			val, found, err := kv.Get([]byte(key))
			require.Nil(t, err, where)
			want, exists := model[key]
			require.Equal(t, exists, found, "%s: key %s", where, key)
			if exists {
				require.Equal(t, want, string(val), "%s: key %s", where, key)
			}
		}

		// A full scan returns exactly the keys of the model, in order.
		var wantKeys []string
		for key := range model {
			wantKeys = append(wantKeys, key)
		}
		sort.Strings(wantKeys)
		require.Equal(t, wantKeys, collectKeys(t, kv), where)

		// The shape of the tree: no level is too close in size to the next,
		// and every level has exactly one file on disk.
		for level := 0; level+1 < len(kv.main); level++ {
			require.False(t, kv.shouldMerge(level), "%s: levels %v", where, levelSizes(kv))
		}
		require.Equal(t, len(kv.main), len(sstableFiles(t, dir)), where)
	}

	for step := 0; step < 500; step++ {
		where := fmt.Sprintf("step %d", step)
		key := allKeys[random.Intn(len(allKeys))]

		switch random.Intn(10) {
		case 0, 1, 2, 3, 4: // set, sometimes to the value the key already has
			value := fmt.Sprintf("value%d", step)
			old, existed := model[key]
			if existed && random.Intn(4) == 0 {
				value = old
			}
			updated, err := kv.Set([]byte(key), []byte(value))
			require.Nil(t, err, where)
			require.Equal(t, !existed || old != value, updated, where)
			model[key] = value

		case 5, 6: // delete
			_, existed := model[key]
			deleted, err := kv.Del([]byte(key))
			require.Nil(t, err, where)
			require.Equal(t, existed, deleted, where)
			delete(model, key)

		case 7, 8: // compact
			require.Nil(t, kv.Compact(), where)
			require.Less(t, kv.mem.EstimatedSize(), 3, where)

		case 9: // restart
			require.Nil(t, kv.Close(), where)
			require.Nil(t, kv.Open(), where)
		}
		check(where)
	}
}

func openKVWithOptions(t *testing.T, options KVOptions) *KV {
	t.Helper()

	kv := &KV{Options: options}
	require.Nil(t, kv.Open())
	t.Cleanup(func() { kv.Close() })
	return kv
}

func openKVIn(t *testing.T, dir string) *KV {
	t.Helper()
	return openKVWithOptions(t, KVOptions{Dirpath: dir})
}

// sstableFiles lists the SSTable files in a directory.
func sstableFiles(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	require.Nil(t, err)

	var names []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), sstablePrefix) {
			names = append(names, entry.Name())
		}
	}
	return names
}

// levelSizes lists the number of entries of each level, newest first.
func levelSizes(kv *KV) []int {
	var sizes []int
	for _, file := range kv.main {
		sizes = append(sizes, file.EstimatedSize())
	}
	return sizes
}

func setKeys(t *testing.T, kv *KV, keys ...string) {
	t.Helper()
	for _, key := range keys {
		_, err := kv.Set([]byte(key), []byte("v"+key))
		require.Nil(t, err)
	}
}

func TestCompactStacksNewLevelsAndMergesSimilarOnes(t *testing.T) {
	dir := t.TempDir()
	kv := openKVIn(t, dir) // growth factor: 2

	setKeys(t, kv, "a", "b", "c")
	require.Nil(t, kv.Compact())
	assert.Equal(t, []int{3}, levelSizes(kv))
	info, err := os.Stat(kv.log.FileName)
	require.Nil(t, err)
	assert.Equal(t, int64(0), info.Size()) // the log was emptied

	setKeys(t, kv, "d")
	require.Nil(t, kv.Compact())
	assert.Equal(t, []int{1, 3}, levelSizes(kv))                                // 3 is not less than 2*1: no merge
	assert.Equal(t, []string{"sstable_2", "sstable_1"}, kv.meta.Get().SSTables) // newest first

	// [1][1][3]: the two small levels merge into [2]; 3 is less than 2*2, so
	// that merges with the 3 as well.
	setKeys(t, kv, "e")
	require.Nil(t, kv.Compact())
	assert.Equal(t, []int{5}, levelSizes(kv))
	assert.Equal(t, []string{"sstable_5"}, sstableFiles(t, dir)) // the merged-away files are deleted

	assert.Equal(t, []string{"a", "b", "c", "d", "e"}, collectKeys(t, kv))
}

func TestDeletionMarkersAreKeptUntilTheLastLevel(t *testing.T) {
	for _, growthFactor := range []float32{2, 3} {
		kv := openKVWithOptions(t, KVOptions{Dirpath: t.TempDir(), GrowthFactor: growthFactor})
		setKeys(t, kv, "a", "b")
		require.Nil(t, kv.Compact()) // [a b]

		_, err := kv.Del([]byte("b"))
		require.Nil(t, err)
		require.Nil(t, kv.Compact())

		if growthFactor == 2 {
			// [marker for b][a b]: 2 is not less than 2*1, so the new level stays on
			// top, and it must keep the marker to hide b in the level below.
			assert.Equal(t, []int{1, 2}, levelSizes(kv))
			iter, err := kv.main[0].Iter()
			require.Nil(t, err)
			require.True(t, iter.Valid())
			assert.Equal(t, "b", string(iter.Key()))
			assert.True(t, iter.Deleted())
		} else {
			// 2 is less than 3*1: the levels merge, the result is the last level,
			// and the marker and the key it hides both disappear.
			assert.Equal(t, []int{1}, levelSizes(kv))
			iter, err := kv.main[0].Iter()
			require.Nil(t, err)
			require.True(t, iter.Valid())
			assert.Equal(t, "a", string(iter.Key()))
			assert.False(t, iter.Deleted())
		}

		_, found, err := kv.Get([]byte("b"))
		assert.True(t, !found && err == nil)
		_, found, err = kv.Get([]byte("a"))
		assert.True(t, found && err == nil)
	}
}

func TestOpenRestoresAllLevels(t *testing.T) {
	dir := t.TempDir()
	kv := openKVIn(t, dir)
	setKeys(t, kv, "a", "b", "c")
	require.Nil(t, kv.Compact())
	setKeys(t, kv, "d")
	require.Nil(t, kv.Compact())
	require.Equal(t, []int{1, 3}, levelSizes(kv))

	require.Nil(t, kv.Close())
	require.Nil(t, kv.Open())

	assert.Equal(t, []int{1, 3}, levelSizes(kv))
	assert.Equal(t, []string{"a", "b", "c", "d"}, collectKeys(t, kv))
}

// A crash after the metadata was updated but before the log was emptied
// leaves a log whose changes are already in the top level. Replaying it
// must give the same data.
func TestCompactIsHarmlessIfTheCrashComesBeforeTheLogIsReset(t *testing.T) {
	kv := openKVIn(t, t.TempDir())
	setKeys(t, kv, "a", "b", "c")
	require.Nil(t, kv.Compact()) // the first level holds a, b, c

	_, err := kv.Del([]byte("b"))
	require.Nil(t, err)
	_, err = kv.Set([]byte("a"), []byte("new"))
	require.Nil(t, err)

	logBeforeCompaction, err := os.ReadFile(kv.log.FileName)
	require.Nil(t, err)
	require.Nil(t, kv.Compact())
	require.Nil(t, kv.Close())

	// As if the power failed before the log was truncated.
	require.Nil(t, os.WriteFile(kv.log.FileName, logBeforeCompaction, 0o644))
	require.Nil(t, kv.Open())

	assert.Equal(t, []string{"a", "c"}, collectKeys(t, kv))
	val, found, err := kv.Get([]byte("a"))
	assert.True(t, string(val) == "new" && found && err == nil)
	_, found, err = kv.Get([]byte("b"))
	assert.True(t, !found && err == nil)
}

func TestOpenRemovesSSTablesThatNothingRefersTo(t *testing.T) {
	dir := t.TempDir()
	kv := openKVIn(t, dir)
	setKeys(t, kv, "a")
	require.Nil(t, kv.Compact())
	require.Nil(t, kv.Close())

	// Leftovers from a crash or an error during an earlier Compact.
	for _, name := range []string{"sstable_0", "sstable_2", "sstable_99"} {
		require.Nil(t, os.WriteFile(filepath.Join(dir, name), []byte("leftover"), 0o644))
	}

	require.Nil(t, kv.Open())
	assert.Equal(t, []string{"sstable_1"}, sstableFiles(t, dir))
	val, found, err := kv.Get([]byte("a"))
	assert.True(t, string(val) == "va" && found && err == nil)
}

func TestOpenRefusesAMissingSSTable(t *testing.T) {
	dir := t.TempDir()
	kv := openKVIn(t, dir)
	setKeys(t, kv, "a")
	require.Nil(t, kv.Compact())
	require.Nil(t, kv.Close())

	// The metadata names a file that is gone: silently starting with an
	// empty database would lose data, so Open must fail.
	require.Nil(t, os.Remove(filepath.Join(dir, "sstable_1")))
	assert.NotNil(t, kv.Open())
	assert.Nil(t, kv.Close()) // a failed Open leaves nothing open
}

func TestFailedMetadataUpdateKeepsTheNewFileAndTheOldState(t *testing.T) {
	dir := t.TempDir()
	kv := openKVIn(t, dir)
	setKeys(t, kv, "a")

	// Make recording the new level list fail.
	require.Nil(t, kv.meta.slots[0].fp.Close())
	require.Nil(t, kv.meta.slots[1].fp.Close())

	assert.NotNil(t, kv.Compact())
	assert.Equal(t, uint64(1), kv.version)
	assert.Equal(t, 0, len(kv.main)) // the old levels are still in use
	// The disk state is unknown, so the new file must not be deleted.
	assert.Equal(t, []string{"sstable_1"}, sstableFiles(t, dir))

	// Nothing was lost: the key is still in memory and in the log.
	val, found, err := kv.Get([]byte("a"))
	assert.True(t, string(val) == "va" && found && err == nil)

	// A second attempt must not reuse the name of the file left behind.
	assert.NotNil(t, kv.Compact())
	assert.Equal(t, uint64(2), kv.version)
	assert.Equal(t, []string{"sstable_1", "sstable_2"}, sstableFiles(t, dir))
}

func TestOpenCreatesTheDirectoryAndCloseIsRepeatable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "db")
	kv := &KV{Options: KVOptions{Dirpath: dir}}
	require.Nil(t, kv.Open())

	for _, name := range []string{logFileName, metaFileName0, metaFileName1} {
		_, err := os.Stat(filepath.Join(dir, name))
		assert.Nil(t, err, name)
	}

	assert.Nil(t, kv.Close())
	assert.Nil(t, kv.Close()) // nothing is left to close
}
