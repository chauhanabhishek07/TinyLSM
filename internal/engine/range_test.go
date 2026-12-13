package engine

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openFreshDB(t *testing.T) *DB {
	t.Helper()

	db := &DB{}
	db.KV.log.FileName = ".test_db"
	os.Remove(db.KV.log.FileName)
	require.Nil(t, db.Open())

	t.Cleanup(func() {
		db.Close()
		os.Remove(db.KV.log.FileName)
	})
	return db
}

func intCell(n int64) Cell  { return Cell{Type: TypeI64, I64: n} }
func strCell(s string) Cell { return Cell{Type: TypeStr, Str: []byte(s)} }

func TestRangeWithKeyPrefixes(t *testing.T) {
	db := openFreshDB(t)
	schema := &Schema{
		Table: "pairs",
		Cols:  []Column{{Name: "a", Type: TypeI64}, {Name: "b", Type: TypeStr}},
		PKey:  []int{0, 1},
	}
	for _, a := range []int64{-1, 1, 2, 3} {
		for _, b := range []string{"x", "y"} {
			inserted, err := db.Insert(schema, Row{intCell(a), strCell(b)})
			require.True(t, inserted && err == nil)
		}
	}

	// runRange returns the rows of a range as strings like "2x".
	runRange := func(req *RangeReq) []string {
		iter, err := db.Range(schema, req)
		require.Nil(t, err)

		var rows []string
		for ; err == nil && iter.Valid(); err = iter.Next() {
			row := iter.Row()
			rows = append(rows, fmt.Sprintf("%d%s", row[0].I64, row[1].Str))
		}
		require.Nil(t, err)
		return rows
	}

	// a >= 2, using only the first key column
	assert.Equal(t, []string{"2x", "2y", "3x", "3y"}, runRange(&RangeReq{
		StartCmp: OP_GE, Start: []Cell{intCell(2)}, StopCmp: OP_LE,
	}))
	// a > 2: skips every row whose a is 2
	assert.Equal(t, []string{"3x", "3y"}, runRange(&RangeReq{
		StartCmp: OP_GT, Start: []Cell{intCell(2)}, StopCmp: OP_LE,
	}))
	// 1 <= a <= 2
	assert.Equal(t, []string{"1x", "1y", "2x", "2y"}, runRange(&RangeReq{
		StartCmp: OP_GE, Start: []Cell{intCell(1)}, StopCmp: OP_LE, Stop: []Cell{intCell(2)},
	}))
	// 1 < a < 3
	assert.Equal(t, []string{"2x", "2y"}, runRange(&RangeReq{
		StartCmp: OP_GT, Start: []Cell{intCell(1)}, StopCmp: OP_LT, Stop: []Cell{intCell(3)},
	}))
	// a <= 2, downward to the start of the table (negative numbers sort first)
	assert.Equal(t, []string{"2y", "2x", "1y", "1x", "-1y", "-1x"}, runRange(&RangeReq{
		StartCmp: OP_LE, Start: []Cell{intCell(2)}, StopCmp: OP_GE,
	}))
	// (a, b) > (2, "x"), using the full key
	assert.Equal(t, []string{"2y", "3x", "3y"}, runRange(&RangeReq{
		StartCmp: OP_GT, Start: []Cell{intCell(2), strCell("x")}, StopCmp: OP_LE,
	}))
	// (a, b) < (2, "y"), downward
	assert.Equal(t, []string{"2x", "1y", "1x", "-1y", "-1x"}, runRange(&RangeReq{
		StartCmp: OP_LT, Start: []Cell{intCell(2), strCell("y")}, StopCmp: OP_GE,
	}))
}

func TestRangeRejectsBadRequests(t *testing.T) {
	db := openFreshDB(t)
	schema := &Schema{
		Table: "t",
		Cols:  []Column{{Name: "k", Type: TypeI64}},
		PKey:  []int{0},
	}

	badRequests := map[string]*RangeReq{
		"both bounds point the same way": {StartCmp: OP_GE, StopCmp: OP_GT},
		"unknown operator":               {StartCmp: ExprOp(99), StopCmp: OP_LE},
		"wrong value type":               {StartCmp: OP_GE, StopCmp: OP_LE, Start: []Cell{strCell("x")}},
		"too many key values":            {StartCmp: OP_GE, StopCmp: OP_LE, Start: []Cell{intCell(1), intCell(2)}},
	}
	for name, req := range badRequests {
		_, err := db.Range(schema, req)
		assert.NotNil(t, err, name)
	}
}

func TestKVRangeBounds(t *testing.T) {
	kv := openFreshKV(t)
	for _, key := range []string{"c", "e", "g"} {
		kv.Set([]byte(key), []byte(key))
	}

	collect := func(start, stop string, desc bool) []string {
		iter, err := kv.Range([]byte(start), []byte(stop), desc)
		require.Nil(t, err)

		var keys []string
		for ; err == nil && iter.Valid(); err = iter.Next() {
			keys = append(keys, string(iter.Key()))
		}
		require.Nil(t, err)
		return keys
	}

	assert.Equal(t, []string{"c", "e", "g"}, collect("a", "z", false))
	assert.Equal(t, []string{"e"}, collect("d", "f", false))
	assert.Equal(t, []string{"e", "g"}, collect("e", "g", false)) // both ends inclusive
	assert.Empty(t, collect("a", "b", false))

	assert.Equal(t, []string{"g", "e", "c"}, collect("z", "a", true))
	assert.Equal(t, []string{"e", "c"}, collect("f", "c", true))
	assert.Equal(t, []string{"g", "e"}, collect("g", "e", true)) // both ends inclusive
	assert.Empty(t, collect("b", "a", true))
}

func TestDecodeStrKeyRejectsBadInput(t *testing.T) {
	badInputs := [][]byte{
		{},                      // nothing at all: no terminator
		{'a', 'b'},              // no terminator
		{'a', 0x01},             // escape byte at the very end
		{'a', 0x01, 0x03, 0x00}, // escape followed by an invalid code
	}
	for _, data := range badInputs {
		_, _, err := decodeStrKey(data)
		assert.NotNil(t, err, "input: %v", data)
	}
}
