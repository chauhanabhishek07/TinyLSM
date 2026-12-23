package engine

import "bytes"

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