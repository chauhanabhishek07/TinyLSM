package engine

import (
	"errors"
	"slices"
)

// RowIterator walks over the rows of one table. It wraps a KV iterator and
// decodes each key-value pair into a Row.
type RowIterator struct {
	schema *Schema
	iter   *RangedKVIter
	valid  bool // false once the iterator has left the range or the table
	row    Row  // the decoded current row
}

func newRowIterator(schema *Schema, kvIter *RangedKVIter) (*RowIterator, error) {
	iter := &RowIterator{schema: schema, iter: kvIter, row: schema.NewRow()}
	if err := iter.loadCurrentRow(); err != nil {
		return nil, err
	}
	return iter, nil
}

// loadCurrentRow decodes the KV entry the underlying iterator points at.
// If there is none, or it belongs to another table, the iterator becomes
// invalid.
func (iter *RowIterator) loadCurrentRow() error {
	iter.valid = false
	if !iter.iter.Valid() {
		return nil
	}

	if err := iter.row.DecodeKey(iter.schema, iter.iter.Key()); err != nil {
		if errors.Is(err, ErrOutOfRange) {
			return nil // this key belongs to the next table: we are done
		}
		return err
	}
	if err := iter.row.DecodeVal(iter.schema, iter.iter.Val()); err != nil {
		return err
	}

	iter.valid = true
	return nil
}

// Valid reports whether the iterator points at a row.
func (iter *RowIterator) Valid() bool {
	return iter.valid
}

// Row returns a copy of the current row, so it stays unchanged after Next.
func (iter *RowIterator) Row() Row {
	ensure(iter.valid, "Row called on an iterator that is out of range")
	return slices.Clone(iter.row)
}

// Next moves to the next row in the direction of the range.
func (iter *RowIterator) Next() error {
	if err := iter.iter.Next(); err != nil {
		return err
	}
	return iter.loadCurrentRow()
}
