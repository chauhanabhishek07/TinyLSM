package engine

import (
	"bytes"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// miscountedSource announces a different number of keys than it contains.
type miscountedSource struct {
	SortedArray
	announcedSize int
}

func (source *miscountedSource) Size() int { return source.announcedSize }

func TestSortedFileRoundTripAndSeek(t *testing.T) {
	path := ".test_sorted_file_roundtrip"
	defer os.Remove(path)

	var keys, vals [][]byte
	for i := 0; i < 100; i++ {
		keys = append(keys, []byte(fmt.Sprintf("key%03d", i*2))) // even numbers leave gaps
		vals = append(vals, bytes.Repeat([]byte{'v'}, i%7))      // some values are empty
	}

	created := SortedFile{FileName: path}
	require.Nil(t, created.CreateFromSorted(&SortedArray{keys, vals}))
	require.Nil(t, created.Close())

	file := SortedFile{FileName: path}
	require.Nil(t, file.Open()) // a fresh instance reads what was written
	defer file.Close()
	assert.Equal(t, 100, file.Size())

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
		"keys out of order": &SortedArray{[][]byte{[]byte("b"), []byte("a")}, vals},
		"duplicate keys":    &SortedArray{[][]byte{[]byte("a"), []byte("a")}, vals},
		"too many keys":     &miscountedSource{SortedArray{keys, vals}, 1},
		"too few keys":      &miscountedSource{SortedArray{keys, vals}, 3},
	}

	for name, source := range badSources {
		file := SortedFile{FileName: path}
		assert.NotNil(t, file.CreateFromSorted(source), name)

		_, err := os.Stat(path)
		assert.True(t, os.IsNotExist(err), "%s: a failed create must not leave a file behind", name)
	}
}

func TestSortedFileDetectsCorruption(t *testing.T) {
	path := ".test_sorted_file_corrupt"
	defer os.Remove(path)

	keys := [][]byte{[]byte("a"), []byte("b"), []byte("c")}
	vals := [][]byte{[]byte("1"), []byte("22"), []byte("333")}
	created := SortedFile{FileName: path}
	require.Nil(t, created.CreateFromSorted(&SortedArray{keys, vals}))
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
	headerlessFiles := map[string][]byte{
		"too short to hold the key count": {1, 2, 3},
		"claims an impossible key count":  bytes.Repeat([]byte{0xff}, 16),
	}
	for name, content := range headerlessFiles {
		require.Nil(t, os.WriteFile(path, content, 0o644))
		broken := SortedFile{FileName: path}
		assert.NotNil(t, broken.Open(), name)
	}
}