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

// defaultGrowthFactor is used when KVOptions.GrowthFactor is not set to a
// useful value.
const defaultGrowthFactor = 2

// KVOptions are the settings of a KV.
type KVOptions struct {
	Dirpath string // the directory that holds all the files of the database

	// LSM-Tree parameters.

	// LogShreshold is the number of keys in the log at which Compact turns
	// the log into an SSTable. (The name is spelled as in the course's tests.)
	LogShreshold int

	// GrowthFactor is how many times bigger each level of the tree must be
	// than the level above it. A value of 1 or less cannot keep the number of
	// levels small, so it means 2. A bigger factor gives fewer levels but
	// more merging.
	GrowthFactor float32
}

func (options KVOptions) growthFactor() float32 {
	if options.GrowthFactor <= 1 {
		return defaultGrowthFactor
	}
	return options.GrowthFactor
}

// KV is a sorted key-value store, an LSM-Tree:
//
//	log   every change is appended here first, so nothing is lost in a crash
//	mem   the newest changes, in memory (the "MemTable"), including deletions
//	main  SSTable levels, from the newest and smallest to the oldest and biggest
//
// A key can exist in several levels, and then the newest one wins. Reads
// look at all levels through a merged iterator. Compact turns the log into
// a new level and merges levels that are too close in size, so that the
// number of levels stays small. The metadata store records the list of
// level files, so that switching to a new list is atomic.
type KV struct {
	Options KVOptions
	meta    KVMetaStore
	log     Log
	mem     SortedArray
	main    []*SortedFile
	version uint64 // the version of the last SSTable that was created
}

// Open opens the database in Options.Dirpath, creating the directory and
// the files if necessary. If it fails, nothing stays open.
func (kv *KV) Open() (err error) {
	var opened multiCloser
	defer func() {
		if err != nil {
			_ = opened.Close() // undo whatever was opened
			kv.main = nil
		}
	}()

	dir := kv.Options.Dirpath
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	kv.meta.slots[0].FileName = filepath.Join(dir, metaFileName0)
	kv.meta.slots[1].FileName = filepath.Join(dir, metaFileName1)
	kv.log.FileName = filepath.Join(dir, logFileName)

	// The metadata says which SSTables make up the levels.
	if err = kv.meta.Open(); err != nil {
		return err
	}
	opened = append(opened, &kv.meta)

	state := kv.meta.Get()
	kv.version = state.Version
	kv.main = nil
	for _, name := range state.SSTables {
		path := filepath.Join(dir, name)
		if _, statErr := os.Stat(path); statErr != nil {
			return fmt.Errorf("the metadata refers to SSTable %q, which cannot be found: %w", name, statErr)
		}

		file := &SortedFile{FileName: path}
		if err = file.Open(); err != nil {
			return err
		}
		opened = append(opened, file)
		kv.main = append(kv.main, file)
	}

	if err = kv.log.Open(); err != nil {
		return err
	}
	opened = append(opened, &kv.log)

	if err = kv.replayLog(); err != nil {
		return err
	}
	kv.removeUnusedSSTables()
	return nil
}

// Close closes everything that Open opened. Closing twice does no harm.
func (kv *KV) Close() error {
	errs := []error{kv.log.Close()}
	for _, file := range kv.main {
		errs = append(errs, file.Close())
	}
	errs = append(errs, kv.meta.Close())

	kv.main = nil
	return errors.Join(errs...)
}

// removeUnusedSSTables deletes the SSTable files that the metadata does not
// refer to: leftovers of a Compact that crashed or failed. This is safe
// here, because at Open the metadata is the known state of the disk.
func (kv *KV) removeUnusedSSTables() {
	entries, err := os.ReadDir(kv.Options.Dirpath)
	if err != nil {
		return
	}

	inUse := map[string]bool{}
	for _, name := range kv.meta.Get().SSTables {
		inUse[name] = true
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, sstablePrefix) && !inUse[name] {
			_ = os.Remove(filepath.Join(kv.Options.Dirpath, name))
		}
	}
}

// replayLog rebuilds mem from the log. Only the newest entry of each key
// matters, and a deletion is kept as a marker because the key may still
// exist in an SSTable.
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
// to key, over all levels and without deleted keys. The iterator must not
// be used after the KV has been changed.
func (kv *KV) Seek(key []byte) (SortedKVIter, error) {
	levels := MergedSortedKV{&kv.mem} // the newest data comes first and wins
	for _, file := range kv.main {
		levels = append(levels, file)
	}

	iter, err := levels.Seek(key)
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
// holds, is decided from all levels.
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

// ---- compaction ----

// Compact keeps the tree in shape:
//
//  1. If the log holds at least Options.LogShreshold keys, it is turned
//     into a new SSTable on top of the others (compactLog).
//  2. Neighbouring levels that are too close in size are merged into one
//     (compactSSTable), from the top, until none are.
//
// Nothing calls it automatically yet: a single merge can take long, and
// doing it in the background needs concurrency.
//
// Iterators obtained before Compact must not be used afterwards.
func (kv *KV) Compact() error {
	size := kv.mem.EstimatedSize()
	if size > 0 && size >= kv.Options.LogShreshold {
		if err := kv.compactLog(); err != nil {
			return err
		}
	}

	for level := 0; level < len(kv.main)-1; {
		if !kv.shouldMerge(level) {
			level++
			continue
		}
		if err := kv.compactSSTable(level); err != nil {
			return err
		}
		// The merged level is a different size now: check the one above it again.
		if level > 0 {
			level--
		}
	}
	return nil
}

// shouldMerge reports whether a level is too close in size to the level
// below it. The lower level must have at least GrowthFactor times as many
// keys as the upper one, otherwise the two are merged.
func (kv *KV) shouldMerge(level int) bool {
	upper := float32(kv.main[level].EstimatedSize())
	lower := float32(kv.main[level+1].EstimatedSize())
	return lower < kv.Options.growthFactor()*upper
}

// compactLog turns mem into a new SSTable on top of the existing levels,
// and empties mem and the log.
//
// If a crash comes after the new level has been recorded but before the log
// is emptied, the log is replayed on top of a level that already holds
// those changes, which gives the same result.
func (kv *KV) compactLog() error {
	var source SortedKV = &kv.mem
	if len(kv.main) == 0 {
		// The new SSTable is the last level: nothing below it needs to be hidden.
		source = NoDeletedSortedKV{source}
	}

	newFile, err := kv.createSSTable(source)
	if err != nil {
		return err
	}

	levels := slices.Insert(slices.Clone(kv.main), 0, newFile)
	if err := kv.commitLevels(levels); err != nil {
		_ = newFile.Close() // the file stays on disk: see commitLevels
		return err
	}
	kv.main = levels

	kv.mem.Clear()
	return kv.log.Truncate()
}

// compactSSTable merges the level and the one below it into a single level.
//
// The newer level wins on duplicate keys. If the lower level is the last
// one, deletion markers are dropped, since there is nothing below them.
func (kv *KV) compactSSTable(level int) error {
	upper, lower := kv.main[level], kv.main[level+1]

	var source SortedKV = MergedSortedKV{upper, lower}
	if level+2 == len(kv.main) {
		source = NoDeletedSortedKV{source}
	}

	merged, err := kv.createSSTable(source)
	if err != nil {
		return err
	}

	levels := slices.Replace(slices.Clone(kv.main), level, level+2, merged)
	if err := kv.commitLevels(levels); err != nil {
		_ = merged.Close()
		return err
	}
	kv.main = levels

	// The two merged files are no longer referenced: close and delete them.
	// If a delete fails, the next Open removes the file.
	for _, old := range []*SortedFile{upper, lower} {
		fileName := old.FileName
		_ = old.Close()
		_ = os.Remove(fileName)
	}
	return nil
}

// createSSTable writes the entries of source to a new SSTable with a file
// name that has never been used, and returns it, open.
//
// The version grows even if writing fails, so that a name is never used
// twice, even if a failed attempt left its file behind.
func (kv *KV) createSSTable(source SortedKV) (*SortedFile, error) {
	kv.version++
	fileName := fmt.Sprintf("%s%d", sstablePrefix, kv.version)

	file := &SortedFile{FileName: filepath.Join(kv.Options.Dirpath, fileName)}
	if err := file.CreateFromSorted(source); err != nil {
		return nil, err
	}
	return file, nil
}

// commitLevels records a new list of levels in the metadata store. This is
// the atomic switch: after a crash the database uses the old list or the
// new one.
//
// If it fails, the state of the disk is unknown: it may already point to the
// new list. So the caller keeps using the old levels in memory, and must NOT
// delete the new file, because the disk may now refer to it. The next Open
// removes whatever is not in use.
func (kv *KV) commitLevels(levels []*SortedFile) error {
	names := make([]string, len(levels))
	for i, file := range levels {
		names[i] = filepath.Base(file.FileName)
	}
	return kv.meta.Set(KVMetaData{Version: kv.version, SSTables: names})
}