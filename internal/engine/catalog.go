package engine

import (
	"encoding/json"
	"errors"
	"fmt"
)

// ErrTableNotFound is returned when a statement names a table that does
// not exist.
var ErrTableNotFound = errors.New("table not found")

// Every table schema is stored in KV under "@schema_" + the table name.
// '@' cannot appear in a table name, so a schema key can never collide
// with a row key, which starts with a table name.
const schemaKeyPrefix = "@schema_"

func schemaKey(table string) []byte {
	return []byte(schemaKeyPrefix + table)
}

// GetSchema returns the schema of a table. It checks the in-memory cache
// first, then the stored copy in KV.
func (db *DB) GetSchema(table string) (Schema, error) {
	if schema, isCached := db.tables[table]; isCached {
		return schema, nil
	}

	encodedSchema, found, err := db.KV.Get(schemaKey(table))
	if err != nil {
		return Schema{}, err
	}
	if !found {
		return Schema{}, fmt.Errorf("%w: %q", ErrTableNotFound, table)
	}

	var schema Schema
	if err := json.Unmarshal(encodedSchema, &schema); err != nil {
		return Schema{}, fmt.Errorf("stored schema of table %q is corrupt: %w", table, err)
	}

	db.tables[table] = schema
	return schema, nil
}

// createTable stores a new schema. It fails if the table already exists.
func (db *DB) createTable(schema Schema) error {
	encodedSchema, err := json.Marshal(schema)
	if err != nil {
		return fmt.Errorf("encoding schema of table %q: %w", schema.Table, err)
	}

	created, err := db.KV.SetEx(schemaKey(schema.Table), encodedSchema, ModeInsert)
	if err != nil {
		return err
	}
	if !created {
		return fmt.Errorf("table %q already exists", schema.Table)
	}

	db.tables[schema.Table] = schema
	return nil
}
