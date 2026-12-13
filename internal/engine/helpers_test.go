package engine

import "fmt"

// makeRow builds a Row from plain Go values, for writing expected results
// in tests: ints become int64 cells and strings become string cells.
//
//	makeRow(2, "ba")  ->  Row{{Type: TypeI64, I64: 2}, {Type: TypeStr, Str: "ba"}}
func makeRow(values ...any) Row {
	row := make(Row, len(values))
	for i, value := range values {
		switch v := value.(type) {
		case int:
			row[i] = Cell{Type: TypeI64, I64: int64(v)}
		case int64:
			row[i] = Cell{Type: TypeI64, I64: v}
		case string:
			row[i] = Cell{Type: TypeStr, Str: []byte(v)}
		default:
			panic(fmt.Sprintf("makeRow: unsupported value type %T", value))
		}
	}
	return row
}