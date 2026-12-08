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
//	key   = table prefix + the primary key columns
//	value = all the other columns
type Row []Cell

// columnFilter decides whether a column (given by its index) takes part
// in an operation.
type columnFilter func(colIndex int) bool

// EncodeKey returns the KV key for this row: the table prefix followed by
// the primary key columns, in schema column order. Only the primary key
// cells need to be filled in, so Select and Delete can use it too.
func (row Row) EncodeKey(schema *Schema) []byte {
	row.mustHaveOneCellPerColumn(schema)

	return row.encodeColumns(schema.keyPrefix(), schema, schema.isPrimaryKeyColumn)
}

// EncodeVal returns the KV value for this row: every column that is not
// part of the primary key, in schema column order.
func (row Row) EncodeVal(schema *Schema) []byte {
	row.mustHaveOneCellPerColumn(schema)

	return row.encodeColumns(nil, schema, schema.isValueColumn)
}

// DecodeKey fills in the primary key cells of the row from a KV key.
func (row Row) DecodeKey(schema *Schema, key []byte) error {
	row.mustHaveOneCellPerColumn(schema)

	keyWithoutPrefix, hasPrefix := bytes.CutPrefix(key, schema.keyPrefix())
	if !hasPrefix {
		return fmt.Errorf("key does not belong to table %q", schema.Table)
	}
	return row.decodeColumns(schema, keyWithoutPrefix, schema.isPrimaryKeyColumn)
}

// DecodeVal fills in the non-primary-key cells of the row from a KV value.
func (row Row) DecodeVal(schema *Schema, val []byte) error {
	row.mustHaveOneCellPerColumn(schema)

	return row.decodeColumns(schema, val, schema.isValueColumn)
}

// encodeColumns appends the cells selected by include to dst, in column
// order. Only the selected cells are type-checked, because the others may
// be empty placeholders.
func (row Row) encodeColumns(dst []byte, schema *Schema, include columnFilter) []byte {
	for colIndex := range row {
		if !include(colIndex) {
			continue
		}

		column := schema.Cols[colIndex]
		ensure(row[colIndex].Type == column.Type,
			"cell %d has type %d but column %q has type %d",
			colIndex, row[colIndex].Type, column.Name, column.Type)

		dst = row[colIndex].Encode(dst)
	}
	return dst
}

// decodeColumns reads the columns selected by include from data, in
// column order. It fails if the data is too short or has bytes left over.
func (row Row) decodeColumns(schema *Schema, data []byte, include columnFilter) error {
	for colIndex, column := range schema.Cols {
		if !include(colIndex) {
			continue
		}

		row[colIndex] = Cell{Type: column.Type}
		remaining, err := row[colIndex].Decode(data)
		if err != nil {
			return fmt.Errorf("decoding column %q: %w", column.Name, err)
		}
		data = remaining
	}

	if len(data) != 0 {
		return errors.New("unexpected bytes left after decoding all columns")
	}
	return nil
}

func (row Row) mustHaveOneCellPerColumn(schema *Schema) {
	ensure(len(row) == len(schema.Cols),
		"row has %d cells but table %q has %d columns", len(row), schema.Table, len(schema.Cols))
}