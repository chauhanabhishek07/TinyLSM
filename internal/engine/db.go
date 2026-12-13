package engine

// DB is the relational layer on top of KV. Rows are stored one per KV
// entry: the primary key columns become the key, the rest become the
// value. Every operation identifies a row by its primary key.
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

// Select finds the row whose primary key matches the key cells of row,
// and fills in the remaining cells. Only the primary key cells of row
// need to be set on input.
func (db *DB) Select(schema *Schema, row Row) (found bool, err error) {
	key := row.EncodeKey(schema)

	encodedVal, found, err := db.KV.Get(key)
	if err != nil || !found {
		return false, err
	}

	if err := row.DecodeVal(schema, encodedVal); err != nil {
		return false, err
	}
	return true, nil
}

// Insert adds a new row. It returns false if a row with the same primary
// key already exists, and leaves that row unchanged.
func (db *DB) Insert(schema *Schema, row Row) (inserted bool, err error) {
	return db.writeRow(schema, row, ModeInsert)
}

// Update changes an existing row. It returns false if no row has this
// primary key, or if the row already holds exactly these values.
func (db *DB) Update(schema *Schema, row Row) (updated bool, err error) {
	return db.writeRow(schema, row, ModeUpdate)
}

// Upsert inserts the row, or overwrites the existing row with the same
// primary key. It returns true if the stored data changed.
func (db *DB) Upsert(schema *Schema, row Row) (changed bool, err error) {
	return db.writeRow(schema, row, ModeUpsert)
}

// Delete removes the row with the primary key in row. Only the primary
// key cells of row need to be set. It returns false if there was no such row.
func (db *DB) Delete(schema *Schema, row Row) (deleted bool, err error) {
	key := row.EncodeKey(schema)
	return db.KV.Del(key)
}

// writeRow encodes a complete row and stores it using the given mode.
func (db *DB) writeRow(schema *Schema, row Row, mode UpdateMode) (changed bool, err error) {
	key := row.EncodeKey(schema)
	val := row.EncodeVal(schema)
	return db.KV.SetEx(key, val, mode)
}
