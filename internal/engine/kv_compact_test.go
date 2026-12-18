package engine

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openKVWithMainFile(t *testing.T) *KV {
	t.Helper()

	kv := &KV{}
	kv.log.FileName = ".test_compact_log"
	kv.main.FileName = ".test_compact_main"
	removeFiles := func() {
		os.Remove(kv.log.FileName)
		os.Remove(kv.main.FileName)
		os.Remove(kv.main.FileName + compactionSuffix)
	}
	removeFiles()
	require.Nil(t, kv.Open())

	t.Cleanup(func() {
		kv.Close()
		removeFiles()
	})
	return kv
}

func TestCompactAppliesChangesAndSurvivesReopen(t *testing.T) {
	kv := openKVWithMainFile(t)
	for _, key := range []string{"a", "b", "c"} {
		_, err := kv.Set([]byte(key), []byte("v"+key))
		require.Nil(t, err)
	}

	require.Nil(t, kv.Compact())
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
	assert.Equal(t, 3, kv.main.EstimatedSize()) // b is gone from the file for good
	_, err = os.Stat(kv.main.FileName + compactionSuffix)
	assert.True(t, os.IsNotExist(err)) // no temporary file is left behind

	require.Nil(t, kv.Close())
	require.Nil(t, kv.Open())
	assert.Equal(t, []string{"a", "c", "d"}, collectKeys(t, kv))

	val, found, err := kv.Get([]byte("a"))
	assert.True(t, string(val) == "new" && found && err == nil)
	_, found, err = kv.Get([]byte("b"))
	assert.True(t, !found && err == nil)
}

// A crash after the new file has replaced the old one but before the log
// was emptied leaves a log whose changes are already in the file. Replaying
// it must give the same data.
func TestCompactIsHarmlessIfTheCrashComesBeforeTheLogIsReset(t *testing.T) {
	kv := openKVWithMainFile(t)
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

func TestCompactNeedsAFileName(t *testing.T) {
	kv := openFreshKV(t) // has no main file
	assert.NotNil(t, kv.Compact())
}