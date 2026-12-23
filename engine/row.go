package engine

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
)

// Schema describes one table.
type Schema struct {
	Table string
	Cols  []Column

	// Indices lists the indexes of the table. Each index is a list of column
	// positions (indexes into Cols). Indices[0] is the primary key, and the
	// others are secondary indexes. A secondary index ends with the primary
	// key columns that it does not already contain, which makes its keys
	// unique and leads from an index entry to the row.
	Indices [][]int
}

// Column is one named, typed column of a table.
type Column struct {
	Name string
	Type CellType
}

// tableNameTerminator ends the table name in every key. It keeps tables
// like "ab" and "abc" from sharing key prefixes.
const tableNameTerminator byte = 0x00

// maxIndices is how many indexes a table can have, the primary key
// included: the number of an index is stored in one byte of every key.
const maxIndices = 256

// NewRow returns a row with one empty cell per column of the schema.
func (schema *Schema) NewRow() Row {
	return make(Row, len(schema.Cols))
}

// primaryKey returns the columns of the primary key.
func (schema *Schema) primaryKey() []int {
	return schema.Indices[0]
}

// keyPrefix returns the bytes every key of one index starts with: the
// table name, a terminator and the number of the index.
func (schema *Schema) keyPrefix(indexNo int) []byte {
	return append([]byte(schema.Table), tableNameTerminator, byte(indexNo))
}

func (schema *Schema) isPrimaryKeyColumn(colIndex int) bool {
	return slices.Contains(schema.primaryKey(), colIndex)
}

func (schema *Schema) isValueColumn(colIndex int) bool {
	return !schema.isPrimaryKeyColumn(colIndex)
}

// Row holds one cell per column of its table, in the schema's column order.
//
// In the key-value store a table has one set of keys per index:
//
//	primary key (index 0)
//	    key   = table name | 0x00 | 0 | the primary key columns | 0x00
//	    value = the other columns
//	secondary index n
//	    key   = table name | 0x00 | n | the columns of the index | 0x00
//	    value = empty
//
// Each column in a key is written as [type byte][cell in key format]. The
// key format preserves sort order, so entries come out of the KV sorted by
// the columns of their index.
type Row []Cell

// ErrOutOfRange is returned by DecodeKey for a key that belongs to a
// different index or table. Scans use it to know they have left their index.
var ErrOutOfRange = errors.New("key does not belong to this index")

const (
	// keyTerminator ends every full key. It makes a full key sort after the
	// same prefix padded with "-infinity" (nothing appended).
	keyTerminator byte = 0x00

	// plusInfinityByte is larger than any byte that can follow a key prefix
	// (a type byte or the terminator), so prefix+0xff sorts after every key
	// that starts with prefix.
	plusInfinityByte byte = 0xff
)

func ensureIndexExists(schema *Schema, indexNo int) {
	ensure(0 <= indexNo && indexNo < len(schema.Indices),
		"table %q has no index number %d", schema.Table, indexNo)
}

// EncodeKey returns the KV key of this row in one index. For the primary
// key (index 0) only the primary key cells need to be filled in.
func (row Row) EncodeKey(schema *Schema, indexNo int) []byte {
	row.mustHaveOneCellPerColumn(schema)
	ensureIndexExists(schema, indexNo)

	index := schema.Indices[indexNo]
	keyCells := make([]Cell, len(index))
	for i, colIndex := range index {
		keyCells[i] = row[colIndex]
	}

	key := encodeKeyCells(schema, indexNo, keyCells)
	return append(key, keyTerminator)
}

// EncodeKeyPrefix encodes the first few cells of an index key, for range
// queries that give only a prefix of the key. The result is padded so that
// it can be compared with full keys: with +infinity (positive == true) it
// sorts after every key starting with the prefix, otherwise (-infinity) it
// sorts before all of them.
func EncodeKeyPrefix(schema *Schema, indexNo int, prefix []Cell, positive bool) []byte {
	key := encodeKeyCells(schema, indexNo, prefix)
	if positive {
		key = append(key, plusInfinityByte)
	}
	return key
}

// encodeKeyCells returns the key prefix of an index followed by the given
// cells, which must be the first columns of that index, in order. A type
// byte before each cell guarantees that no column starts with 0xff.
func encodeKeyCells(schema *Schema, indexNo int, cells []Cell) []byte {
	if err := validateKeyCells(schema, indexNo, cells); err != nil {
		panic(err) // callers that handle user input validate first
	}

	key := schema.keyPrefix(indexNo)
	for _, cell := range cells {
		key = append(key, byte(cell.Type))
		key = cell.EncodeKey(key)
	}
	return key
}

// validateKeyCells checks that cells can be the first cells of a key of the
// index: the index exists, there are not too many cells, and their types fit.
func validateKeyCells(schema *Schema, indexNo int, cells []Cell) error {
	if indexNo < 0 || indexNo >= len(schema.Indices) {
		return fmt.Errorf("table %q has no index number %d", schema.Table, indexNo)
	}

	index := schema.Indices[indexNo]
	if len(cells) > len(index) {
		return fmt.Errorf("%d key values given, but index %d of table %q has only %d columns",
			len(cells), indexNo, schema.Table, len(index))
	}
	for i, cell := range cells {
		column := schema.Cols[index[i]]
		if cell.Type != column.Type {
			return fmt.Errorf("key value %d has type %d, but column %q has type %d",
				i+1, cell.Type, column.Name, column.Type)
		}
	}
	return nil
}

// DecodeKey fills in the cells of the row that are part of the index, from
// a KV key. For a secondary index that includes the primary key cells. It
// returns ErrOutOfRange if the key belongs to another index or table.
func (row Row) DecodeKey(schema *Schema, indexNo int, key []byte) error {
	row.mustHaveOneCellPerColumn(schema)
	ensureIndexExists(schema, indexNo)

	data, hasPrefix := bytes.CutPrefix(key, schema.keyPrefix(indexNo))
	if !hasPrefix {
		return ErrOutOfRange
	}

	for _, colIndex := range schema.Indices[indexNo] {
		column := schema.Cols[colIndex]

		if len(data) == 0 || CellType(data[0]) != column.Type {
			return fmt.Errorf("key has no value of type %d for column %q", column.Type, column.Name)
		}
		row[colIndex] = Cell{Type: column.Type}
		rest, err := row[colIndex].DecodeKey(data[1:]) // skip the type byte
		if err != nil {
			return fmt.Errorf("decoding column %q: %w", column.Name, err)
		}
		data = rest
	}

	if !bytes.Equal(data, []byte{keyTerminator}) {
		return errors.New("key does not end with the expected terminator")
	}
	return nil
}

// EncodeVal returns the KV value for this row: every column that is not
// part of the primary key, in schema column order.
func (row Row) EncodeVal(schema *Schema) []byte {
	row.mustHaveOneCellPerColumn(schema)

	var val []byte
	for colIndex := range row {
		if !schema.isValueColumn(colIndex) {
			continue
		}

		column := schema.Cols[colIndex]
		ensure(row[colIndex].Type == column.Type,
			"cell %d has type %d but column %q has type %d",
			colIndex, row[colIndex].Type, column.Name, column.Type)

		val = row[colIndex].EncodeVal(val)
	}
	return val
}

// DecodeVal fills in the non-primary-key cells of the row from a KV value.
func (row Row) DecodeVal(schema *Schema, val []byte) error {
	row.mustHaveOneCellPerColumn(schema)

	for colIndex, column := range schema.Cols {
		if !schema.isValueColumn(colIndex) {
			continue
		}

		row[colIndex] = Cell{Type: column.Type}
		rest, err := row[colIndex].DecodeVal(val)
		if err != nil {
			return fmt.Errorf("decoding column %q: %w", column.Name, err)
		}
		val = rest
	}

	if len(val) != 0 {
		return errors.New("unexpected bytes left after decoding all columns")
	}
	return nil
}

func (row Row) mustHaveOneCellPerColumn(schema *Schema) {
	ensure(len(row) == len(schema.Cols),
		"row has %d cells but table %q has %d columns", len(row), schema.Table, len(schema.Cols))
}
