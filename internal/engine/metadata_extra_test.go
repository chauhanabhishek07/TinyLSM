package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openMetaStore(t *testing.T, dir string) *KVMetaStore {
	t.Helper()

	store := &KVMetaStore{}
	store.slots[0].FileName = filepath.Join(dir, "meta0")
	store.slots[1].FileName = filepath.Join(dir, "meta1")
	require.Nil(t, store.Open())
	t.Cleanup(func() { store.Close() })
	return store
}

func TestMetadataStartsEmpty(t *testing.T) {
	dir := t.TempDir()
	store := openMetaStore(t, dir)

	assert.Equal(t, KVMetaData{}, store.Get())
	for _, name := range []string{"meta0", "meta1"} {
		_, err := os.Stat(filepath.Join(dir, name))
		assert.Nil(t, err, name)
	}
}

func TestMetadataSurvivesALongerRecordBeingReplacedByAShorterOne(t *testing.T) {
	dir := t.TempDir()
	store := openMetaStore(t, dir)

	longList := []string{"sstable_with_a_much_longer_name_than_the_ones_after_it", "another_long_name"}
	require.Nil(t, store.Set(KVMetaData{Version: 1, SSTables: longList}))
	require.Nil(t, store.Set(KVMetaData{Version: 2, SSTables: []string{"s2"}}))
	require.Nil(t, store.Set(KVMetaData{Version: 3, SSTables: []string{"s3"}})) // overwrites the slot with the long list

	newest := store.slots[store.current()].FileName
	require.Nil(t, store.Close())
	require.Nil(t, store.Open())
	assert.Equal(t, KVMetaData{Version: 3, SSTables: []string{"s3"}}, store.Get())

	// If the newest copy is destroyed, the previous one is complete and takes over.
	require.Nil(t, store.Close())
	require.Nil(t, os.WriteFile(newest, []byte("garbage"), 0o644))
	require.Nil(t, store.Open())
	assert.Equal(t, KVMetaData{Version: 2, SSTables: []string{"s2"}}, store.Get())
}

func TestMetadataRejectsVersionsThatDoNotIncrease(t *testing.T) {
	store := openMetaStore(t, t.TempDir())
	require.Nil(t, store.Set(KVMetaData{Version: 5}))

	assert.NotNil(t, store.Set(KVMetaData{Version: 5, SSTables: []string{"x"}}))
	assert.NotNil(t, store.Set(KVMetaData{Version: 4, SSTables: []string{"x"}}))
	assert.Equal(t, uint64(5), store.Get().Version)
}

func TestMetadataSetNeedsAnOpenStore(t *testing.T) {
	store := openMetaStore(t, t.TempDir())
	require.Nil(t, store.Close())

	assert.NotNil(t, store.Set(KVMetaData{Version: 1}))
}