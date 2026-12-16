package engine

import "fmt"

// makeCell builds a Cell from a plain Go value, for writing expected
// results in tests: an int becomes an int64 cell, a string a string cell.
func makeCell(value any) Cell {
	switch v := value.(type) {
	case int:
		return Cell{Type: TypeI64, I64: int64(v)}
	case int64:
		return Cell{Type: TypeI64, I64: v}
	case string:
		return Cell{Type: TypeStr, Str: []byte(v)}
	default:
		panic(fmt.Sprintf("makeCell: unsupported value type %T", value))
	}
}

// makeRow builds a Row from plain Go values:
//
//	makeRow(2, "ba")  ->  Row{makeCell(2), makeCell("ba")}
func makeRow(values ...any) Row {
	row := make(Row, len(values))
	for i, value := range values {
		row[i] = makeCell(value)
	}
	return row
}