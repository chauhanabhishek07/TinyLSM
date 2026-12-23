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

func slist2blist(list []string) (out [][]byte) {
	for _, v := range list {
		out = append(out, ([]byte)(v))
	}
	return out
}

func testMerge(t *testing.T, alist ...[]string) {
	dup := map[string]bool{}
	expected := []Entry{}

	kl := [][][]byte{}
	vl := [][][]byte{}
	for i, a := range alist {
		k := slist2blist(a)
		kl = append(kl, k)
		v := [][]byte{}
		for range a {
			v = append(v, []byte{'A' + byte(i)})
		}
		vl = append(vl, v)

		for i, key := range a {
			if dup[key] {
				continue
			}
			dup[key] = true
			expected = append(expected, Entry{k[i], v[i], EntryAdd})
		}
	}

	slices.SortStableFunc(expected, func(a, b Entry) int {
		return bytes.Compare(a.key, b.key)
	})

	seqs := []SortedKV{}
	for i, k := range kl {
		seq := &SortedArray{keys: k, vals: vl[i]}
		seqs = append(seqs, seq)
	}
	m := MergedSortedKV(seqs)

	i := 0
	iter, err := m.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		assert.Equal(t, expected[i].key, iter.Key())
		assert.Equal(t, expected[i].val, iter.Val())
		i++
	}
	require.Nil(t, err)
	assert.False(t, iter.Valid())
	assert.Equal(t, len(expected), i)

	for err = iter.Prev(); err == nil && iter.Valid(); err = iter.Prev() {
		i--
		assert.Equal(t, expected[i].key, iter.Key())
		assert.Equal(t, expected[i].val, iter.Val())
	}
	require.Nil(t, err)
	assert.False(t, iter.Valid())
	assert.Equal(t, 0, i)

	for ; err == nil && iter.Valid(); err = iter.Next() {
		assert.Equal(t, expected[i].key, iter.Key())
		assert.Equal(t, expected[i].val, iter.Val())

		err = iter.Prev()
		require.Nil(t, err)
		i--
		assert.Equal(t, expected[i].key, iter.Key())
		assert.Equal(t, expected[i].val, iter.Val())

		err = iter.Next()
		require.Nil(t, err)
		i += 2
	}
}

func TestMerge(t *testing.T) {
	a := []string{}
	b := []string{}
	testMerge(t, a, b)
	a = []string{"x", "z"}
	b = []string{}
	testMerge(t, a, b)
	a = []string{}
	b = []string{"x", "z"}
	testMerge(t, a, b)
	a = []string{"x", "z"}
	b = []string{"x", "z"}
	testMerge(t, a, b)
	a = []string{"x", "z"}
	b = []string{"w", "y"}
	testMerge(t, a, b)
	a, b = b, a
	testMerge(t, a, b)
}

type mergedEntry struct {
	value   string
	deleted bool
}

// The course's own merge test never moves in both directions, so this one
// moves randomly and checks every step against a model: the sorted list of
// distinct keys, with the entry of the highest-priority level for each.
func TestMergedIteratorMatchesAModel(t *testing.T) {
	random := rand.New(rand.NewSource(7))

	for round := 0; round < 300; round++ {
		levelCount := 1 + random.Intn(4)
		var levels MergedSortedKV
		model := map[string]mergedEntry{}

		for level := 0; level < levelCount; level++ {
			arr := &SortedArray{}
			for ch := 'a'; ch <= 'h'; ch++ {
				if random.Intn(2) == 0 {
					continue
				}
				key := string(ch)
				entry := mergedEntry{value: fmt.Sprintf("level%d", level), deleted: random.Intn(4) == 0}
				arr.Push([]byte(key), []byte(entry.value), entry.deleted)

				if _, taken := model[key]; !taken { // an upper level already has it
					model[key] = entry
				}
			}
			levels = append(levels, arr)
		}

		var expectedKeys []string
		for key := range model {
			expectedKeys = append(expectedKeys, key)
		}
		sort.Strings(expectedKeys)

		// Start either at the beginning or at a key found with Seek.
		var iter SortedKVIter
		var err error
		position := 0 // index into expectedKeys; -1 and len(expectedKeys) are out of range
		if random.Intn(2) == 0 {
			iter, err = levels.Iter()
		} else {
			target := string(rune('a' - 1 + random.Intn(10)))
			iter, err = levels.Seek([]byte(target))
			position = sort.SearchStrings(expectedKeys, target)
		}
		require.Nil(t, err)

		for step := 0; step < 60; step++ {
			where := fmt.Sprintf("round %d, step %d", round, step)

			inRange := 0 <= position && position < len(expectedKeys)
			require.Equal(t, inRange, iter.Valid(), where)
			if inRange {
				want := model[expectedKeys[position]]
				require.Equal(t, expectedKeys[position], string(iter.Key()), where)
				require.Equal(t, want.value, string(iter.Val()), where)
				require.Equal(t, want.deleted, iter.Deleted(), where)
			}

			if random.Intn(2) == 0 {
				if position < len(expectedKeys) {
					position++
				}
				require.Nil(t, iter.Next())
			} else {
				if position >= 0 {
					position--
				}
				require.Nil(t, iter.Prev())
			}
		}
	}
}

func TestMergedIteratorUpperLevelHidesLowerLevel(t *testing.T) {
	upper := &SortedArray{}
	upper.Push([]byte("a"), nil, true) // a was deleted in the upper level
	upper.Push([]byte("b"), []byte("new"), false)

	lower := &SortedArray{}
	lower.Push([]byte("a"), []byte("old"), false)
	lower.Push([]byte("b"), []byte("old"), false)
	lower.Push([]byte("c"), []byte("old"), false)

	merged := MergedSortedKV{upper, lower}

	type entry struct {
		key, val string
		deleted  bool
	}
	describe := func(iter SortedKVIter, err error) []entry {
		require.Nil(t, err)
		var entries []entry
		for ; err == nil && iter.Valid(); err = iter.Next() {
			entries = append(entries, entry{string(iter.Key()), string(iter.Val()), iter.Deleted()})
		}
		require.Nil(t, err)
		return entries
	}

	// The marker in the upper level is produced and hides "a" in the lower level.
	assert.Equal(t,
		[]entry{{"a", "", true}, {"b", "new", false}, {"c", "old", false}},
		describe(merged.Iter()))

	// Filtering removes the marker, and with it the key.
	iter, err := merged.Iter()
	require.Nil(t, err)
	assert.Equal(t,
		[]entry{{"b", "new", false}, {"c", "old", false}},
		describe(filterDeleted(iter)))
}

func TestSortedArraySetAndDelete(t *testing.T) {
	var arr SortedArray

	assert.True(t, arr.Set([]byte("b"), []byte("1")))
	assert.True(t, arr.Set([]byte("a"), []byte("2")))  // inserted before b: the order is kept
	assert.False(t, arr.Set([]byte("a"), []byte("2"))) // same value: nothing changes
	assert.True(t, arr.Set([]byte("a"), []byte("3")))

	assert.True(t, arr.Del([]byte("a")))  // becomes a marker
	assert.False(t, arr.Del([]byte("a"))) // already deleted
	assert.True(t, arr.Del([]byte("z")))  // may exist in a lower level: a marker is added

	type entry struct {
		key     string
		deleted bool
	}
	var got []entry
	iter, err := arr.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		got = append(got, entry{string(iter.Key()), iter.Deleted()})
	}
	require.Nil(t, err)
	assert.Equal(t, []entry{{"a", true}, {"b", false}, {"z", true}}, got)

	// setting a deleted key brings it back
	assert.True(t, arr.Set([]byte("a"), []byte("4")))
	iter, err = arr.Seek([]byte("a"))
	require.Nil(t, err)
	assert.False(t, iter.Deleted())
	assert.Equal(t, "4", string(iter.Val()))
}

func TestSortedArrayWithoutDeletionFlags(t *testing.T) {
	// An array built without the deleted array means "nothing is deleted".
	arr := SortedArray{keys: [][]byte{[]byte("a")}, vals: [][]byte{[]byte("1")}}

	iter, err := arr.Iter()
	require.Nil(t, err)
	assert.False(t, iter.Deleted())

	assert.True(t, arr.Set([]byte("b"), []byte("2"))) // works, and fills in the flags
	assert.Equal(t, 2, len(arr.deleted))
}

func TestSortedArrayKeepsItsOwnCopies(t *testing.T) {
	var arr SortedArray
	key, val := []byte("k"), []byte("v")
	arr.Set(key, val)

	key[0], val[0] = 'x', 'y' // the caller reuses its buffers
	assert.Equal(t, "k", string(arr.keys[0]))
	assert.Equal(t, "v", string(arr.vals[0]))
}

func TestSortedFile(t *testing.T) {
	sf := SortedFile{FileName: ".test_sorted_file"}
	defer os.Remove(sf.FileName)

	keys := [][]byte{[]byte("x"), []byte("x2"), []byte("y")}
	vals := [][]byte{[]byte("1"), []byte(""), []byte("234")}
	deleted := []bool{false, true, false}
	err := sf.CreateFromSorted(&SortedArray{keys, vals, deleted})
	require.Nil(t, err)
	defer sf.Close()
	assert.Equal(t, 3, sf.EstimatedSize())

	expected := []byte{
		3, 0, 0, 0, 0, 0, 0, 0,
		32, 0, 0, 0, 0, 0, 0, 0,
		43, 0, 0, 0, 0, 0, 0, 0,
		54, 0, 0, 0, 0, 0, 0, 0,
		1, 0, 0, 0, 1, 0, 0, 0, 0, 'x', '1',
		2, 0, 0, 0, 0, 0, 0, 0, 1, 'x', '2',
		1, 0, 0, 0, 3, 0, 0, 0, 0, 'y', '2', '3', '4',
	}
	data, err := os.ReadFile(sf.FileName)
	require.Nil(t, err)
	assert.Equal(t, expected, data)

	i := 0
	iter, err := sf.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		assert.Equal(t, keys[i], iter.Key())
		assert.Equal(t, vals[i], iter.Val())
		i++
	}
	require.Nil(t, err)

	iter, err = sf.Seek([]byte("xx"))
	require.Nil(t, err)
	assert.True(t, iter.Valid())
	assert.Equal(t, []byte("y"), iter.Key())
}

// sourceWithEstimate reports a different EstimatedSize than the number of
// entries it holds.
type sourceWithEstimate struct {
	SortedArray
	estimate int
}

func (source *sourceWithEstimate) EstimatedSize() int { return source.estimate }

func TestSortedFileRoundTripAndSeek(t *testing.T) {
	path := ".test_sorted_file_roundtrip"
	defer os.Remove(path)

	var keys, vals [][]byte
	for i := 0; i < 100; i++ {
		keys = append(keys, []byte(fmt.Sprintf("key%03d", i*2))) // even numbers leave gaps
		vals = append(vals, bytes.Repeat([]byte{'v'}, i%7))      // some values are empty
	}

	created := SortedFile{FileName: path}
	require.Nil(t, created.CreateFromSorted(&SortedArray{keys: keys, vals: vals}))
	require.Nil(t, created.Close())

	file := SortedFile{FileName: path}
	require.Nil(t, file.Open()) // a fresh instance reads what was written
	defer file.Close()
	assert.Equal(t, 100, file.EstimatedSize())

	// Walk forward over everything.
	count := 0
	iter, err := file.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		assert.Equal(t, string(keys[count]), string(iter.Key()))
		assert.Equal(t, string(vals[count]), string(iter.Val()))
		count++
	}
	require.Nil(t, err)
	assert.Equal(t, 100, count)

	// An exact key lands on it, a missing key lands on the next one.
	for i := range keys {
		iter, err := file.Seek(keys[i])
		require.Nil(t, err)
		require.True(t, iter.Valid())
		assert.Equal(t, string(keys[i]), string(iter.Key()))

		between := []byte(fmt.Sprintf("key%03d", i*2+1))
		iter, err = file.Seek(between)
		require.Nil(t, err)
		if i+1 < len(keys) {
			require.True(t, iter.Valid())
			assert.Equal(t, string(keys[i+1]), string(iter.Key()))
		} else {
			assert.False(t, iter.Valid())
		}
	}

	// Before the first key, and after the last key.
	iter, err = file.Seek([]byte("a"))
	require.Nil(t, err)
	assert.Equal(t, string(keys[0]), string(iter.Key()))
	require.Nil(t, iter.Prev())
	assert.False(t, iter.Valid())
	require.Nil(t, iter.Next())
	assert.Equal(t, string(keys[0]), string(iter.Key()))

	iter, err = file.Seek([]byte("zzz"))
	require.Nil(t, err)
	assert.False(t, iter.Valid())
	require.Nil(t, iter.Prev()) // stepping back from the end reaches the last key
	assert.Equal(t, string(keys[99]), string(iter.Key()))
}

func TestSortedFileRejectsBadSources(t *testing.T) {
	path := ".test_sorted_file_bad"
	defer os.Remove(path)

	keys := [][]byte{[]byte("a"), []byte("b")}
	vals := [][]byte{[]byte("1"), []byte("2")}
	badSources := map[string]SortedKV{
		"keys out of order":  &SortedArray{keys: [][]byte{[]byte("b"), []byte("a")}, vals: vals},
		"duplicate keys":     &SortedArray{keys: [][]byte{[]byte("a"), []byte("a")}, vals: vals},
		"estimate too small": &sourceWithEstimate{SortedArray{keys: keys, vals: vals}, 1},
	}

	for name, source := range badSources {
		file := SortedFile{FileName: path}
		assert.NotNil(t, file.CreateFromSorted(source), name)

		_, err := os.Stat(path)
		assert.True(t, os.IsNotExist(err), "%s: a failed create must not leave a file behind", name)
	}
}

func TestSortedFileKeepsDeletionMarkersAndAllowsAnOverestimate(t *testing.T) {
	path := ".test_sorted_file_deleted"
	droppedPath := ".test_sorted_file_dropped"
	defer os.Remove(path)
	defer os.Remove(droppedPath)

	source := &sourceWithEstimate{
		SortedArray: SortedArray{
			keys:    [][]byte{[]byte("a"), []byte("b"), []byte("c")},
			vals:    [][]byte{[]byte("1"), nil, []byte("3")},
			deleted: []bool{false, true, false},
		},
		estimate: 10, // room for 10 offsets is reserved, only 3 are used
	}

	type entry struct {
		key     string
		deleted bool
	}
	entriesOf := func(fileName string) []entry {
		file := SortedFile{FileName: fileName}
		require.Nil(t, file.Open())
		defer file.Close()

		var entries []entry
		iter, err := file.Iter()
		for ; err == nil && iter.Valid(); err = iter.Next() {
			entries = append(entries, entry{string(iter.Key()), iter.Deleted()})
		}
		require.Nil(t, err)
		return entries
	}

	// By default the deletion marker is written to the file ...
	created := SortedFile{FileName: path}
	require.Nil(t, created.CreateFromSorted(source))
	assert.Equal(t, 3, created.EstimatedSize())
	require.Nil(t, created.Close())
	assert.Equal(t,
		[]entry{{"a", false}, {"b", true}, {"c", false}},
		entriesOf(path))

	// ... and it is left out when the source is wrapped for the last level.
	dropped := SortedFile{FileName: droppedPath}
	require.Nil(t, dropped.CreateFromSorted(NoDeletedSortedKV{source}))
	assert.Equal(t, 2, dropped.EstimatedSize())
	require.Nil(t, dropped.Close())
	assert.Equal(t,
		[]entry{{"a", false}, {"c", false}},
		entriesOf(droppedPath))
}

func TestSortedFileDetectsCorruption(t *testing.T) {
	path := ".test_sorted_file_corrupt"
	defer os.Remove(path)

	keys := [][]byte{[]byte("a"), []byte("b"), []byte("c")}
	vals := [][]byte{[]byte("1"), []byte("22"), []byte("333")}
	created := SortedFile{FileName: path}
	require.Nil(t, created.CreateFromSorted(&SortedArray{keys: keys, vals: vals}))
	require.Nil(t, created.Close())

	// Cut the end of the last entry off: the header is still fine, so Open
	// works, but reading the last entry must fail instead of returning garbage.
	info, err := os.Stat(path)
	require.Nil(t, err)
	require.Nil(t, os.Truncate(path, info.Size()-2))

	file := SortedFile{FileName: path}
	require.Nil(t, file.Open())
	defer file.Close()

	iter, err := file.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
	}
	assert.NotNil(t, err)

	// Files whose header cannot be right are refused by Open.
	brokenFiles := map[string][]byte{
		"too short to hold the key count": {1, 2, 3},
		"claims an impossible key count":  bytes.Repeat([]byte{0xff}, 16),
	}
	for name, content := range brokenFiles {
		require.Nil(t, os.WriteFile(path, content, 0o644))
		broken := SortedFile{FileName: path}
		assert.NotNil(t, broken.Open(), name)
	}
}

func TestSortedFileEmptyMissingAndUnnamed(t *testing.T) {
	path := ".test_sorted_file_empty"
	defer os.Remove(path)

	assertEmpty := func(file *SortedFile) {
		assert.Equal(t, 0, file.EstimatedSize())

		iter, err := file.Iter()
		require.Nil(t, err)
		assert.False(t, iter.Valid())

		iter, err = file.Seek([]byte("x"))
		require.Nil(t, err)
		assert.False(t, iter.Valid())
	}

	// A file with no content has no keys.
	require.Nil(t, os.WriteFile(path, nil, 0o644))
	file := SortedFile{FileName: path}
	require.Nil(t, file.Open())
	assertEmpty(&file)
	require.Nil(t, file.Close())

	// A file that does not exist is created empty.
	require.Nil(t, os.Remove(path))
	require.Nil(t, file.Open())
	assertEmpty(&file)
	require.Nil(t, file.Close())
	_, err := os.Stat(path)
	assert.Nil(t, err)

	// With no name there is no file at all: an empty level in memory.
	unnamed := SortedFile{}
	require.Nil(t, unnamed.Open())
	assertEmpty(&unnamed)
	assert.Nil(t, unnamed.Close())
}
