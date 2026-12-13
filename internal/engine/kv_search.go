package engine

import "bytes"

// findKeyPosition does a binary search in keys, which must be sorted in
// ascending byte order. It returns the index of the first key that is
// greater than or equal to target, and whether that key equals target.
//
// If target is not present, pos is where it would have to be inserted to
// keep keys sorted (it can be len(keys), meaning "after the last key").
func findKeyPosition(keys [][]byte, target []byte) (pos int, found bool) {
	// Invariant: every key before low is smaller than target, and every
	// key from high onward is greater than or equal to target. The answer
	// always lies between low and high.
	low, high := 0, len(keys)

	for low < high {
		middle := low + (high-low)/2 // written this way to avoid overflow
		if bytes.Compare(keys[middle], target) < 0 {
			low = middle + 1 // keys[middle] is too small, answer is to the right
		} else {
			high = middle // keys[middle] could be the answer, keep it in range
		}
	}

	found = low < len(keys) && bytes.Equal(keys[low], target)
	return low, found
}
