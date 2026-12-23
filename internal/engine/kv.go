package engine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The files of a database, inside KVOptions.Dirpath.
const (
	logFileName   = "kv_log"
	metaFileName0 = "meta0"
	metaFileName1 = "meta1"
	sstablePrefix = "sstable_" // followed by the version number
)

// KVOptions are the settings of a KV.
type KVOptions struct {
	Dirpath string // the directory that holds all the files of the database
}

// KV is a sorted key-value store with two levels and a log:
//
//	log   every change is appended here first, so nothing is lost in a crash
//	mem   the newest changes, in memory (the "MemTable"), including deletions
//	main  an SSTable file with the older data
//
// A key can exist in both levels, and then mem wins. Reads look at both
// levels through a merged iterator. Compact moves everything into a new
// main file, and the metadata store records which file is the current one.
type KV struct {
	Options KVOptions
	meta    KVMetaStore
	log     Log
	mem     SortedArray
	main    SortedFile
	version uint64 // the version of the last SSTable that was created

	opened multiCloser // what Open has opened, so Close (and a failed Open) can close it
}

// Open opens the database in Options.Dirpath, creating the directory and
// the files if necessary. If it fails, nothing stays open.
func (kv *KV) Open() (err error) {
	defer func() {
		if err != nil {
			_ = kv.Close() // undo whatever was opened
		}
	}()

	dir := kv.Options.Dirpath
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	kv.meta.slots[0].FileName = filepath.Join(dir, metaFileName0)
	kv.meta.slots[1].FileName = filepath.Join(dir, metaFileName1)
	kv.log.FileName = filepath.Join(dir, logFileName)

	// The metadata says which SSTable is the main one.
	if err = kv.meta.Open(); err != nil {
		return err
	}
	kv.opened = append(kv.opened, &kv.meta)

	state := kv.meta.Get()
	kv.version = state.Version
	kv.main = SortedFile{} // no file yet: an empty level
	if state.SSTable != "" {
		path := filepath.Join(dir, state.SSTable)
		if _, statErr := os.Stat(path); statErr != nil {
			return fmt.Errorf("the metadata refers to SSTable %q, which cannot be found: %w", state.SSTable, statErr)
		}
		kv.main.FileName = path
	}
	if err = kv.main.Open(); err != nil {
		return err
	}
	kv.opened = append(kv.opened, &kv.main)

	if err = kv.log.Open(); err != nil {
		return err
	}
	kv.opened = append(kv.opened, &kv.log)

	if err = kv.replayLog(); err != nil {
		return err
	}
	kv.removeUnusedSSTables()
	return nil
}

// Close closes everything that Open opened. Closing twice does no harm.
func (kv *KV) Close() error {
	return kv.opened.Close()
}

// removeUnusedSSTables deletes the SSTable files that the metadata does not
// refer to: leftovers of a Compact that crashed or failed. This is safe
// here, because at Open the metadata is the known state of the disk.
func (kv *KV) removeUnusedSSTables() {
	entries, err := os.ReadDir(kv.Options.Dirpath)
	if err != nil {
		return
	}

	current := kv.meta.Get().SSTable
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, sstablePrefix) && name != current {
			_ = os.Remove(filepath.Join(kv.Options.Dirpath, name))
		}
	}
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

// Compact merges mem into a new main file, switches to it, and empties mem
// and the log.
//
//  1. Merge mem and main into a new file with a name that was never used.
//     Nothing existing is touched, so a crash here loses nothing.
//  2. Record the new file name in the metadata store. This is the atomic
//     switch: after a crash the database uses the old file or the new one.
//  3. Close and delete the old file, and clear mem and the log. A crash
//     before the log is cleared is harmless: the log is replayed on top of
//     a main file that already holds those changes, which gives the same
//     result.
//
// If step 2 fails, the state of the disk is unknown: it may already point
// to the new file. So the KV keeps using the old file in memory, and the
// new file is NOT deleted (the next Open cleans up whatever is unused).
//
// Iterators obtained before Compact must not be used afterwards.
func (kv *KV) Compact() error {
	// The version also grows when this attempt fails, so that a file name is
	// never used twice, even if a failed attempt left its file behind.
	kv.version++
	fileName := fmt.Sprintf("%s%d", sstablePrefix, kv.version)
	newMain := SortedFile{FileName: filepath.Join(kv.Options.Dirpath, fileName)}

	// 1. Merge into a new file.
	if err := newMain.CreateFromSorted(MergedSortedKV{&kv.mem, &kv.main}); err != nil {
		return err
	}

	// 2. Switch to the new file.
	if err := kv.meta.Set(KVMetaData{Version: kv.version, SSTable: fileName}); err != nil {
		_ = newMain.Close()
		return err
	}

	// 3. Use the new file, and clean up.
	oldFileName := kv.main.FileName
	closeErr := kv.main.Close()
	kv.main = newMain // the closer list points at the kv.main field, so it stays valid
	if oldFileName != "" {
		_ = os.Remove(oldFileName) // if this fails, the next Open removes it
	}

	kv.mem.Clear()
	return errors.Join(closeErr, kv.log.Truncate())
}