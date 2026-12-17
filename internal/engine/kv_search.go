package engine

import "bytes"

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