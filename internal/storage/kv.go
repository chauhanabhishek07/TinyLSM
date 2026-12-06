package storage

import "bytes"

// KV is a key-value store. For now it is purely in-memory;
// disk persistence is added in later steps.
type KV struct {
	mem map[string][]byte
}

func (kv *KV) Open() error {
	kv.mem = map[string][]byte{}
	return nil
}

func (kv *KV) Close() error { return nil }

// Get returns the value for key and whether the key exists.
func (kv *KV) Get(key []byte) (val []byte, ok bool, err error) {
	val, ok = kv.mem[string(key)]
	return
}

// Set stores val under key. updated is true if the stored state changed.
func (kv *KV) Set(key []byte, val []byte) (updated bool, err error) {
	prev, exist := kv.mem[string(key)]
	kv.mem[string(key)] = val
	updated = !exist || !bytes.Equal(prev, val)
	return
}

// Del removes key. deleted is true if the key existed.
func (kv *KV) Del(key []byte) (deleted bool, err error) {
	_, deleted = kv.mem[string(key)]
	delete(kv.mem, string(key))
	return
}