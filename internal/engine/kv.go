package engine

import (
	"bytes"
	"slices"
)

// KV is a key-value store that keeps its keys sorted. The keys live in one
// array and each value sits at the same position in a second array:
//
//	keys: [ "a", "c", "e" ]
//	vals: [  1,   2,   3  ]
//
// Every change is written to the log first, so the arrays can always be
// rebuilt by reading the log again.
type KV struct {
	log  Log
	keys [][]byte // sorted ascending, no duplicates
	vals [][]byte // vals[i] is the value of keys[i]
}

// Open opens the log and rebuilds the sorted arrays from it.
func (kv *KV) Open() error {
	if err := kv.log.Open(); err != nil {
		return err
	}

	entries, err := kv.readAllLogEntries()
	if err != nil {
		_ = kv.log.Close()
		return err
	}

	kv.keys, kv.vals = currentStateSortedByKey(entries)
	return nil
}

func (kv *KV) Close() error { return kv.log.Close() }

// readAllLogEntries reads the whole log, oldest entry first.
func (kv *KV) readAllLogEntries() ([]Entry, error) {
	var entries []Entry
	for {
		var entry Entry
		endOfLog, err := kv.log.Read(&entry)
		if err != nil {
			return nil, err
		}
		if endOfLog {
			return entries, nil
		}
		entries = append(entries, entry)
	}
}

// currentStateSortedByKey turns log entries (oldest first) into sorted
// key and value arrays holding the current state.
//
// The sort is stable, so entries with the same key stay in log order and
// the last one of each key is its newest. Only that last entry counts: if
// it is a delete, the key is gone.
func currentStateSortedByKey(entries []Entry) (keys, vals [][]byte) {
	slices.SortStableFunc(entries, func(a, b Entry) int {
		return bytes.Compare(a.key, b.key)
	})

	for i, entry := range entries {
		isNewestForItsKey := i == len(entries)-1 || !bytes.Equal(entries[i+1].key, entry.key)
		if isNewestForItsKey && !entry.deleted {
			keys = append(keys, entry.key)
			vals = append(vals, entry.val)
		}
	}
	return keys, vals
}

// Get returns the value stored under key, and whether the key exists.
func (kv *KV) Get(key []byte) (val []byte, found bool, err error) {
	pos, found := findKeyPosition(kv.keys, key)
	if !found {
		return nil, false, nil
	}
	return kv.vals[pos], true, nil
}

// Set stores val under key, whether or not the key already exists.
func (kv *KV) Set(key []byte, val []byte) (updated bool, err error) {
	return kv.SetEx(key, val, ModeUpsert)
}

// SetEx stores val under key if mode allows it. It returns true only if
// the stored data actually changed.
func (kv *KV) SetEx(key []byte, val []byte, mode UpdateMode) (updated bool, err error) {
	pos, keyExists := findKeyPosition(kv.keys, key)

	if !mode.allowsWrite(keyExists) {
		return false, nil
	}
	if keyExists && bytes.Equal(kv.vals[pos], val) {
		return false, nil // already holds this exact value
	}

	// Log first: the arrays must never hold a change the log does not have.
	if err := kv.log.Write(&Entry{key: key, val: val}); err != nil {
		return false, err
	}

	// Copy both slices. The caller may reuse its buffers, and a stored key
	// that changes would break the sorted order.
	storedVal := slices.Clone(val)
	if keyExists {
		kv.vals[pos] = storedVal
	} else {
		kv.keys = slices.Insert(kv.keys, pos, slices.Clone(key))
		kv.vals = slices.Insert(kv.vals, pos, storedVal)
	}
	return true, nil
}

// Del removes key. It returns true if the key existed.
func (kv *KV) Del(key []byte) (deleted bool, err error) {
	pos, keyExists := findKeyPosition(kv.keys, key)
	if !keyExists {
		return false, nil
	}

	if err := kv.log.Write(&Entry{key: key, deleted: true}); err != nil {
		return false, err
	}

	kv.keys = slices.Delete(kv.keys, pos, pos+1)
	kv.vals = slices.Delete(kv.vals, pos, pos+1)
	return true, nil
}
