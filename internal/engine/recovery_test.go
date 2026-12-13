package engine

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A write made after recovering from a torn tail must survive another restart.
func TestKVWriteAfterRecovery(t *testing.T) {
	kv := KV{}
	kv.log.FileName = ".test_db"
	defer os.Remove(kv.log.FileName)
	os.Remove(kv.log.FileName)

	// two entries, then tear the last byte off the file
	assert.Nil(t, kv.Open())
	kv.Set([]byte("k1"), []byte("v1"))
	kv.Set([]byte("k2"), []byte("v2"))
	kv.Close()

	fp, _ := os.OpenFile(kv.log.FileName, os.O_RDWR, 0o644)
	st, _ := fp.Stat()
	fp.Truncate(st.Size() - 1)
	fp.Close()

	// recover, then write a new entry
	assert.Nil(t, kv.Open())
	updated, err := kv.Set([]byte("k3"), []byte("v3"))
	assert.True(t, updated && err == nil)
	kv.Close()

	// restart again: k3 must still be there, torn k2 must not
	assert.Nil(t, kv.Open())
	defer kv.Close()
	val, ok, err := kv.Get([]byte("k3"))
	assert.True(t, string(val) == "v3" && ok && err == nil)
	_, ok, err = kv.Get([]byte("k2"))
	assert.True(t, !ok && err == nil)
}
