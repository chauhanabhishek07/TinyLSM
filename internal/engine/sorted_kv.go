package engine

// SortedKV is a collection of key-value pairs in ascending key order that
// is read through iterators. Several implement it: an in-memory array, an
// SSTable file, and a merge of other SortedKVs.
type SortedKV interface {
	// EstimatedSize is an upper bound for the number of entries. It is used
	// to reserve space when writing a file, and it may be larger than the
	// number of live keys, because merging drops duplicates and deletions.
	EstimatedSize() int

	Iter() (SortedKVIter, error)               // an iterator at the first entry
	Seek(key []byte) (SortedKVIter, error)     // an iterator at the first key >= key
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