package engine

import (
	"bytes"
	"errors"
	"slices"
)

var errTxDone = errors.New("the transaction has already ended")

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
}

// KVTX is a transaction on a KV. Its changes are collected in updates and
// reach the target only at Commit. It reads through its own changes first,
// as one more level on top of the others, so it sees what it has written.
//
// A transaction is not safe for concurrent use, and there is no isolation
// between transactions yet.
type KVTX struct {
	target  txTarget
	updates SortedArray
	levels  MergedSortedKV // updates first, then the levels of the target
	done    bool           // committed or aborted: no longer usable for changes
}

// NewTX starts a transaction on the KV.
func (kv *KV) NewTX() *KVTX {
	tx := &KVTX{target: kv}
	tx.levels = MergedSortedKV{&tx.updates, &kv.mem}
	for _, file := range kv.main {
		tx.levels = append(tx.levels, file)
	}
	return tx
}

// NewTX starts a nested transaction. When it commits, its changes move into
// this transaction, not to the disk. If it aborts, only its own changes are
// lost.
func (tx *KVTX) NewTX() *KVTX {
	inner := &KVTX{target: tx}
	inner.levels = slices.Concat(MergedSortedKV{&inner.updates}, tx.levels)
	return inner
}

// Seek returns an iterator at the first key that is greater than or equal
// to key, as the transaction sees the data, without deleted keys.
//
// Reading is still allowed after the transaction has ended: only changes
// are refused. (Before concurrency, nothing can change the data under it.)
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

// Commit applies the changes of the transaction to its target.
func (tx *KVTX) Commit() error {
	if tx.done {
		return errTxDone
	}
	if err := tx.target.applyTX(tx); err != nil {
		return err // the transaction stays active, so it can be aborted or retried
	}
	tx.done = true
	tx.updates.Clear()
	return nil
}

// Abort discards the changes of the transaction. Calling it on a transaction
// that has already ended does nothing, so "defer tx.Abort()" is safe even
// after a commit.
func (tx *KVTX) Abort() {
	tx.done = true
	tx.updates.Clear()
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

// applyTX commits an outermost transaction: the changes are written to the
// log as one transaction, and only after that applied to memory.
func (kv *KV) applyTX(tx *KVTX) error {
	if tx.updates.EstimatedSize() == 0 {
		return nil // nothing changed: nothing to write
	}
	if err := kv.updateLog(tx); err != nil {
		return err
	}
	return kv.updateMem(tx)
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

// updateMem applies the changes of a committed transaction to mem.
func (kv *KV) updateMem(tx *KVTX) error {
	iter, err := tx.updates.Iter()
	for ; err == nil && iter.Valid(); err = iter.Next() {
		if iter.Deleted() {
			kv.mem.Del(iter.Key())
		} else {
			kv.mem.Set(iter.Key(), iter.Val())
		}
	}
	return err
}

// ---- single operations: each one is a transaction by itself ----

// Seek returns an iterator at the first key that is greater than or equal
// to key, without deleted keys. The iterator must not be used after the KV
// has been changed.
func (kv *KV) Seek(key []byte) (SortedKVIter, error) {
	tx := kv.NewTX()
	defer tx.Abort()
	return tx.Seek(key)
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