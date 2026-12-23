package engine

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