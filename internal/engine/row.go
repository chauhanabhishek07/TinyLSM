package engine

import (
	"bytes"
	"errors"
	"fmt"
)

// Row holds one cell per column of its table, in the schema's column order.
//
// In the key-value store a row is split in two:
//
//	key   = table name | 0x00 | for each primary key column (in PKey order):
//	        [type byte][cell in key format] | 0x00
//	value = the other columns, in schema order, in value format
//
// The key format preserves sort order, so rows come out of the KV sorted
// by their primary key.
type Row []Cell

// ErrOutOfRange is returned by DecodeKey for a key that belongs to a
// different table. Scans use it to know they have left their table.
var ErrOutOfRange = errors.New("key does not belong to this table")

const (
	// keyTerminator ends every full key. It makes a full key sort after the
	// same prefix padded with "-infinity" (nothing appended).
	keyTerminator byte = 0x00

	// plusInfinityByte is larger than any byte that can follow a key prefix
	// (a type byte or the terminator), so prefix+0xff sorts after every key
	// that starts with prefix.
	plusInfinityByte byte = 0xff
)

// EncodeKey returns the KV key for this row. Only the primary key cells
// need to be filled in, so Select and Delete can use it too.
func (row Row) EncodeKey(schema *Schema) []byte {
	row.mustHaveOneCellPerColumn(schema)

	keyCells := make([]Cell, len(schema.PKey))
	for i, colIndex := range schema.PKey {
		keyCells[i] = row[colIndex]
	}

	key := encodeKeyCells(schema, keyCells)
	return append(key, keyTerminator)
}

// EncodeKeyPrefix encodes the first few primary key cells, for range
// queries that give only a prefix of the key. The result is padded so that
// it can be compared with full keys: with +infinity (positive == true) it
// sorts after every key starting with the prefix, otherwise (-infinity) it
// sorts before all of them.
func EncodeKeyPrefix(schema *Schema, prefix []Cell, positive bool) []byte {
	key := encodeKeyCells(schema, prefix)
	if positive {
		key = append(key, plusInfinityByte)
	}
	return key
}

// encodeKeyCells returns the table prefix followed by the given cells,
// which must be the first primary key columns, in PKey order. A type byte
// before each cell guarantees that no column starts with 0xff.
func encodeKeyCells(schema *Schema, cells []Cell) []byte {
	if err := validateKeyCells(schema, cells); err != nil {
		panic(err) // callers that handle user input validate first
	}

	key := schema.keyPrefix()
	for _, cell := range cells {
		key = append(key, byte(cell.Type))
		key = cell.EncodeKey(key)
	}
	return key
}

// validateKeyCells checks that cells can be the first cells of a primary
// key of the table: not too many, and of the right types.
func validateKeyCells(schema *Schema, cells []Cell) error {
	if len(cells) > len(schema.PKey) {
		return fmt.Errorf("%d key values given, but the primary key of table %q has %d columns",
			len(cells), schema.Table, len(schema.PKey))
	}
	for i, cell := range cells {
		column := schema.Cols[schema.PKey[i]]
		if cell.Type != column.Type {
			return fmt.Errorf("key value %d has type %d, but primary key column %q has type %d",
				i+1, cell.Type, column.Name, column.Type)
		}
	}
	return nil
}

// DecodeKey fills in the primary key cells of the row from a KV key. It
// returns ErrOutOfRange if the key belongs to another table.
func (row Row) DecodeKey(schema *Schema, key []byte) error {
	row.mustHaveOneCellPerColumn(schema)

	data, hasTablePrefix := bytes.CutPrefix(key, schema.keyPrefix())
	if !hasTablePrefix {
		return ErrOutOfRange
	}

	for _, colIndex := range schema.PKey {
		column := schema.Cols[colIndex]

		if len(data) == 0 || CellType(data[0]) != column.Type {
			return fmt.Errorf("key has no value of type %d for primary key column %q", column.Type, column.Name)
		}
		row[colIndex] = Cell{Type: column.Type}
		rest, err := row[colIndex].DecodeKey(data[1:]) // skip the type byte
		if err != nil {
			return fmt.Errorf("decoding primary key column %q: %w", column.Name, err)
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
