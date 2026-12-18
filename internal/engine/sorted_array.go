package engine

import (
	"bytes"
	"slices"
)

// SortedArray holds key-value pairs sorted by key, in three parallel
// arrays. It is the in-memory level of the KV (the "MemTable"), so it also
// has to remember deletions: a deleted key stays in the array as a marker
// ("tombstone"), because the key may still exist in a lower level.
//
// deleted may be nil, which means that nothing is deleted.
type SortedArray struct {
	keys    [][]byte
	vals    [][]byte
	deleted []bool
}

var _ SortedKV = (*SortedArray)(nil)

func (arr *SortedArray) EstimatedSize() int {
	return len(arr.keys)
}

func (arr *SortedArray) Iter() (SortedKVIter, error) {
	return arr.iteratorAt(0), nil
}

func (arr *SortedArray) Seek(key []byte) (SortedKVIter, error) {
	pos, _ := findKeyPosition(arr.keys, key)
	return arr.iteratorAt(pos), nil
}

// iteratorAt returns an iterator that looks at the array as it is now. It
// must not be used after the array has been changed.
func (arr *SortedArray) iteratorAt(pos int) *SortedArrayIter {
	return &SortedArrayIter{keys: arr.keys, vals: arr.vals, deleted: arr.deleted, pos: pos}
}

// Clear removes every entry.
func (arr *SortedArray) Clear() {
	arr.keys, arr.vals, arr.deleted = nil, nil, nil
}

// Push appends an entry at the end. Its key must be larger than the last
// key. The array keeps key and val as given, without copying them.
func (arr *SortedArray) Push(key, val []byte, deleted bool) {
	ensure(len(arr.keys) == 0 || bytes.Compare(arr.keys[len(arr.keys)-1], key) < 0,
		"Push: keys must be added in ascending order")

	arr.fillDeleted()
	arr.keys = append(arr.keys, key)
	arr.vals = append(arr.vals, val)
	arr.deleted = append(arr.deleted, deleted)
}

// Set stores val under key, inserting the key or overwriting it, and
// bringing it back if it was deleted. It reports whether anything changed.
// The array keeps its own copies of key and val.
func (arr *SortedArray) Set(key, val []byte) (changed bool) {
	arr.fillDeleted()

	pos, found := findKeyPosition(arr.keys, key)
	if !found {
		arr.insertAt(pos, slices.Clone(key), slices.Clone(val), false)
		return true
	}

	if !arr.deleted[pos] && bytes.Equal(arr.vals[pos], val) {
		return false
	}
	arr.vals[pos] = slices.Clone(val)
	arr.deleted[pos] = false
	return true
}

// Del marks key as deleted. If the key is not in the array yet, a marker
// is added anyway, since the key may exist in a lower level. It reports
// whether anything changed.
func (arr *SortedArray) Del(key []byte) (changed bool) {
	arr.fillDeleted()

	pos, found := findKeyPosition(arr.keys, key)
	if !found {
		arr.insertAt(pos, slices.Clone(key), nil, true)
		return true
	}

	if arr.deleted[pos] {
		return false
	}
	arr.vals[pos] = nil
	arr.deleted[pos] = true
	return true
}

func (arr *SortedArray) insertAt(pos int, key, val []byte, deleted bool) {
	arr.keys = slices.Insert(arr.keys, pos, key)
	arr.vals = slices.Insert(arr.vals, pos, val)
	arr.deleted = slices.Insert(arr.deleted, pos, deleted)
}

// fillDeleted makes the deleted array as long as the keys array, so that
// an array built without deletion flags can be changed.
func (arr *SortedArray) fillDeleted() {
	if missing := len(arr.keys) - len(arr.deleted); missing > 0 {
		arr.deleted = append(arr.deleted, make([]bool, missing)...)
	}
}

// SortedArrayIter walks over a SortedArray. The two out-of-range positions
// are -1 and len(keys).
type SortedArrayIter struct {
	keys    [][]byte
	vals    [][]byte
	deleted []bool
	pos     int
}

var _ SortedKVIter = (*SortedArrayIter)(nil)

func (iter *SortedArrayIter) Valid() bool {
	return 0 <= iter.pos && iter.pos < len(iter.keys)
}

func (iter *SortedArrayIter) Key() []byte {
	ensure(iter.Valid(), "Key called on an iterator that is out of range")
	return iter.keys[iter.pos]
}

func (iter *SortedArrayIter) Val() []byte {
	ensure(iter.Valid(), "Val called on an iterator that is out of range")
	return iter.vals[iter.pos]
}

func (iter *SortedArrayIter) Deleted() bool {
	ensure(iter.Valid(), "Deleted called on an iterator that is out of range")
	return iter.pos < len(iter.deleted) && iter.deleted[iter.pos]
}

func (iter *SortedArrayIter) Next() error {
	if iter.pos < len(iter.keys) {
		iter.pos++
	}
	return nil
}

func (iter *SortedArrayIter) Prev() error {
	if iter.pos >= 0 {
		iter.pos--
	}
	return nil
}