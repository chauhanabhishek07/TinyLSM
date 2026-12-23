package engine

import (
	"errors"
	"fmt"
)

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