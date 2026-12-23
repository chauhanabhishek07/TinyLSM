package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openKVIn(t *testing.T, dir string) *KV {
	t.Helper()

	kv := &KV{Options: KVOptions{Dirpath: dir}}
	require.Nil(t, kv.Open())
	t.Cleanup(func() { kv.Close() })
	return kv
}

// sstableFiles lists the SSTable files in a directory.
func sstableFiles(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	require.Nil(t, err)

	var names []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), sstablePrefix) {
			names = append(names, entry.Name())
		}
	}
	return names
}

func TestCompactAppliesChangesAndSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	kv := openKVIn(t, dir)
	for _, key := range []string{"a", "b", "c"} {
		_, err := kv.Set([]byte(key), []byte("v"+key))
		require.Nil(t, err)
	}

	require.Nil(t, kv.Compact())
	assert.Equal(t, []string{"sstable_1"}, sstableFiles(t, dir))
	assert.Equal(t, 3, kv.main.EstimatedSize())
	info, err := os.Stat(kv.log.FileName)
	require.Nil(t, err)
	assert.Equal(t, int64(0), info.Size()) // the log was emptied

	// Change things on top of the file: delete one key, add one, overwrite one.
	_, err = kv.Del([]byte("b"))
	require.Nil(t, err)
	_, err = kv.Set([]byte("d"), []byte("vd"))
	require.Nil(t, err)
	_, err = kv.Set([]byte("a"), []byte("new"))
	require.Nil(t, err)
	assert.Equal(t, []string{"a", "c", "d"}, collectKeys(t, kv))

	require.Nil(t, kv.Compact())
	assert.Equal(t, []string{"sstable_2"}, sstableFiles(t, dir)) // the old file is gone
	assert.Equal(t, 3, kv.main.EstimatedSize())                  // and b with it, for good

	require.Nil(t, kv.Close())
	require.Nil(t, kv.Open())
	assert.Equal(t, []string{"a", "c", "d"}, collectKeys(t, kv))

	val, found, err := kv.Get([]byte("a"))
	assert.True(t, string(val) == "new" && found && err == nil)
	_, found, err = kv.Get([]byte("b"))
	assert.True(t, !found && err == nil)
}

// A crash after the metadata was updated but before the log was emptied
// leaves a log whose changes are already in the file. Replaying it must
// give the same data.
func TestCompactIsHarmlessIfTheCrashComesBeforeTheLogIsReset(t *testing.T) {
	kv := openKVIn(t, t.TempDir())
	for _, key := range []string{"a", "b", "c"} {
		_, err := kv.Set([]byte(key), []byte("v"+key))
		require.Nil(t, err)
	}
	_, err := kv.Del([]byte("b"))
	require.Nil(t, err)
	_, err = kv.Set([]byte("a"), []byte("new"))
	require.Nil(t, err)

	logBeforeCompaction, err := os.ReadFile(kv.log.FileName)
	require.Nil(t, err)
	require.Nil(t, kv.Compact())
	require.Nil(t, kv.Close())

	// As if the power failed before the log was truncated.
	require.Nil(t, os.WriteFile(kv.log.FileName, logBeforeCompaction, 0o644))
	require.Nil(t, kv.Open())

	assert.Equal(t, []string{"a", "c"}, collectKeys(t, kv))
	val, found, err := kv.Get([]byte("a"))
	assert.True(t, string(val) == "new" && found && err == nil)
	_, found, err = kv.Get([]byte("b"))
	assert.True(t, !found && err == nil)
}

func TestOpenRemovesSSTablesThatNothingRefersTo(t *testing.T) {
	dir := t.TempDir()
	kv := openKVIn(t, dir)
	_, err := kv.Set([]byte("a"), []byte("1"))
	require.Nil(t, err)
	require.Nil(t, kv.Compact())
	require.Nil(t, kv.Close())

	// Leftovers from a crash or an error during an earlier Compact.
	for _, name := range []string{"sstable_0", "sstable_2", "sstable_99"} {
		require.Nil(t, os.WriteFile(filepath.Join(dir, name), []byte("leftover"), 0o644))
	}

	require.Nil(t, kv.Open())
	assert.Equal(t, []string{"sstable_1"}, sstableFiles(t, dir))
	val, found, err := kv.Get([]byte("a"))
	assert.True(t, string(val) == "1" && found && err == nil)
}

func TestOpenRefusesAMissingSSTable(t *testing.T) {
	dir := t.TempDir()
	kv := openKVIn(t, dir)
	_, err := kv.Set([]byte("a"), []byte("1"))
	require.Nil(t, err)
	require.Nil(t, kv.Compact())
	require.Nil(t, kv.Close())

	// The metadata names a file that is gone: silently starting with an
	// empty database would lose data, so Open must fail.
	require.Nil(t, os.Remove(filepath.Join(dir, "sstable_1")))
	assert.NotNil(t, kv.Open())
	assert.Nil(t, kv.Close()) // a failed Open leaves nothing open
}

func TestFailedMetadataUpdateKeepsTheNewFileAndTheOldState(t *testing.T) {
	dir := t.TempDir()
	kv := openKVIn(t, dir)
	_, err := kv.Set([]byte("a"), []byte("1"))
	require.Nil(t, err)

	// Make recording the new file name fail.
	require.Nil(t, kv.meta.slots[0].fp.Close())
	require.Nil(t, kv.meta.slots[1].fp.Close())

	assert.NotNil(t, kv.Compact())
	assert.Equal(t, uint64(1), kv.version)
	// The disk state is unknown, so the new file must not be deleted.
	assert.Equal(t, []string{"sstable_1"}, sstableFiles(t, dir))

	// The old state is still in use.
	val, found, err := kv.Get([]byte("a"))
	assert.True(t, string(val) == "1" && found && err == nil)

	// A second attempt must not reuse the name of the file left behind.
	assert.NotNil(t, kv.Compact())
	assert.Equal(t, uint64(2), kv.version)
	assert.Equal(t, []string{"sstable_1", "sstable_2"}, sstableFiles(t, dir))
}

func TestOpenCreatesTheDirectoryAndCloseIsRepeatable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "db")
	kv := &KV{Options: KVOptions{Dirpath: dir}}
	require.Nil(t, kv.Open())

	for _, name := range []string{logFileName, metaFileName0, metaFileName1} {
		_, err := os.Stat(filepath.Join(dir, name))
		assert.Nil(t, err, name)
	}

	assert.Nil(t, kv.Close())
	assert.Nil(t, kv.Close()) // nothing is left to close
}