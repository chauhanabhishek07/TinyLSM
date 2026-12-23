package engine

import "bytes"

// DB is the relational layer on top of KV. A row is stored once under its
// primary key, with the other columns as the value. Each secondary index
// adds one more key per row, with an empty value (see Row).
//
// Changing a row writes several keys, one after another, and nothing makes
// that atomic yet. The order of the writes is chosen so that a crash can
// leave stale index entries behind, but never a row that is missing from an
// index. Index scans recognize and skip stale entries (see RowIterator).
type DB struct {
	KV KV

	// tables caches the schema of each table by name, so SQL statements
	// do not decode the stored schema every time. See GetSchema.
	tables map[string]Schema
}

func (db *DB) Open() error {
	db.tables = map[string]Schema{}
	return db.KV.Open()
}

func (db *DB) Close() error { return db.KV.Close() }

// Select finds the row whose primary key matches the primary key cells of
// row, and fills in the remaining cells. Only the primary key cells of row
// need to be set on input.
func (db *DB) Select(schema *Schema, row Row) (found bool, err error) {
	val, found, err := db.KV.Get(row.EncodeKey(schema, 0))
	if err != nil || !found {
		return false, err
	}

	if err := row.DecodeVal(schema, val); err != nil {
		return false, err
	}
	return true, nil
}

// Insert adds a new row. It returns false if a row with the same primary
// key already exists, and leaves that row unchanged.
func (db *DB) Insert(schema *Schema, row Row) (inserted bool, err error) {
	_, exists, err := db.KV.Get(row.EncodeKey(schema, 0))
	if err != nil || exists {
		return false, err
	}
	return db.insertRow(schema, row)
}

// Update changes an existing row. It returns false if no row has this
// primary key, or if the row already holds exactly these values.
func (db *DB) Update(schema *Schema, row Row) (updated bool, err error) {
	oldRow, found, err := db.loadRow(schema, row)
	if err != nil || !found {
		return false, err
	}
	return db.replaceRow(schema, oldRow, row)
}

// Upsert inserts the row, or overwrites the existing row with the same
// primary key. It returns true if the stored data changed.
func (db *DB) Upsert(schema *Schema, row Row) (changed bool, err error) {
	oldRow, found, err := db.loadRow(schema, row)
	if err != nil {
		return false, err
	}
	if found {
		return db.replaceRow(schema, oldRow, row)
	}
	return db.insertRow(schema, row)
}

// Delete removes the row with the primary key in row, and its index
// entries. Only the primary key cells of row need to be set. It returns
// false if there was no such row.
func (db *DB) Delete(schema *Schema, row Row) (deleted bool, err error) {
	// The index entries are built from the stored values, which row may not have.
	oldRow, found, err := db.loadRow(schema, row)
	if err != nil || !found {
		return false, err
	}

	// The row first: a crash in the middle leaves stale index entries, which
	// scans skip, instead of a row that is missing from an index.
	deleted, err = db.KV.Del(oldRow.EncodeKey(schema, 0))
	if err != nil {
		return false, err
	}
	for indexNo := 1; indexNo < len(schema.Indices); indexNo++ {
		if _, err := db.KV.Del(oldRow.EncodeKey(schema, indexNo)); err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

// loadRow reads the stored row that has the same primary key as keyRow.
func (db *DB) loadRow(schema *Schema, keyRow Row) (Row, bool, error) {
	row := schema.NewRow()
	for _, colIndex := range schema.primaryKey() {
		row[colIndex] = keyRow[colIndex]
	}

	found, err := db.Select(schema, row)
	return row, found, err
}

// insertRow writes a row that is known not to exist yet.
func (db *DB) insertRow(schema *Schema, row Row) (bool, error) {
	// The index entries first, then the row.
	for indexNo := 1; indexNo < len(schema.Indices); indexNo++ {
		if _, err := db.KV.Set(row.EncodeKey(schema, indexNo), nil); err != nil {
			return false, err
		}
	}
	return db.KV.SetEx(row.EncodeKey(schema, 0), row.EncodeVal(schema), ModeInsert)
}

// replaceRow overwrites the stored row oldRow with newRow, which has the
// same primary key, and brings the index entries along. An index entry only
// changes if one of the columns of its index changed.
func (db *DB) replaceRow(schema *Schema, oldRow, newRow Row) (bool, error) {
	newVal := newRow.EncodeVal(schema)
	if bytes.Equal(oldRow.EncodeVal(schema), newVal) {
		return false, nil // nothing changes, so no index entry changes either
	}

	// 1. The entries that the new row needs and the old one did not have.
	for indexNo := 1; indexNo < len(schema.Indices); indexNo++ {
		oldKey, newKey := oldRow.EncodeKey(schema, indexNo), newRow.EncodeKey(schema, indexNo)
		if !bytes.Equal(oldKey, newKey) {
			if _, err := db.KV.Set(newKey, nil); err != nil {
				return false, err
			}
		}
	}

	// 2. The row itself.
	if _, err := db.KV.SetEx(newRow.EncodeKey(schema, 0), newVal, ModeUpdate); err != nil {
		return false, err
	}

	// 3. The entries that belonged to the old row only.
	for indexNo := 1; indexNo < len(schema.Indices); indexNo++ {
		oldKey, newKey := oldRow.EncodeKey(schema, indexNo), newRow.EncodeKey(schema, indexNo)
		if !bytes.Equal(oldKey, newKey) {
			if _, err := db.KV.Del(oldKey); err != nil {
				return true, err
			}
		}
	}
	return true, nil
}