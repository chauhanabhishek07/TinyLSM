package engine

import (
	"bytes"
	"slices"
)

// KV is a key-value store: a map in memory, backed by an append-only log
// on disk. Every change is written to the log before the map is updated,
// so the map can always be rebuilt by replaying the log.
type KV struct {
	log Log
	mem map[string][]byte
}

// Open opens the log and rebuilds the in-memory map from it.
func (kv *KV) Open() error {
	if err := kv.log.Open(); err != nil {
		return err
	}
	kv.mem = map[string][]byte{}

	if err := kv.replayLog(); err != nil {
		_ = kv.log.Close()
		return err
	}
	return nil
}

func (kv *KV) Close() error { return kv.log.Close() }

// replayLog applies every logged change to the map in order, so later
// entries override earlier ones.
func (kv *KV) replayLog() error {
	for {
		var entry Entry
		endOfLog, err := kv.log.Read(&entry)
		if err != nil {
			return err
		}
		if endOfLog {
			return nil
		}

		if entry.deleted {
			delete(kv.mem, string(entry.key))
		} else {
			kv.mem[string(entry.key)] = entry.val
		}
	}
}

// Get returns the value stored under key, and whether the key exists.
func (kv *KV) Get(key []byte) (val []byte, found bool, err error) {
	val, found = kv.mem[string(key)]
	return val, found, nil
}

// Set stores val under key, whether or not the key already exists.
func (kv *KV) Set(key []byte, val []byte) (updated bool, err error) {
	return kv.SetEx(key, val, ModeUpsert)
}

// SetEx stores val under key if mode allows it. It returns true only if
// the stored data actually changed.
func (kv *KV) SetEx(key []byte, val []byte, mode UpdateMode) (updated bool, err error) {
	previousVal, keyExists := kv.mem[string(key)]

	if !mode.allowsWrite(keyExists) {
		return false, nil
	}
	if keyExists && bytes.Equal(previousVal, val) {
		return false, nil // already holds this exact value
	}

	// Log first: memory must never hold a change the log does not have.
	if err := kv.log.Write(&Entry{key: key, val: val}); err != nil {
		return false, err
	}
	// Copy val so a later change to the caller's slice cannot alter our data.
	kv.mem[string(key)] = slices.Clone(val)
	return true, nil
}

// Del removes key. It returns true if the key existed.
func (kv *KV) Del(key []byte) (deleted bool, err error) {
	if _, keyExists := kv.mem[string(key)]; !keyExists {
		return false, nil
	}

	if err := kv.log.Write(&Entry{key: key, deleted: true}); err != nil {
		return false, err
	}
	delete(kv.mem, string(key))
	return true, nil
}