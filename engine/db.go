package engine

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
)

// DB is the relational layer on top of KV. A row is stored once under its
// primary key, with the other columns as the value, and each secondary index
// adds one more key per row, with an empty value (see Row).
//
// Every method of DB is a transaction by itself: all the keys that it
// changes are written together or not at all. To run several operations
// as one unit, start a transaction with NewTX.
type DB struct {
	KV KV
}

func (db *DB) Open() error  { return db.KV.Open() }
func (db *DB) Close() error { return db.KV.Close() }

// Select finds the row whose primary key matches the primary key cells of
// row, and fills in the remaining cells.
func (db *DB) Select(schema *Schema, row Row) (found bool, err error) {
	tx := db.NewTX()
	defer tx.Abort()
	return tx.selectRow(schema, row)
}

// Insert adds a new row. It returns false if a row with the same primary
// key already exists.
func (db *DB) Insert(schema *Schema, row Row) (inserted bool, err error) {
	tx := db.NewTX()
	inserted, err = tx.insertRow(schema, row)
	return abortOrCommit(tx, inserted, err)
}

// Update changes an existing row. It returns false if no row has this
// primary key, or if the row already holds exactly these values.
func (db *DB) Update(schema *Schema, row Row) (updated bool, err error) {
	tx := db.NewTX()
	updated, err = tx.updateRow(schema, row)
	return abortOrCommit(tx, updated, err)
}

// Upsert inserts the row, or overwrites the existing row with the same
// primary key. It returns true if the stored data changed.
func (db *DB) Upsert(schema *Schema, row Row) (changed bool, err error) {
	tx := db.NewTX()
	changed, err = tx.upsertRow(schema, row)
	return abortOrCommit(tx, changed, err)
}

// Delete removes the row with the primary key in row, and its index
// entries. It returns false if there was no such row.
func (db *DB) Delete(schema *Schema, row Row) (deleted bool, err error) {
	tx := db.NewTX()
	deleted, err = tx.deleteRow(schema, row)
	return abortOrCommit(tx, deleted, err)
}

// readOnlyView is a transaction that the KV does not track, so there is
// nothing to release. See KV.readOnlyView for its limits.
func (db *DB) readOnlyView() *DBTX {
	return &DBTX{kv: db.KV.readOnlyView(), tables: map[string]Schema{}}
}

// Range returns an iterator over the committed rows inside the range. In
// concurrent code, use NewTX and DBTX.Range instead.
func (db *DB) Range(schema *Schema, req *RangeReq) (*RowIterator, error) {
	return db.readOnlyView().Range(schema, req)
}

// Seek returns an iterator over the committed rows from the first one whose
// primary key is >= the primary key in row, up to the end of the table. In
// concurrent code, use NewTX and DBTX.Seek instead.
func (db *DB) Seek(schema *Schema, row Row) (*RowIterator, error) {
	return db.readOnlyView().Seek(schema, row)
}

// DBTX is a transaction on a DB: a KVTX plus the table operations. All the
// keys that one operation changes (the row and its index entries) are
// written through the same transaction, so they are applied together.
//
// The methods that change data run in a nested transaction of their own, so
// each one is atomic: if it fails midway, none of its changes remain, and
// the changes of the earlier operations of this transaction are kept.
type DBTX struct {
	kv *KVTX

	// tables caches the schemas read in this transaction. A schema created
	// in a transaction that is aborted must not be remembered.
	tables map[string]Schema
}

// NewTX starts a transaction.
func (db *DB) NewTX() *DBTX {
	return &DBTX{kv: db.KV.NewTX(), tables: map[string]Schema{}}
}

// NewTX starts a nested transaction.
func (tx *DBTX) NewTX() *DBTX {
	return &DBTX{kv: tx.kv.NewTX(), tables: map[string]Schema{}}
}

func (tx *DBTX) Commit() error { return tx.kv.Commit() }
func (tx *DBTX) Abort()        { tx.kv.Abort() }

// ---- the operations ----

// Select finds the row whose primary key matches the primary key cells of
// row, and fills in the remaining cells. Only the primary key cells of row
// need to be set on input.
func (tx *DBTX) Select(schema *Schema, row Row) (found bool, err error) {
	return tx.selectRow(schema, row)
}

// Insert adds a new row. It returns false if a row with the same primary
// key already exists, and leaves that row unchanged.
func (tx *DBTX) Insert(schema *Schema, row Row) (inserted bool, err error) {
	inner := tx.NewTX()
	inserted, err = inner.insertRow(schema, row)
	return abortOrCommit(inner, inserted, err)
}

// Update changes an existing row. It returns false if no row has this
// primary key, or if the row already holds exactly these values.
func (tx *DBTX) Update(schema *Schema, row Row) (updated bool, err error) {
	inner := tx.NewTX()
	updated, err = inner.updateRow(schema, row)
	return abortOrCommit(inner, updated, err)
}

// Upsert inserts the row, or overwrites the existing row with the same
// primary key. It returns true if the stored data changed.
func (tx *DBTX) Upsert(schema *Schema, row Row) (changed bool, err error) {
	inner := tx.NewTX()
	changed, err = inner.upsertRow(schema, row)
	return abortOrCommit(inner, changed, err)
}

// Delete removes the row with the primary key in row, and its index
// entries. Only the primary key cells of row need to be set. It returns
// false if there was no such row.
func (tx *DBTX) Delete(schema *Schema, row Row) (deleted bool, err error) {
	inner := tx.NewTX()
	deleted, err = inner.deleteRow(schema, row)
	return abortOrCommit(inner, deleted, err)
}

// ---- the operations themselves, without a transaction of their own ----

func (tx *DBTX) selectRow(schema *Schema, row Row) (bool, error) {
	val, found, err := tx.kv.Get(row.EncodeKey(schema, 0))
	if err != nil || !found {
		return false, err
	}

	if err := row.DecodeVal(schema, val); err != nil {
		return false, err
	}
	return true, nil
}

func (tx *DBTX) insertRow(schema *Schema, row Row) (bool, error) {
	_, exists, err := tx.kv.Get(row.EncodeKey(schema, 0))
	if err != nil || exists {
		return false, err
	}
	return tx.writeNewRow(schema, row)
}

func (tx *DBTX) updateRow(schema *Schema, row Row) (bool, error) {
	oldRow, found, err := tx.loadRow(schema, row)
	if err != nil || !found {
		return false, err
	}
	return tx.replaceRow(schema, oldRow, row)
}

func (tx *DBTX) upsertRow(schema *Schema, row Row) (bool, error) {
	oldRow, found, err := tx.loadRow(schema, row)
	if err != nil {
		return false, err
	}
	if found {
		return tx.replaceRow(schema, oldRow, row)
	}
	return tx.writeNewRow(schema, row)
}

func (tx *DBTX) deleteRow(schema *Schema, row Row) (bool, error) {
	// The index entries are built from the stored values, which row may not have.
	oldRow, found, err := tx.loadRow(schema, row)
	if err != nil || !found {
		return false, err
	}

	deleted, err := tx.kv.Del(oldRow.EncodeKey(schema, 0))
	if err != nil {
		return false, err
	}
	for indexNo := 1; indexNo < len(schema.Indices); indexNo++ {
		if _, err := tx.kv.Del(oldRow.EncodeKey(schema, indexNo)); err != nil {
			return false, err
		}
	}
	return deleted, nil
}

// loadRow reads the stored row that has the same primary key as keyRow.
func (tx *DBTX) loadRow(schema *Schema, keyRow Row) (Row, bool, error) {
	row := schema.NewRow()
	for _, colIndex := range schema.primaryKey() {
		row[colIndex] = keyRow[colIndex]
	}

	found, err := tx.selectRow(schema, row)
	return row, found, err
}

// writeNewRow writes a row that is known not to exist yet, with its index
// entries.
func (tx *DBTX) writeNewRow(schema *Schema, row Row) (bool, error) {
	for indexNo := 1; indexNo < len(schema.Indices); indexNo++ {
		if _, err := tx.kv.Set(row.EncodeKey(schema, indexNo), nil); err != nil {
			return false, err
		}
	}
	return tx.kv.SetEx(row.EncodeKey(schema, 0), row.EncodeVal(schema), ModeInsert)
}

// replaceRow overwrites the stored row oldRow with newRow, which has the
// same primary key, and brings the index entries along. An index entry only
// changes if one of the columns of its index changed.
func (tx *DBTX) replaceRow(schema *Schema, oldRow, newRow Row) (bool, error) {
	newVal := newRow.EncodeVal(schema)
	if bytes.Equal(oldRow.EncodeVal(schema), newVal) {
		return false, nil // nothing changes, so no index entry changes either
	}

	if _, err := tx.kv.SetEx(newRow.EncodeKey(schema, 0), newVal, ModeUpdate); err != nil {
		return false, err
	}
	for indexNo := 1; indexNo < len(schema.Indices); indexNo++ {
		oldKey, newKey := oldRow.EncodeKey(schema, indexNo), newRow.EncodeKey(schema, indexNo)
		if bytes.Equal(oldKey, newKey) {
			continue
		}
		if _, err := tx.kv.Del(oldKey); err != nil {
			return false, err
		}
		if _, err := tx.kv.Set(newKey, nil); err != nil {
			return false, err
		}
	}
	return true, nil
}

// RangeReq describes a range over an index. Start and Stop can be full
// keys of the index or just a prefix of one, and need not be the same
// length.
//
// The comparison of the start decides the direction: >= and > walk upward,
// <= and < walk downward. The comparison of the stop must point the other
// way. For example, "1 <= a and a < 5" on the primary key is:
//
//	RangeReq{StartCmp: OP_GE, Start: {1}, StopCmp: OP_LT, Stop: {5}}
//
// An empty Stop means "to the end of the index".
type RangeReq struct {
	StartCmp ExprOp // <= >= < >
	StopCmp  ExprOp
	Start    []Cell
	Stop     []Cell
	IndexNo  int // which index to scan; 0 is the primary key
}

// isDescending reports whether walking from a bound with this comparison
// goes toward smaller keys.
func isDescending(op ExprOp) bool {
	switch op {
	case OP_LE, OP_LT:
		return true
	case OP_GE, OP_GT:
		return false
	default:
		panic(fmt.Sprintf("unknown comparison operator %d", op))
	}
}

// padsWithPlusInfinity says how to turn a key prefix into a full-key bound
// for this comparison: <= and > use +infinity, >= and < use -infinity.
// (See EncodeKeyPrefix.)
func padsWithPlusInfinity(op ExprOp) bool {
	switch op {
	case OP_LE, OP_GT:
		return true
	case OP_GE, OP_LT:
		return false
	default:
		panic(fmt.Sprintf("unknown comparison operator %d", op))
	}
}

func validateRangeReq(schema *Schema, req *RangeReq) error {
	if !req.StartCmp.isOrderingComparison() || !req.StopCmp.isOrderingComparison() {
		return errors.New("range uses an unknown comparison operator")
	}
	if isDescending(req.StartCmp) == isDescending(req.StopCmp) {
		return errors.New("range start and stop must point in opposite directions (for example >= with <=)")
	}
	if err := validateKeyCells(schema, req.IndexNo, req.Start); err != nil {
		return fmt.Errorf("range start: %w", err)
	}
	if err := validateKeyCells(schema, req.IndexNo, req.Stop); err != nil {
		return fmt.Errorf("range stop: %w", err)
	}
	return nil
}

// Range returns an iterator over the rows inside the range, as the
// transaction sees them, in the order of the chosen index and in the
// direction given by req.StartCmp.
func (tx *DBTX) Range(schema *Schema, req *RangeReq) (*RowIterator, error) {
	if err := validateRangeReq(schema, req); err != nil {
		return nil, err
	}

	startKey := EncodeKeyPrefix(schema, req.IndexNo, req.Start, padsWithPlusInfinity(req.StartCmp))
	stopKey := EncodeKeyPrefix(schema, req.IndexNo, req.Stop, padsWithPlusInfinity(req.StopCmp))
	descending := isDescending(req.StartCmp)

	kvIter, err := tx.kv.Range(startKey, stopKey, descending)
	if err != nil {
		return nil, err
	}
	return newRowIterator(tx, schema, req.IndexNo, kvIter)
}

// Seek returns an iterator over the rows from the first one whose primary
// key is >= the primary key in row, up to the end of the table. Only the
// primary key cells of row are used.
func (tx *DBTX) Seek(schema *Schema, row Row) (*RowIterator, error) {
	if len(row) != len(schema.Cols) {
		return nil, fmt.Errorf("row has %d cells but table %q has %d columns",
			len(row), schema.Table, len(schema.Cols))
	}

	startCells := make([]Cell, len(schema.primaryKey()))
	for i, colIndex := range schema.primaryKey() {
		startCells[i] = row[colIndex]
	}

	return tx.Range(schema, &RangeReq{
		StartCmp: OP_GE,
		StopCmp:  OP_LE, // no Stop cells: +infinity, the end of the index
		Start:    startCells,
	})
}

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
