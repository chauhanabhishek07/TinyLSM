package engine

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mergedEntry struct {
	value   string
	deleted bool
}

// The course's own merge test never moves in both directions, so this one
// moves randomly and checks every step against a model: the sorted list of
// distinct keys, with the entry of the highest-priority level for each.
func TestMergedIteratorMatchesAModel(t *testing.T) {
	random := rand.New(rand.NewSource(7))

	for round := 0; round < 300; round++ {
		levelCount := 1 + random.Intn(4)
		var levels MergedSortedKV
		model := map[string]mergedEntry{}

		for level := 0; level < levelCount; level++ {
			arr := &SortedArray{}
			for ch := 'a'; ch <= 'h'; ch++ {
				if random.Intn(2) == 0 {
					continue
				}
				key := string(ch)
				entry := mergedEntry{value: fmt.Sprintf("level%d", level), deleted: random.Intn(4) == 0}
				arr.Push([]byte(key), []byte(entry.value), entry.deleted)

				if _, taken := model[key]; !taken { // an upper level already has it
					model[key] = entry
				}
			}
			levels = append(levels, arr)
		}

		var expectedKeys []string
		for key := range model {
			expectedKeys = append(expectedKeys, key)
		}
		sort.Strings(expectedKeys)

		// Start either at the beginning or at a key found with Seek.
		var iter SortedKVIter
		var err error
		position := 0 // index into expectedKeys; -1 and len(expectedKeys) are out of range
		if random.Intn(2) == 0 {
			iter, err = levels.Iter()
		} else {
			target := string(rune('a' - 1 + random.Intn(10)))
			iter, err = levels.Seek([]byte(target))
			position = sort.SearchStrings(expectedKeys, target)
		}
		require.Nil(t, err)

		for step := 0; step < 60; step++ {
			where := fmt.Sprintf("round %d, step %d", round, step)

			inRange := 0 <= position && position < len(expectedKeys)
			require.Equal(t, inRange, iter.Valid(), where)
			if inRange {
				want := model[expectedKeys[position]]
				require.Equal(t, expectedKeys[position], string(iter.Key()), where)
				require.Equal(t, want.value, string(iter.Val()), where)
				require.Equal(t, want.deleted, iter.Deleted(), where)
			}

			if random.Intn(2) == 0 {
				if position < len(expectedKeys) {
					position++
				}
				require.Nil(t, iter.Next())
			} else {
				if position >= 0 {
					position--
				}
				require.Nil(t, iter.Prev())
			}
		}
	}
}

func TestMergedIteratorUpperLevelHidesLowerLevel(t *testing.T) {
	upper := &SortedArray{}
	upper.Push([]byte("a"), nil, true) // a was deleted in the upper level
	upper.Push([]byte("b"), []byte("new"), false)

	lower := &SortedArray{}
	lower.Push([]byte("a"), []byte("old"), false)
	lower.Push([]byte("b"), []byte("old"), false)
	lower.Push([]byte("c"), []byte("old"), false)

	merged := MergedSortedKV{upper, lower}

	type entry struct {
		key, val string
		deleted  bool
	}
	describe := func(iter SortedKVIter, err error) []entry {
		require.Nil(t, err)
		var entries []entry
		for ; err == nil && iter.Valid(); err = iter.Next() {
			entries = append(entries, entry{string(iter.Key()), string(iter.Val()), iter.Deleted()})
		}
		require.Nil(t, err)
		return entries
	}

	// The marker in the upper level is produced and hides "a" in the lower level.
	assert.Equal(t,
		[]entry{{"a", "", true}, {"b", "new", false}, {"c", "old", false}},
		describe(merged.Iter()))

	// Filtering removes the marker, and with it the key.
	iter, err := merged.Iter()
	require.Nil(t, err)
	assert.Equal(t,
		[]entry{{"b", "new", false}, {"c", "old", false}},
		describe(filterDeleted(iter)))
}