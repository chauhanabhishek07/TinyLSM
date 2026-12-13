package engine

import "slices"

// Schema describes one table.
type Schema struct {
	Table string
	Cols  []Column
	PKey  []int // indexes (into Cols) of the primary key columns
}

// Column is one named, typed column of a table.
type Column struct {
	Name string
	Type CellType
}

// tableNameTerminator ends the table-name prefix of every key. It keeps
// tables like "ab" and "abc" from sharing key prefixes.
const tableNameTerminator byte = 0x00

// NewRow returns a row with one empty cell per column of the schema.
func (schema *Schema) NewRow() Row {
	return make(Row, len(schema.Cols))
}

// keyPrefix returns the bytes every key of this table starts with.
func (schema *Schema) keyPrefix() []byte {
	return append([]byte(schema.Table), tableNameTerminator)
}

func (schema *Schema) isPrimaryKeyColumn(colIndex int) bool {
	return slices.Contains(schema.PKey, colIndex)
}

func (schema *Schema) isValueColumn(colIndex int) bool {
	return !schema.isPrimaryKeyColumn(colIndex)
}
