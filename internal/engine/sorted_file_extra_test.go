package engine

import (
	"bytes"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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