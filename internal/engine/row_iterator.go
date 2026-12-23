package engine

import (
	"bytes"
	"errors"
	"slices"
)

// RowIterator walks over the rows of one table, in the order of one of its
// indexes. It wraps a KV iterator and turns each entry into a Row: for the
// primary key the entry holds the whole row, and for a secondary index it
// holds the primary key, which is used to read the row from the table.
type RowIterator struct {
	tx      *DBTX
	schema  *Schema
	indexNo int
	iter    *RangedKVIter
	valid   bool // false once the iterator has left the range or the index
	row     Row  // the decoded current row
}

func newRowIterator(tx *DBTX, schema *Schema, indexNo int, kvIter *RangedKVIter) (*RowIterator, error) {
	iter := &RowIterator{
		tx:      tx,
		schema:  schema,
		indexNo: indexNo,
		iter:    kvIter,
		row:     schema.NewRow(),
	}
	if err := iter.loadCurrentRow(); err != nil {
		return nil, err
	}
	return iter, nil
}

// loadCurrentRow decodes the KV entry the underlying iterator points at
// into iter.row. Stale index entries are skipped. If there is no entry left
// in the range, or it belongs to another index or table, the iterator
// becomes invalid.
func (iter *RowIterator) loadCurrentRow() error {
	iter.valid = false

	for iter.iter.Valid() {
		err := iter.row.DecodeKey(iter.schema, iter.indexNo, iter.iter.Key())
		if errors.Is(err, ErrOutOfRange) {
			return nil // the next key belongs to another index or table: we are done
		}
		if err != nil {
			return err
		}

		var found bool
		if iter.indexNo == 0 {
			found = true
			err = iter.row.DecodeVal(iter.schema, iter.iter.Val())
		} else {
			found, err = iter.loadRowOfIndexEntry()
		}
		if err != nil {
			return err
		}
		if found {
			iter.valid = true
			return nil
		}

		// A stale index entry: skip it.
		if err := iter.iter.Next(); err != nil {
			return err
		}
	}
	return nil
}

// loadRowOfIndexEntry completes iter.row, which holds the columns decoded
// from a secondary index key (the primary key among them), by reading the
// row from the table. It reports false if the entry is stale, which means
// that no such row exists any more, or that the row no longer has the
// values that this entry says it has. A crash in the middle of a change
// can leave such entries behind.
func (iter *RowIterator) loadRowOfIndexEntry() (bool, error) {
		found, err := iter.tx.selectRow(iter.schema, iter.row)
	if err != nil || !found {
		return false, err
	}

	entryMatchesRow := bytes.Equal(iter.row.EncodeKey(iter.schema, iter.indexNo), iter.iter.Key())
	return entryMatchesRow, nil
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