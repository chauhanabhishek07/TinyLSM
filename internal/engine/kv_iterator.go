package engine

// KVIterator walks over the entries of a KV in ascending key order.
//
// It looks at the KV's arrays as they were when Seek was called, so the
// KV must not be written to while an iterator is in use.
type KVIterator struct {
	keys [][]byte
	vals [][]byte

	// pos is the index of the current entry. Two extra positions mean
	// "out of range": -1 (before the first entry) and len(keys) (after
	// the last one). Next and Prev can step back from them into range.
	pos int
}

// Seek returns an iterator positioned at the first entry whose key is
// greater than or equal to key. If there is none, the iterator is out of
// range (Valid reports false).
func (kv *KV) Seek(key []byte) (*KVIterator, error) {
	pos, _ := findKeyPosition(kv.keys, key)
	return &KVIterator{keys: kv.keys, vals: kv.vals, pos: pos}, nil
}

// Valid reports whether the iterator points at an entry. Check it before
// calling Key or Val.
func (iter *KVIterator) Valid() bool {
	return 0 <= iter.pos && iter.pos < len(iter.keys)
}

// Key returns the key of the current entry.
func (iter *KVIterator) Key() []byte {
	ensure(iter.Valid(), "Key called on an iterator that is out of range")
	return iter.keys[iter.pos]
}

// Val returns the value of the current entry.
func (iter *KVIterator) Val() []byte {
	ensure(iter.Valid(), "Val called on an iterator that is out of range")
	return iter.vals[iter.pos]
}

// Next moves to the next (larger) key. Moving past the last entry makes
// the iterator out of range; it never moves further than that.
func (iter *KVIterator) Next() error {
	if iter.pos < len(iter.keys) {
		iter.pos++
	}
	return nil
}

// Prev moves to the previous (smaller) key. Moving before the first
// entry makes the iterator out of range; it never moves further than that.
func (iter *KVIterator) Prev() error {
	if iter.pos >= 0 {
		iter.pos--
	}
	return nil
}
