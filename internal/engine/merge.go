package engine

import "bytes"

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