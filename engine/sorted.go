package engine

import (
	"bytes"
	"slices"
)

// SortedKV is a collection of key-value pairs in ascending key order that
// is read through iterators. Several implement it: an in-memory array, an
// SSTable file, and a merge of other SortedKVs.
type SortedKV interface {
	// EstimatedSize is an upper bound for the number of entries. It is used
	// to reserve space when writing a file, and it may be larger than the
	// number of live keys, because merging drops duplicates and deletions.
	EstimatedSize() int

	Iter() (SortedKVIter, error)           // an iterator at the first entry
	Seek(key []byte) (SortedKVIter, error) // an iterator at the first key >= key
}

// SortedKVIter walks over a SortedKV in key order. Moving can fail because
// reading may involve the disk. Like all iterators here it has two
// out-of-range positions, before the first and after the last entry, and it
// can step back from either of them into range.
//
// Key and Val may only be called while Valid is true. Key slices are never
// modified in place, so they stay valid after the iterator moves.
type SortedKVIter interface {
	Valid() bool
	Key() []byte
	Val() []byte
	Deleted() bool // true if this entry is a deletion marker (tombstone)
	Next() error
	Prev() error
}

// filterDeleted wraps an iterator so that deletion markers are skipped.
// It is applied to the merged view of all levels: there, a marker has
// already hidden the older value of its key in the lower levels.
func filterDeleted(iter SortedKVIter) (SortedKVIter, error) {
	for iter.Valid() && iter.Deleted() {
		if err := iter.Next(); err != nil {
			return nil, err
		}
	}
	return NoDeletedIter{iter}, nil
}

// NoDeletedIter is an iterator that never stops at a deleted entry. It
// inherits every method of the iterator it wraps and overrides the two
// that move.
type NoDeletedIter struct {
	SortedKVIter
}

func (iter NoDeletedIter) Next() error {
	err := iter.SortedKVIter.Next()
	for err == nil && iter.Valid() && iter.Deleted() {
		err = iter.SortedKVIter.Next()
	}
	return err
}

func (iter NoDeletedIter) Prev() error {
	err := iter.SortedKVIter.Prev()
	for err == nil && iter.Valid() && iter.Deleted() {
		err = iter.SortedKVIter.Prev()
	}
	return err
}

// NoDeletedSortedKV is a SortedKV with its deletion markers left out. It is
// used when writing the last level of the tree, where there is nothing
// below for a marker to hide, so markers would only waste space.
type NoDeletedSortedKV struct {
	SortedKV
}

func (kv NoDeletedSortedKV) Iter() (SortedKVIter, error) {
	iter, err := kv.SortedKV.Iter()
	if err != nil {
		return nil, err
	}
	return filterDeleted(iter) // also skips a marker at the very start
}

func (kv NoDeletedSortedKV) Seek(key []byte) (SortedKVIter, error) {
	iter, err := kv.SortedKV.Seek(key)
	if err != nil {
		return nil, err
	}
	return filterDeleted(iter)
}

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

// searchKeys does a binary search over count sorted keys that need not be
// in memory: keyAt returns the key at a position, and may fail (for
// example on a disk read). It returns the index of the first key that is
// greater than or equal to target, and whether a key equal to target exists.
//
// If target is not present, pos is where it would have to be inserted to
// keep the keys sorted (it can be count, meaning "after the last key").
func searchKeys(count int, keyAt func(pos int) ([]byte, error), target []byte) (pos int, found bool, err error) {
	// Invariant: every key before low is smaller than target, and every
	// key from high onward is greater than or equal to target. The answer
	// always lies between low and high.
	low, high := 0, count

	for low < high {
		middle := low + (high-low)/2 // written this way to avoid overflow
		key, err := keyAt(middle)
		if err != nil {
			return 0, false, err
		}

		order := bytes.Compare(key, target)
		if order == 0 {
			found = true
		}
		if order < 0 {
			low = middle + 1 // key is too small, answer is to the right
		} else {
			high = middle // key could be the answer, keep it in range
		}
	}
	return low, found, nil
}

// findKeyPosition is searchKeys for keys held in memory.
func findKeyPosition(keys [][]byte, target []byte) (pos int, found bool) {
	pos, found, _ = searchKeys(len(keys), func(position int) ([]byte, error) {
		return keys[position], nil
	}, target)
	return pos, found
}

// MergedSortedKV presents several sorted levels as one sorted sequence.
// The levels are listed from the highest priority (the newest data) to the
// lowest. When a key exists in several levels, only the entry from the
// highest-priority level is produced, and that includes deletion markers,
// so that a marker in an upper level hides the key in the levels below.
type MergedSortedKV []SortedKV

var _ SortedKV = MergedSortedKV(nil)

// EstimatedSize is the sum of the levels' sizes: duplicates make the real
// number smaller, but never larger.
func (m MergedSortedKV) EstimatedSize() int {
	total := 0
	for _, level := range m {
		total += level.EstimatedSize()
	}
	return total
}

func (m MergedSortedKV) Iter() (SortedKVIter, error) {
	return m.openLevels(func(level SortedKV) (SortedKVIter, error) {
		return level.Iter()
	})
}

func (m MergedSortedKV) Seek(key []byte) (SortedKVIter, error) {
	return m.openLevels(func(level SortedKV) (SortedKVIter, error) {
		return level.Seek(key)
	})
}

func (m MergedSortedKV) openLevels(open func(SortedKV) (SortedKVIter, error)) (SortedKVIter, error) {
	levels := make([]SortedKVIter, len(m))
	for i, level := range m {
		iter, err := open(level)
		if err != nil {
			return nil, err
		}
		levels[i] = iter
	}

	iter := &MergedSortedKVIter{levels: levels, forward: true}
	iter.which = iter.pick(false)
	return iter, nil
}

// MergedSortedKVIter walks over a MergedSortedKV. It keeps one iterator per
// level, and the current entry is the one of level number which.
//
// The levels are kept in step with the current key K:
//
//	going forward:  every level sits at its first key >= K
//	going backward: every level sits at its last key <= K
//
// so only the levels that are at K have to move to reach the next key. To
// change direction, every level moves one step the other way, which puts
// all of them back into the other arrangement.
type MergedSortedKVIter struct {
	levels  []SortedKVIter
	which   int  // the level the current entry comes from; -1 when out of range
	forward bool // the direction of the last move
}

var _ SortedKVIter = (*MergedSortedKVIter)(nil)

func (iter *MergedSortedKVIter) Valid() bool {
	return iter.which >= 0
}

func (iter *MergedSortedKVIter) Key() []byte {
	ensure(iter.Valid(), "Key called on an iterator that is out of range")
	return iter.levels[iter.which].Key()
}

func (iter *MergedSortedKVIter) Val() []byte {
	ensure(iter.Valid(), "Val called on an iterator that is out of range")
	return iter.levels[iter.which].Val()
}

func (iter *MergedSortedKVIter) Deleted() bool {
	ensure(iter.Valid(), "Deleted called on an iterator that is out of range")
	return iter.levels[iter.which].Deleted()
}

// Next moves to the next (larger) key. Past the last key it stays there.
func (iter *MergedSortedKVIter) Next() error {
	if iter.forward && !iter.Valid() {
		return nil // already past the last key
	}
	return iter.move(true)
}

// Prev moves to the previous (smaller) key. Before the first key it stays there.
func (iter *MergedSortedKVIter) Prev() error {
	if !iter.forward && !iter.Valid() {
		return nil // already before the first key
	}
	return iter.move(false)
}

// move steps to the next key in the given direction.
func (iter *MergedSortedKVIter) move(forward bool) error {
	changingDirection := forward != iter.forward

	hadCurrentEntry := iter.Valid()
	var currentKey []byte
	if hadCurrentEntry {
		currentKey = iter.Key()
	}

	for _, level := range iter.levels {
		// Normally only the levels at the current key move: that also skips
		// the duplicates of the key in lower levels. When the direction
		// changes, every level has to move.
		atCurrentKey := hadCurrentEntry && level.Valid() && bytes.Equal(level.Key(), currentKey)
		if !changingDirection && !atCurrentKey {
			continue
		}

		var err error
		if forward {
			err = level.Next()
		} else {
			err = level.Prev()
		}
		if err != nil {
			return err
		}
	}

	iter.forward = forward
	iter.which = iter.pick(!forward)
	return nil
}

// pick chooses the level the current entry comes from: among the levels
// that are in range, the one with the smallest key (or the largest, if
// wantLargest). On equal keys the level with the lowest number, the
// highest priority, wins. It returns -1 if no level is in range.
func (iter *MergedSortedKVIter) pick(wantLargest bool) int {
	chosen := -1
	for i, level := range iter.levels {
		if !level.Valid() {
			continue
		}
		if chosen < 0 {
			chosen = i
			continue
		}

		order := bytes.Compare(level.Key(), iter.levels[chosen].Key())
		if (wantLargest && order > 0) || (!wantLargest && order < 0) {
			chosen = i
		}
	}
	return chosen
}
