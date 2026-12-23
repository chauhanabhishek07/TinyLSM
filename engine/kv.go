package engine

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

	// AutoCompact runs Compact in a background goroutine after commits.
	AutoCompact bool
}

func (options KVOptions) growthFactor() float32 {
	if options.GrowthFactor <= 1 {
		return defaultGrowthFactor
	}
	return options.GrowthFactor
}

// KV is a sorted key-value store, an LSM-Tree:
//
//	log   every committed transaction is appended here first, so nothing is
//	      lost in a crash
//	mem   the newest changes, in memory (the "MemTable"), including deletions
//	main  SSTable levels, from the newest and smallest to the oldest and biggest
//
// All reads and changes go through transactions (see KVTX), which are
// isolated from each other by snapshots and conflict detection. KV also
// offers single operations, each of which is a transaction by itself.
//
// A KV can be used from several goroutines. Two locks are involved:
//
//	mu       protects the fields below. It is only ever held for short,
//	         memory-only work, so starting a transaction never waits for the disk.
//	commit   makes commits one at a time, and also covers log compaction.
//	         It is held during disk writes. When both are needed, commit
//	         is taken first.
type KV struct {
	Options KVOptions
	meta    KVMetaStore
	log     Log
	main    []*SortedFile
	version uint64 // the version of the last SSTable that was created

	// Guarded by mu. mem is replaced as a whole and its arrays are never
	// modified, so a transaction can keep reading the one it copied.
	mem           SortedArray
	snapshot      uint64        // counts successful commits that changed something
	history       []updatedKey  // keys of recent commits, oldest first
	ongoing       []*KVTX       // running transactions, oldest first
	levelsVersion uint64        // grows whenever the level list (main) changes
	retired       []retiredFile // replaced SSTables that a transaction may still read
	closed        bool

	mu         sync.Mutex
	commit     sync.Mutex
	compacting sync.Mutex // one Compact at a time
	updated    chan struct{}
	closing    chan struct{}
	threads    sync.WaitGroup // running transactions and the compaction goroutine
}

// retiredFile is an SSTable that is no longer part of the tree, but that
// transactions started before the replacement can still be reading.
type retiredFile struct {
	file      *SortedFile
	retiredAt uint64 // levelsVersion right after the file left the tree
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

	kv.mu.Lock()
	kv.closing = make(chan struct{})
	kv.closed = false
	kv.ongoing, kv.history, kv.retired = nil, nil, nil
	kv.mu.Unlock()

	if kv.Options.AutoCompact {
		kv.startCompactThread()
	}
	return nil
}

// Close stops the compaction goroutine, waits for all running transactions
// to end, and closes the files. A transaction that is never committed or
// aborted makes Close wait forever. Closing twice does no harm. Starting a
// transaction after Close has begun is not supported.
func (kv *KV) Close() error {
	kv.mu.Lock()
	if kv.closing != nil && !kv.closed {
		kv.closed = true
		close(kv.closing) // wakes the compactor and the writers waiting for it
	}
	kv.mu.Unlock()

	kv.threads.Wait()

	errs := []error{kv.log.Close()}
	for _, file := range kv.main {
		errs = append(errs, file.Close())
	}
	for _, old := range kv.retired {
		fileName := old.file.FileName
		errs = append(errs, old.file.Close())
		_ = os.Remove(fileName)
	}
	errs = append(errs, kv.meta.Close())

	kv.main, kv.retired = nil, nil
	return errors.Join(errs...)
}

// startCompactThread starts the goroutine that runs Compact whenever
// commits have woken it up. It sleeps on the channel, so it uses no CPU
// while there is nothing to do.
func (kv *KV) startCompactThread() {
	updated := make(chan struct{}, max(1, kv.Options.LogShreshold))
	closing := kv.closing
	kv.updated = updated

	kv.threads.Add(1)
	go func() {
		defer kv.threads.Add(-1)
		for {
			select {
			case <-updated:
			case <-closing:
				return
			}
			if err := kv.Compact(); err != nil {
				fmt.Fprintln(os.Stderr, "KV.Compact:", err)
			}
		}
	}()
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

// replayLog rebuilds mem from the committed transactions in the log, and
// cuts off an unfinished one at the end. Only the newest entry of each key
// matters, and a deletion is kept as a marker because the key may still
// exist in an SSTable.
func (kv *KV) replayLog() error {
	entries, err := kv.log.Recover()
	if err != nil {
		return err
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
			arr.Push(entry.key, entry.val, entry.op == EntryDel)
		}
	}
	return arr
}

// ---- compaction ----

// Compact keeps the tree in shape:
//
//  1. If the log holds at least Options.LogShreshold keys, it is turned
//     into a new SSTable on top of the others (compactLog).
//  2. Neighbouring levels that are too close in size are merged into one
//     (compactSSTable), from the top, until none are.
//
// With Options.AutoCompact, a background goroutine calls it after commits.
// It can also be called directly. Calls run one at a time. Transactions
// that are running keep their view of the data, because the files they read
// are only deleted after they end.
func (kv *KV) Compact() error {
	kv.compacting.Lock()
	defer kv.compacting.Unlock()

	if kv.logIsFull() {
		if err := kv.compactLog(); err != nil {
			return err
		}
	}

	// Only Compact changes kv.main, and calls are serialized, so reading it
	// here without mu is safe.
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

func (kv *KV) logIsFull() bool {
	kv.mu.Lock()
	defer kv.mu.Unlock()

	size := kv.mem.EstimatedSize()
	return size > 0 && size >= kv.Options.LogShreshold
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
// It holds the commit lock the whole time: no commit may add to the log or
// to mem while they are being emptied. Transactions can still start and
// read. The new level and the empty mem become visible together, so a
// transaction never sees the same changes twice or not at all.
//
// If a crash comes after the new level has been recorded but before the log
// is emptied, the log is replayed on top of a level that already holds
// those changes, which gives the same result.
func (kv *KV) compactLog() error {
	kv.commit.Lock()
	defer kv.commit.Unlock()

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

	kv.mu.Lock()
	kv.main = levels
	kv.mem = SortedArray{} // a new array: running transactions keep the old one
	kv.levelsVersion++
	kv.mu.Unlock()

	return kv.log.Truncate()
}

// compactSSTable merges the level and the one below it into a single level.
//
// The newer level wins on duplicate keys. If the lower level is the last
// one, deletion markers are dropped, since there is nothing below them.
//
// The two old files are not deleted at once: a running transaction may be
// reading them. They are retired, and removed when the last transaction
// that started before the merge has ended.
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

	kv.mu.Lock()
	kv.main = levels
	kv.levelsVersion++
	kv.retired = append(kv.retired,
		retiredFile{file: upper, retiredAt: kv.levelsVersion},
		retiredFile{file: lower, retiredAt: kv.levelsVersion},
	)
	kv.mu.Unlock()

	kv.removeUnusedRetiredFiles()
	return nil
}

// removeUnusedRetiredFiles closes and deletes the retired SSTables that no
// running transaction can read. If a delete fails, the next Open removes
// the file.
func (kv *KV) removeUnusedRetiredFiles() {
	kv.mu.Lock()
	unused := kv.takeUnusedRetired()
	kv.mu.Unlock()

	for _, file := range unused {
		fileName := file.FileName
		_ = file.Close()
		_ = os.Remove(fileName)
	}
}

// takeUnusedRetired removes the files that no transaction can read from the
// retired list and returns them. A transaction can read a file that was
// retired at version v if it started before v. The oldest running
// transaction is first in ongoing. The caller holds mu.
func (kv *KV) takeUnusedRetired() []*SortedFile {
	oldestView := uint64(math.MaxUint64) // no transactions: everything is unused
	if len(kv.ongoing) > 0 {
		oldestView = kv.ongoing[0].levelsVersion
	}

	var unused []*SortedFile
	stillUsed := kv.retired[:0]
	for _, old := range kv.retired {
		if old.retiredAt <= oldestView {
			unused = append(unused, old.file)
		} else {
			stillUsed = append(stillUsed, old)
		}
	}
	kv.retired = stillUsed
	return unused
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
