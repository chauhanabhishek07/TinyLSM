package engine

import (
	"bytes"
	"errors"
	"slices"
)

var (
	errTxDone = errors.New("the transaction has already ended")

	// ErrTXConflict is returned by Commit when another transaction changed
	// a key that this transaction also changed, after this one started.
	ErrTXConflict = errors.New("TX is conflict with another TX")
)

// transaction is what abortOrCommit needs. Both KVTX and DBTX have it.
type transaction interface {
	Commit() error
	Abort()
}

// abortOrCommit ends a transaction after an operation: it aborts if the
// operation failed and commits if not. The result is true only if the
// operation changed something and the commit succeeded.
func abortOrCommit(tx transaction, updated bool, err error) (bool, error) {
	if err != nil {
		tx.Abort()
	} else {
		err = tx.Commit()
	}
	return err == nil && updated, err
}

// txTarget is what a transaction commits into: the KV itself for the
// outermost transaction, or the enclosing transaction for a nested one.
type txTarget interface {
	applyTX(tx *KVTX) error
	abortTX(tx *KVTX)
}

// KVTX is a transaction on a KV.
//
// It sees the database as it was when it started (a snapshot), plus its own
// changes, which are collected in updates and reach the KV only at Commit.
// If another transaction commits a change to a key that this one also
// changed, Commit fails with ErrTXConflict.
//
// One transaction must be used by one goroutine at a time. Different
// transactions can run in different goroutines.
type KVTX struct {
	target txTarget

	// Set for outermost transactions only.
	snapshot      uint64 // the commit counter of the KV when this transaction started
	levelsVersion uint64 // the version of the level list when it started

	updates SortedArray
	levels  MergedSortedKV // updates first, then the snapshot of the KV
	done    bool           // committed or aborted: no longer usable for changes
}

// NewTX starts a transaction. Every transaction must be ended with Commit
// or Abort, because KV.Close waits for the running ones.
func (kv *KV) NewTX() *KVTX {
	return kv.startTX(true)
}

// readOnlyView returns a transaction that the KV does not track: it needs
// no Commit or Abort, and it never conflicts. It is meant for the iterators
// returned by KV and DB, which cannot release anything. Nothing protects
// its files from compaction, so it is only for use while no compaction runs.
func (kv *KV) readOnlyView() *KVTX {
	return kv.startTX(false)
}

func (kv *KV) startTX(tracked bool) *KVTX {
	kv.mu.Lock()
	defer kv.mu.Unlock()

	tx := &KVTX{target: kv, snapshot: kv.snapshot, levelsVersion: kv.levelsVersion}

	// Copying the struct copies the slice headers. A commit never modifies
	// the arrays of a published mem (it swaps in a new one), so this copy
	// stays valid and unchanged.
	memSnapshot := kv.mem
	tx.levels = MergedSortedKV{&tx.updates, &memSnapshot}
	for _, file := range kv.main {
		tx.levels = append(tx.levels, file)
	}

	if tracked {
		kv.ongoing = append(kv.ongoing, tx)
		kv.threads.Add(1)
	}
	return tx
}

// NewTX starts a nested transaction. When it commits, its changes move into
// this transaction, not to the disk. If it aborts, only its own changes are
// lost. Nested transactions are not tracked and never conflict.
func (tx *KVTX) NewTX() *KVTX {
	inner := &KVTX{target: tx}
	inner.levels = slices.Concat(MergedSortedKV{&inner.updates}, tx.levels)
	return inner
}

// Seek returns an iterator at the first key that is greater than or equal
// to key, as the transaction sees the data, without deleted keys.
//
// Reading is not refused after the transaction has ended, but the data may
// be gone by then if a compaction has replaced files in the meantime.
func (tx *KVTX) Seek(key []byte) (SortedKVIter, error) {
	iter, err := tx.levels.Seek(key)
	if err != nil {
		return nil, err
	}
	return filterDeleted(iter)
}

// Get returns the value stored under key, and whether the key exists.
func (tx *KVTX) Get(key []byte) (val []byte, found bool, err error) {
	iter, err := tx.Seek(key)
	if err != nil {
		return nil, false, err
	}

	if iter.Valid() && bytes.Equal(iter.Key(), key) {
		return iter.Val(), true, nil
	}
	return nil, false, nil
}

// Set stores val under key, whether or not the key already exists.
func (tx *KVTX) Set(key []byte, val []byte) (updated bool, err error) {
	return tx.SetEx(key, val, ModeUpsert)
}

// SetEx stores val under key if mode allows it. It returns true only if
// the stored data actually changed.
func (tx *KVTX) SetEx(key []byte, val []byte, mode UpdateMode) (updated bool, err error) {
	if tx.done {
		return false, errTxDone
	}

	current, keyExists, err := tx.Get(key)
	if err != nil {
		return false, err
	}

	if !mode.allowsWrite(keyExists) {
		return false, nil
	}
	if keyExists && bytes.Equal(current, val) {
		return false, nil // already holds this exact value
	}

	tx.updates.Set(key, val)
	return true, nil
}

// Del removes key. It returns true if the key existed.
func (tx *KVTX) Del(key []byte) (deleted bool, err error) {
	if tx.done {
		return false, errTxDone
	}

	_, keyExists, err := tx.Get(key)
	if err != nil || !keyExists {
		return false, err
	}

	tx.updates.Del(key)
	return true, nil
}

// Commit applies the changes of the transaction to its target. Whatever the
// result, the transaction has ended afterwards: after a failed commit
// (ErrTXConflict, or an IO error) start a new transaction instead.
func (tx *KVTX) Commit() error {
	if tx.done {
		return errTxDone
	}
	tx.done = true

	err := tx.target.applyTX(tx)
	tx.updates.Clear()
	return err
}

// Abort discards the changes of the transaction. Calling it on a transaction
// that has already ended does nothing, so "defer tx.Abort()" is safe even
// after a commit.
func (tx *KVTX) Abort() {
	if tx.done {
		return
	}
	tx.done = true

	tx.target.abortTX(tx)
	tx.updates.Clear()
}

// changedKeys lists the keys that the transaction changed, in order.
func (tx *KVTX) changedKeys() ([][]byte, error) {
	var keys [][]byte
	iter, err := tx.updates.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		keys = append(keys, iter.Key())
	}
	return keys, err
}

// applyTX commits a nested transaction into this one: its changes simply
// become changes of this transaction.
func (tx *KVTX) applyTX(inner *KVTX) error {
	if tx.done {
		return errTxDone
	}

	iter, err := inner.updates.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		if iter.Deleted() {
			tx.updates.Del(iter.Key())
		} else {
			tx.updates.Set(iter.Key(), iter.Val())
		}
	}
	return err
}

// abortTX is called when a nested transaction aborts: there is nothing to release.
func (tx *KVTX) abortTX(inner *KVTX) {}

// ---- committing into the KV ----

// updatedKey is one entry of the history: a key that a commit changed, and
// the value of the commit counter that commit produced.
type updatedKey struct {
	snapshot uint64
	key      []byte
}

func (kv *KV) abortTX(tx *KVTX) {
	kv.untrackTX(tx)
}

// applyTX commits an outermost transaction. The transaction always ends,
// whether it succeeds or not. The compactor is woken up after all locks
// are released: the channel may block, and the compactor needs the locks.
func (kv *KV) applyTX(tx *KVTX) error {
	hadUpdates := tx.updates.EstimatedSize() > 0
	if err := kv.commitTX(tx); err != nil {
		return err
	}
	if hadUpdates {
		kv.wakeCompactor()
	}
	return nil
}

// commitTX checks for conflicts, writes the log, and publishes the changes
// in memory. Only one commit runs at a time (the commit lock). Everything
// that can fail happens before the log write, and what follows it cannot
// fail, so the log and the memory never disagree.
func (kv *KV) commitTX(tx *KVTX) error {
	kv.commit.Lock()
	defer kv.commit.Unlock()
	defer kv.untrackTX(tx) // runs before the commit lock is released

	if tx.updates.EstimatedSize() == 0 {
		return nil // read-only: nothing to write, nothing to conflict with
	}

	keys, err := tx.changedKeys()
	if err != nil {
		return err
	}
	if kv.hasConflict(tx.snapshot, keys) {
		return ErrTXConflict
	}

	newMem, err := kv.memWith(tx)
	if err != nil {
		return err
	}
	if err := kv.updateLog(tx); err != nil {
		return err
	}

	kv.mu.Lock()
	kv.mem = newMem
	kv.updateHistory(keys)
	kv.mu.Unlock()
	return nil
}

// hasConflict reports whether a commit newer than snapshot changed one of keys.
func (kv *KV) hasConflict(snapshot uint64, keys [][]byte) bool {
	kv.mu.Lock()
	defer kv.mu.Unlock()

	// The history is ordered by snapshot, so the newer part is at the end.
	changedSince := map[string]bool{}
	for i := len(kv.history) - 1; i >= 0 && kv.history[i].snapshot > snapshot; i-- {
		changedSince[string(kv.history[i].key)] = true
	}
	for _, key := range keys {
		if changedSince[string(key)] {
			return true
		}
	}
	return false
}

// memWith returns a new mem that holds the changes of tx on top of the
// current one. The current mem is not modified: transactions that started
// earlier still read it. The caller must hold the commit lock, because only
// commits and log compaction change mem.
func (kv *KV) memWith(tx *KVTX) (SortedArray, error) {
	var merged SortedArray
	iter, err := MergedSortedKV{&tx.updates, &kv.mem}.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		merged.Push(iter.Key(), iter.Val(), iter.Deleted())
	}
	return merged, err
}

// updateLog writes the changes of the transaction and a commit record. If
// anything fails, the records written so far are forgotten.
func (kv *KV) updateLog(tx *KVTX) error {
	defer kv.log.ResetTX() // does nothing after a successful commit

	iter, err := tx.updates.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		entry := Entry{key: iter.Key(), val: iter.Val(), op: EntryAdd}
		if iter.Deleted() {
			entry.op = EntryDel
		}
		if writeErr := kv.log.Write(&entry); writeErr != nil {
			return writeErr
		}
	}
	if err != nil {
		return err
	}
	return kv.log.Commit()
}

// updateHistory counts the commit and remembers its keys, but only while
// another transaction is running: only a transaction that started before
// this commit can ever conflict with it. The committing transaction itself
// is still in ongoing, hence "<= 1". The caller holds mu.
func (kv *KV) updateHistory(keys [][]byte) {
	kv.snapshot++
	if len(kv.ongoing) <= 1 {
		return
	}
	for _, key := range keys {
		kv.history = append(kv.history, updatedKey{snapshot: kv.snapshot, key: key})
	}
}

// untrackTX removes a finished transaction from the running ones, drops the
// history that nobody can conflict with anymore, and deletes the replaced
// SSTables that no transaction can read anymore.
func (kv *KV) untrackTX(tx *KVTX) {
	kv.mu.Lock()
	idx := slices.Index(kv.ongoing, tx)
	if idx < 0 {
		kv.mu.Unlock()
		return // a read-only view, or already untracked
	}
	kv.ongoing = slices.Delete(kv.ongoing, idx, idx+1)
	kv.pruneHistory()
	kv.mu.Unlock()

	kv.removeUnusedRetiredFiles()
	kv.threads.Add(-1) // last: Close waits for this
}

// pruneHistory drops the history entries that no running transaction can
// conflict with. The oldest running transaction is first in ongoing, and an
// entry matters only to transactions that started before it. The caller
// holds mu.
func (kv *KV) pruneHistory() {
	if len(kv.ongoing) == 0 {
		kv.history = nil
		return
	}

	oldest := kv.ongoing[0].snapshot
	irrelevant := 0
	for irrelevant < len(kv.history) && kv.history[irrelevant].snapshot <= oldest {
		irrelevant++
	}
	kv.history = slices.Delete(kv.history, 0, irrelevant)
}

// wakeCompactor tells the compaction goroutine that there is work. It
// blocks while the queue is full, which holds back writers that are faster
// than compaction, so the log cannot grow without limit. It gives up when
// the KV is closing.
func (kv *KV) wakeCompactor() {
	if !kv.Options.AutoCompact {
		return
	}
	select {
	case kv.updated <- struct{}{}:
	case <-kv.closing:
	}
}

// ---- single operations: each one is a transaction by itself ----

// Seek returns an iterator at the first key that is greater than or equal
// to key, without deleted keys. It reads the committed data through an
// untracked view: see readOnlyView.
func (kv *KV) Seek(key []byte) (SortedKVIter, error) {
	return kv.readOnlyView().Seek(key)
}

// Get returns the value stored under key, and whether the key exists.
func (kv *KV) Get(key []byte) (val []byte, found bool, err error) {
	tx := kv.NewTX()
	defer tx.Abort()
	return tx.Get(key)
}

// Set stores val under key, whether or not the key already exists.
func (kv *KV) Set(key []byte, val []byte) (updated bool, err error) {
	return kv.SetEx(key, val, ModeUpsert)
}

// SetEx stores val under key if mode allows it. It returns true only if
// the stored data actually changed.
func (kv *KV) SetEx(key []byte, val []byte, mode UpdateMode) (updated bool, err error) {
	tx := kv.NewTX()
	updated, err = tx.SetEx(key, val, mode)
	return abortOrCommit(tx, updated, err)
}

// Del removes key. It returns true if the key existed.
func (kv *KV) Del(key []byte) (deleted bool, err error) {
	tx := kv.NewTX()
	deleted, err = tx.Del(key)
	return abortOrCommit(tx, deleted, err)
}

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

// UpdateMode controls what SetEx does depending on whether the key
// already exists.
type UpdateMode int

const (
	ModeUpsert UpdateMode = 0 // add the key, or overwrite it if it exists
	ModeInsert UpdateMode = 1 // add the key only if it does not exist yet
	ModeUpdate UpdateMode = 2 // overwrite the key only if it already exists
)

// allowsWrite reports whether this mode permits a write, given whether
// the key currently exists.
func (mode UpdateMode) allowsWrite(keyExists bool) bool {
	switch mode {
	case ModeUpsert:
		return true
	case ModeInsert:
		return !keyExists
	case ModeUpdate:
		return keyExists
	default:
		panic("unknown update mode")
	}
}
