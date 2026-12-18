package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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