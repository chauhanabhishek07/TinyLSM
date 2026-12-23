package engine

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGrowthFactorDefault(t *testing.T) {
	assert.Equal(t, float32(2), KVOptions{}.growthFactor())
	assert.Equal(t, float32(2), KVOptions{GrowthFactor: 1}.growthFactor())
	assert.Equal(t, float32(4), KVOptions{GrowthFactor: 4}.growthFactor())
}

func TestNoDeletedSortedKVSkipsMarkersIncludingTheFirstOne(t *testing.T) {
	arr := &SortedArray{}
	arr.Push([]byte("a"), nil, true)
	arr.Push([]byte("b"), []byte("1"), false)
	arr.Push([]byte("c"), nil, true)
	arr.Push([]byte("d"), []byte("2"), false)
	source := NoDeletedSortedKV{arr}

	keysOf := func(iter SortedKVIter, err error) []string {
		require.Nil(t, err)
		var keys []string
		for ; err == nil && iter.Valid(); err = iter.Next() {
			keys = append(keys, string(iter.Key()))
		}
		require.Nil(t, err)
		return keys
	}

	assert.Equal(t, []string{"b", "d"}, keysOf(source.Iter()))
	assert.Equal(t, []string{"d"}, keysOf(source.Seek([]byte("c"))))
	assert.Equal(t, 4, source.EstimatedSize()) // still an upper bound
}

// Random sets, deletes, compactions and reopens, checked against a map.
func TestRandomOperationsMatchAModel(t *testing.T) {
	random := rand.New(rand.NewSource(11))
	dir := t.TempDir()
	kv := openKVWithOptions(t, KVOptions{Dirpath: dir, LogShreshold: 3, GrowthFactor: 2})

	var allKeys []string
	for i := 0; i < 15; i++ {
		allKeys = append(allKeys, fmt.Sprintf("k%02d", i))
	}
	model := map[string]string{}

	check := func(where string) {
		for _, key := range allKeys {
			val, found, err := kv.Get([]byte(key))
			require.Nil(t, err, where)
			want, exists := model[key]
			require.Equal(t, exists, found, "%s: key %s", where, key)
			if exists {
				require.Equal(t, want, string(val), "%s: key %s", where, key)
			}
		}

		// A full scan returns exactly the keys of the model, in order.
		var wantKeys []string
		for key := range model {
			wantKeys = append(wantKeys, key)
		}
		sort.Strings(wantKeys)
		require.Equal(t, wantKeys, collectKeys(t, kv), where)

		// The shape of the tree: no level is too close in size to the next,
		// and every level has exactly one file on disk.
		for level := 0; level+1 < len(kv.main); level++ {
			require.False(t, kv.shouldMerge(level), "%s: levels %v", where, levelSizes(kv))
		}
		require.Equal(t, len(kv.main), len(sstableFiles(t, dir)), where)
	}

	for step := 0; step < 500; step++ {
		where := fmt.Sprintf("step %d", step)
		key := allKeys[random.Intn(len(allKeys))]

		switch random.Intn(10) {
		case 0, 1, 2, 3, 4: // set, sometimes to the value the key already has
			value := fmt.Sprintf("value%d", step)
			old, existed := model[key]
			if existed && random.Intn(4) == 0 {
				value = old
			}
			updated, err := kv.Set([]byte(key), []byte(value))
			require.Nil(t, err, where)
			require.Equal(t, !existed || old != value, updated, where)
			model[key] = value

		case 5, 6: // delete
			_, existed := model[key]
			deleted, err := kv.Del([]byte(key))
			require.Nil(t, err, where)
			require.Equal(t, existed, deleted, where)
			delete(model, key)

		case 7, 8: // compact
			require.Nil(t, kv.Compact(), where)
			require.Less(t, kv.mem.EstimatedSize(), 3, where)

		case 9: // restart
			require.Nil(t, kv.Close(), where)
			require.Nil(t, kv.Open(), where)
		}
		check(where)
	}
}