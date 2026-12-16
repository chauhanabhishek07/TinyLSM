package engine

import "slices"

// makeRange builds the key range to scan for a condition.
//
// Rows are sorted by primary key, so equalities on the leading key columns
// pin down a prefix, and one range condition on the next key column can
// narrow it further:
//
//	a = 1                  rows whose a is 1
//	a = 1 and b > 5        rows after (1, 5) among those
//	a > 1                  everything after the rows whose a is 1
//	(a, b) > (1, 5)        everything after the key (1, 5)
//
// Direction: a condition with a lower bound (>, >=), or with only
// equalities, scans upward. A condition with only an upper bound (<, <=)
// scans downward from that bound, so "a <= 5" returns the rows with the
// largest a first.
func makeRange(schema *Schema, cond Expr) *RangeReq {
	var comparisons []keyComparison
	for _, part := range flattenAnd(cond) {
		if comparison, ok := matchKeyComparison(part); ok {
			comparisons = append(comparisons, comparison)
		}
	}

	// Without bounds, scan the rows that share the equality prefix (or the
	// whole table if there is no prefix).
	prefix := equalityPrefix(schema, comparisons)
	req := &RangeReq{StartCmp: OP_GE, Start: prefix, StopCmp: OP_LE, Stop: prefix}

	haveLowerBound, haveUpperBound := false, false
	for _, comparison := range comparisons {
		if comparison.op == OP_EQ {
			continue // already part of the prefix
		}
		bound, ok := keyBound(schema, comparison, prefix)
		if !ok {
			continue
		}

		switch comparison.op {
		case OP_GT, OP_GE:
			if !haveLowerBound {
				req.StartCmp, req.Start = comparison.op, bound
				haveLowerBound = true
			}
		case OP_LT, OP_LE:
			if !haveUpperBound {
				req.StopCmp, req.Stop = comparison.op, bound
				haveUpperBound = true
			}
		}
	}

	if haveUpperBound && !haveLowerBound {
		// Start at the upper bound and walk down to the start of the prefix
		// (or of the table).
		return &RangeReq{
			StartCmp: req.StopCmp, Start: req.Stop,
			StopCmp: OP_GE, Stop: prefix,
		}
	}
	return req
}

// flattenAnd lists the parts of a condition joined by AND:
// "a and (b and c)" gives a, b, c. Any other condition is a single part.
func flattenAnd(cond Expr) []Expr {
	node, ok := cond.(*ExprBinOp)
	if ok && node.op == OP_AND {
		return append(flattenAnd(node.left), flattenAnd(node.right)...)
	}
	return []Expr{cond}
}

// keyComparison is a part of a condition that compares columns with
// constants: "a > 5", "5 < a" or "(a, b) > (1, 2)". Columns and values are
// listed in the same order, and a single column is a list of one.
type keyComparison struct {
	columns []string
	op      ExprOp // OP_EQ, OP_LT, OP_LE, OP_GT or OP_GE
	values  []Cell
}

// matchKeyComparison recognizes a comparison of columns with constants,
// whichever side the columns are on. "5 < a" is turned around into "a > 5".
func matchKeyComparison(part Expr) (keyComparison, bool) {
	node, ok := part.(*ExprBinOp)
	if !ok || !isKeyComparisonOp(node.op) {
		return keyComparison{}, false
	}

	if columns, values, ok := splitColumnsAndConstants(node.left, node.right); ok {
		return keyComparison{columns: columns, op: node.op, values: values}, true
	}
	if columns, values, ok := splitColumnsAndConstants(node.right, node.left); ok {
		return keyComparison{columns: columns, op: flipComparison(node.op), values: values}, true
	}
	return keyComparison{}, false
}

func isKeyComparisonOp(op ExprOp) bool {
	switch op {
	case OP_EQ, OP_LT, OP_LE, OP_GT, OP_GE:
		return true
	}
	return false
}

// flipComparison returns the operator that means the same with its two
// sides swapped: "5 < a" is "a > 5".
func flipComparison(op ExprOp) ExprOp {
	switch op {
	case OP_LT:
		return OP_GT
	case OP_LE:
		return OP_GE
	case OP_GT:
		return OP_LT
	case OP_GE:
		return OP_LE
	default:
		return op // OP_EQ reads the same both ways
	}
}

// splitColumnsAndConstants checks that columnSide is a column name (or a
// tuple of column names) and constantSide is a constant (or a tuple of
// constants of the same length), and returns the two lists.
func splitColumnsAndConstants(columnSide, constantSide Expr) (columns []string, values []Cell, ok bool) {
	switch columnNode := columnSide.(type) {
	case string:
		constant, isConstant := constantSide.(*Cell)
		if !isConstant {
			return nil, nil, false
		}
		return []string{columnNode}, []Cell{*constant}, true

	case *ExprTuple:
		constantTuple, isTuple := constantSide.(*ExprTuple)
		if !isTuple || len(constantTuple.kids) != len(columnNode.kids) {
			return nil, nil, false
		}
		for i := range columnNode.kids {
			name, isName := columnNode.kids[i].(string)
			constant, isConstant := constantTuple.kids[i].(*Cell)
			if !isName || !isConstant {
				return nil, nil, false
			}
			columns = append(columns, name)
			values = append(values, *constant)
		}
		return columns, values, true
	}
	return nil, nil, false
}

// keyColumnOffset finds where the compared columns sit in the primary key.
// They must be consecutive key columns in key order, and each value must
// have the type of its column. The result is the position of the first
// column in the key (0 for the first key column).
func keyColumnOffset(schema *Schema, comparison keyComparison) (int, bool) {
	offset := slices.IndexFunc(schema.PKey, func(colIndex int) bool {
		return schema.Cols[colIndex].Name == comparison.columns[0]
	})
	if offset < 0 || offset+len(comparison.columns) > len(schema.PKey) {
		return 0, false
	}

	for i, name := range comparison.columns {
		column := schema.Cols[schema.PKey[offset+i]]
		if column.Name != name || column.Type != comparison.values[i].Type {
			return 0, false
		}
	}
	return offset, true
}

// equalityPrefix collects the values that the condition fixes for the
// leading primary key columns, with no gaps: for the key (a, b, c),
// "a = 1 and c = 3" fixes only a.
func equalityPrefix(schema *Schema, comparisons []keyComparison) []Cell {
	fixedValues := map[int]Cell{} // position in the key -> required value
	for _, comparison := range comparisons {
		if comparison.op != OP_EQ {
			continue
		}
		offset, ok := keyColumnOffset(schema, comparison)
		if !ok {
			continue
		}
		for i, value := range comparison.values {
			fixedValues[offset+i] = value
		}
	}

	var prefix []Cell
	for position := 0; position < len(schema.PKey); position++ {
		value, ok := fixedValues[position]
		if !ok {
			break
		}
		prefix = append(prefix, value)
	}
	return prefix
}

// keyBound returns the key prefix that a >, >=, < or <= comparison ends at,
// if the comparison can limit the range. That is the case when it starts at
// the first key column (like a tuple), or when it continues right after the
// equality prefix ("a = 1 and b > 5" gives the bound [1, 5]).
func keyBound(schema *Schema, comparison keyComparison, prefix []Cell) ([]Cell, bool) {
	offset, ok := keyColumnOffset(schema, comparison)
	switch {
	case !ok:
		return nil, false
	case offset == 0:
		return comparison.values, true
	case offset == len(prefix):
		return append(slices.Clone(prefix), comparison.values...), true
	default:
		return nil, false
	}
}
