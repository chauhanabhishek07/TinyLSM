package engine

import "bytes"

// RangedKVIter walks over a KV like its iterator, but stops at a bound.
type RangedKVIter struct {
	iter SortedKVIter
	stop []byte
	desc bool // true: walk toward smaller keys
}

// Range returns an iterator over the keys between start and stop, both
// inclusive, as the transaction sees the data:
//
//	desc == false: start <= key <= stop, in ascending order
//	desc == true:  start >= key >= stop, in descending order
func (tx *KVTX) Range(start, stop []byte, desc bool) (*RangedKVIter, error) {
	iter, err := tx.Seek(start)
	if err != nil {
		return nil, err
	}

	// Seek lands on the first key >= start. Walking downward we need the
	// last key <= start instead, which is one step back, unless Seek
	// landed exactly on start.
	if desc {
		landedOnLargerKey := !iter.Valid() || bytes.Compare(iter.Key(), start) > 0
		if landedOnLargerKey {
			if err := iter.Prev(); err != nil {
				return nil, err
			}
		}
	}

	return &RangedKVIter{iter: iter, stop: stop, desc: desc}, nil
}

// Range is Range of an untracked view of the committed data: see
// readOnlyView. For concurrent code, use a transaction.
func (kv *KV) Range(start, stop []byte, desc bool) (*RangedKVIter, error) {
	return kv.readOnlyView().Range(start, stop, desc)
}
// Valid reports whether the iterator points at an entry that is still
// inside the range.
func (iter *RangedKVIter) Valid() bool {
	if !iter.iter.Valid() {
		return false
	}

	comparedToStop := bytes.Compare(iter.iter.Key(), iter.stop)
	if iter.desc {
		return comparedToStop >= 0
	}
	return comparedToStop <= 0
}

func (iter *RangedKVIter) Key() []byte {
	ensure(iter.Valid(), "Key called on an iterator that is out of range")
	return iter.iter.Key()
}

func (iter *RangedKVIter) Val() []byte {
	ensure(iter.Valid(), "Val called on an iterator that is out of range")
	return iter.iter.Val()
}

// Next moves one entry in the direction of travel. It does nothing once
// the iterator is no longer valid.
func (iter *RangedKVIter) Next() error {
	if !iter.Valid() {
		return nil
	}
	if iter.desc {
		return iter.iter.Prev()
	}
	return iter.iter.Next()
}