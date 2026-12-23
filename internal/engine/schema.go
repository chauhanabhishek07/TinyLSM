package engine

import "slices"

// Schema describes one table.
type Schema struct {
	Table string
	Cols  []Column

	// Indices lists the indexes of the table. Each index is a list of column
	// positions (indexes into Cols). Indices[0] is the primary key, and the
	// others are secondary indexes. A secondary index ends with the primary
	// key columns that it does not already contain, which makes its keys
	// unique and leads from an index entry to the row.
	Indices [][]int
}

// Column is one named, typed column of a table.
type Column struct {
	Name string
	Type CellType
}

// tableNameTerminator ends the table name in every key. It keeps tables
// like "ab" and "abc" from sharing key prefixes.
const tableNameTerminator byte = 0x00

// maxIndices is how many indexes a table can have, the primary key
// included: the number of an index is stored in one byte of every key.
const maxIndices = 256

// NewRow returns a row with one empty cell per column of the schema.
func (schema *Schema) NewRow() Row {
	return make(Row, len(schema.Cols))
}

// primaryKey returns the columns of the primary key.
func (schema *Schema) primaryKey() []int {
	return schema.Indices[0]
}

// keyPrefix returns the bytes every key of one index starts with: the
// table name, a terminator and the number of the index.
func (schema *Schema) keyPrefix(indexNo int) []byte {
	return append([]byte(schema.Table), tableNameTerminator, byte(indexNo))
}

func (schema *Schema) isPrimaryKeyColumn(colIndex int) bool {
	return slices.Contains(schema.primaryKey(), colIndex)
}

func (schema *Schema) isValueColumn(colIndex int) bool {
	return !schema.isPrimaryKeyColumn(colIndex)
}