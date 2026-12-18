package engine

import (
	"bytes"
	"errors"
	"os"
	"slices"
)

// compactionSuffix is added to the main file's name for the temporary file
// that Compact writes.
const compactionSuffix = ".tmp"

// KV is a sorted key-value store with two levels and a log:
//
//	log   every change is appended here first, so nothing is lost in a crash
//	mem   the newest changes, in memory (the "MemTable"), including deletions
//	main  an SSTable file with the older data
//
// A key can exist in both levels, and then mem wins. Reads look at both
// levels through a merged iterator. Compact moves everything into main and
// empties the log, so that neither memory nor the log grows without limit.
//
// If main.FileName is empty there is no file: main is an empty level, and
// the KV is purely in memory (apart from its log).
type KV struct {
	log  Log
	mem  SortedArray
	main SortedFile
}

// Open opens the log and the main file, and rebuilds mem from the log.
func (kv *KV) Open() error {
	if err := kv.log.Open(); err != nil {
		return err
	}
	if err := kv.main.Open(); err != nil {
		_ = kv.log.Close()
		return err
	}
	if err := kv.replayLog(); err != nil {
		_ = kv.log.Close()
		_ = kv.main.Close()
		return err
	}

	if kv.main.FileName != "" {
		_ = os.Remove(kv.main.FileName + compactionSuffix) // left over from a crash during Compact
	}
	return nil
}

func (kv *KV) Close() error {
	return errors.Join(kv.log.Close(), kv.main.Close())
}

// replayLog rebuilds mem from the log. Only the newest entry of each key
// matters, and a deletion is kept as a marker because the key may still
// exist in the main file.
func (kv *KV) replayLog() error {
	var entries []Entry
	for {
		var entry Entry
		endOfLog, err := kv.log.Read(&entry)
		if err != nil {
			return err
		}
		if endOfLog {
			break
		}
		entries = append(entries, entry)
	}

	kv.mem = newestEntries(entries)
	return nil
}

// newestEntries turns log entries (oldest first) into a SortedArray that
// holds the newest entry of each key. The sort is stable, so entries with
// the same key stay in log order and the last one of each key is its newest.
func newestEntries(entries []Entry) SortedArray {
	slices.SortStableFunc(entries, func(a, b Entry) int {
		return bytes.Compare(a.key, b.key)
	})

	var arr SortedArray
	for i, entry := range entries {
		isNewestForItsKey := i == len(entries)-1 || !bytes.Equal(entries[i+1].key, entry.key)
		if isNewestForItsKey {
			arr.Push(entry.key, entry.val, entry.deleted)
		}
	}
	return arr
}

// Seek returns an iterator at the first key that is greater than or equal
// to key, over both levels and without deleted keys. The iterator must not
// be used after the KV has been changed.
func (kv *KV) Seek(key []byte) (SortedKVIter, error) {
	merged := MergedSortedKV{&kv.mem, &kv.main} // mem first: it has priority
	iter, err := merged.Seek(key)
	if err != nil {
		return nil, err
	}
	return filterDeleted(iter)
}

// Get returns the value stored under key, and whether the key exists.
func (kv *KV) Get(key []byte) (val []byte, found bool, err error) {
	iter, err := kv.Seek(key)
	if err != nil {
		return nil, false, err
	}

	if iter.Valid() && bytes.Equal(iter.Key(), key) {
		return iter.Val(), true, nil
	}
	return nil, false, nil
}

// Set stores val under key, whether or not the key already exists.
func (kv *KV) Set(key []byte, val []byte) (updated bool, err error) {
	return kv.SetEx(key, val, ModeUpsert)
}

// SetEx stores val under key if mode allows it. It returns true only if
// the stored data actually changed. Whether the key exists, and what it
// holds, is decided from both levels.
func (kv *KV) SetEx(key []byte, val []byte, mode UpdateMode) (updated bool, err error) {
	current, keyExists, err := kv.Get(key)
	if err != nil {
		return false, err
	}

	if !mode.allowsWrite(keyExists) {
		return false, nil
	}
	if keyExists && bytes.Equal(current, val) {
		return false, nil // already holds this exact value
	}

	// Log first: memory must never hold a change the log does not have.
	if err := kv.log.Write(&Entry{key: key, val: val}); err != nil {
		return false, err
	}
	kv.mem.Set(key, val)
	return true, nil
}

// Del removes key. It returns true if the key existed.
func (kv *KV) Del(key []byte) (deleted bool, err error) {
	_, keyExists, err := kv.Get(key)
	if err != nil {
		return false, err
	}
	if !keyExists {
		return false, nil
	}

	if err := kv.log.Write(&Entry{key: key, deleted: true}); err != nil {
		return false, err
	}
	kv.mem.Del(key)
	return true, nil
}

// Compact merges mem into the main file and empties mem and the log.
//
//  1. Merge mem and main into a new file next to main. Nothing existing is
//     touched, so a crash here loses nothing.
//  2. Replace main with the new file by an atomic rename. After a crash
//     main is entirely the old file or entirely the new one.
//  3. Clear mem and the log. A crash before this point is harmless: the
//     log is replayed on top of a main that already holds those changes,
//     which gives the same result.
//
// Iterators obtained before Compact must not be used afterwards.
func (kv *KV) Compact() error {
	if kv.main.FileName == "" {
		return errors.New("cannot compact: the main file has no name (KV.main.FileName)")
	}
	tempPath := kv.main.FileName + compactionSuffix
	defer os.Remove(tempPath) // does nothing once the file has been renamed

	// 1. Merge into a new file.
	temp := SortedFile{FileName: tempPath}
	if err := temp.CreateFromSorted(MergedSortedKV{&kv.mem, &kv.main}); err != nil {
		return err
	}
	// Windows cannot rename a file that is open, or replace one that is.
	if err := temp.Close(); err != nil {
		return err
	}
	if err := kv.main.Close(); err != nil {
		return err
	}

	// 2. Switch to the new file.
	if err := renameSync(tempPath, kv.main.FileName); err != nil {
		_ = kv.main.Open() // keep using the old file
		return err
	}
	if err := kv.main.Open(); err != nil {
		return err
	}

	// 3. Everything in mem and in the log is now in the main file.
	kv.mem.Clear()
	return kv.log.Truncate()
}