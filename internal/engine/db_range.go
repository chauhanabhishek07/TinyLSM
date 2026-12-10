package engine

import (
	"errors"
	"fmt"
)

// ExprOp is a comparison operator
type ExprOp uint8

const (
	OP_LE ExprOp = 12 // <=
	OP_GE ExprOp = 13 // >=
	OP_LT ExprOp = 14 // <
	OP_GT ExprOp = 15 // >
)

func (op ExprOp) isComparison() bool {
	switch op {
	case OP_LE, OP_GE, OP_LT, OP_GT:
		return true
	}
	return false
}

// RangeReq describes a range over the primary key. Start and Stop can be
// full primary keys or just a prefix of one, and need not be the same length.
//
// The comparison of the start decides the direction: >= and > walk upward,
// <= and < walk downward. The comparison of the stop must point the other
// way. For example, "1 <= a and a < 5" is:
//
//	RangeReq{StartCmp: OP_GE, Start: {1}, StopCmp: OP_LT, Stop: {5}}
//
// An empty Stop means "to the end of the table".
type RangeReq struct {
	StartCmp ExprOp // <= >= < >
	StopCmp  ExprOp
	Start    []Cell
	Stop     []Cell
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
	if !req.StartCmp.isComparison() || !req.StopCmp.isComparison() {
		return errors.New("range uses an unknown comparison operator")
	}
	if isDescending(req.StartCmp) == isDescending(req.StopCmp) {
		return errors.New("range start and stop must point in opposite directions (for example >= with <=)")
	}
	if err := validateKeyCells(schema, req.Start); err != nil {
		return fmt.Errorf("range start: %w", err)
	}
	if err := validateKeyCells(schema, req.Stop); err != nil {
		return fmt.Errorf("range stop: %w", err)
	}
	return nil
}

// Range returns an iterator over the rows inside the range, in the
// direction given by req.StartCmp.
func (db *DB) Range(schema *Schema, req *RangeReq) (*RowIterator, error) {
	if err := validateRangeReq(schema, req); err != nil {
		return nil, err
	}

	startKey := EncodeKeyPrefix(schema, req.Start, padsWithPlusInfinity(req.StartCmp))
	stopKey := EncodeKeyPrefix(schema, req.Stop, padsWithPlusInfinity(req.StopCmp))
	descending := isDescending(req.StartCmp)

	kvIter, err := db.KV.Range(startKey, stopKey, descending)
	if err != nil {
		return nil, err
	}
	return newRowIterator(schema, kvIter)
}

// Seek returns an iterator over the rows from the first one whose primary
// key is >= the primary key in row, up to the end of the table. Only the
// primary key cells of row are used.
func (db *DB) Seek(schema *Schema, row Row) (*RowIterator, error) {
	if len(row) != len(schema.Cols) {
		return nil, fmt.Errorf("row has %d cells but table %q has %d columns",
			len(row), schema.Table, len(schema.Cols))
	}

	startCells := make([]Cell, len(schema.PKey))
	for i, colIndex := range schema.PKey {
		startCells[i] = row[colIndex]
	}

	return db.Range(schema, &RangeReq{
		StartCmp: OP_GE,
		StopCmp:  OP_LE, // no Stop cells: +infinity, the end of the table
		Start:    startCells,
	})
}