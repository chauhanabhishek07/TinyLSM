package engine

import "slices"

// This file looks at a WHERE condition and works out which part of which
// index can contain matching rows, as a key range.
//
// The range is only an optimization: it has to include every matching
// row, but may include more. The rows inside it are still checked against
// the whole condition (see findRows), so a loose range never gives a wrong
// answer. A condition we cannot narrow simply gets the whole primary key.

// makeRange builds the key range to scan for a condition, using the index
// that the condition narrows the most. On a tie the lower index number
// wins, so the primary key is preferred.
func makeRange(schema *Schema, cond Expr) *RangeReq {
	var comparisons []keyComparison
	for _, part := range flattenAnd(cond) {
		if comparison, ok := matchKeyComparison(part); ok {
			comparisons = append(comparisons, comparison)
		}
	}

	var best *RangeReq
	bestScore := -1
	for indexNo := range schema.Indices {
		req, score := makeRangeByIndex(schema, indexNo, comparisons)
		if score > bestScore { // strictly better: a tie keeps the earlier index
			best, bestScore = req, score
		}
	}
	return best
}

// makeRangeByIndex builds the range for one index, and scores it by the
// number of key columns that the condition constrains.
//
// Entries are sorted by the columns of the index, so equalities on the
// leading columns pin down a prefix, and one range condition on the next
// column can narrow it further. For the index (a, b):
//
//	a = 1                  entries whose a is 1
//	a = 1 and b > 5        entries after (1, 5) among those
//	a > 1                  everything after the entries whose a is 1
//	(a, b) > (1, 5)        everything after the key (1, 5)
//
// Direction: a condition with a lower bound (>, >=), or with only
// equalities, scans upward. A condition with only an upper bound (<, <=)
// scans downward from that bound, so "a <= 5" returns the entries with the
// largest a first.
func makeRangeByIndex(schema *Schema, indexNo int, comparisons []keyComparison) (req *RangeReq, score int) {
	index := schema.Indices[indexNo]

	// Without bounds, scan the entries that share the equality prefix (or the
	// whole index if there is no prefix).
	prefix := equalityPrefix(schema, index, comparisons)
	req = &RangeReq{IndexNo: indexNo, StartCmp: OP_GE, Start: prefix, StopCmp: OP_LE, Stop: prefix}
	score = len(prefix)

	haveLowerBound, haveUpperBound := false, false
	for _, comparison := range comparisons {
		if comparison.op == OP_EQ {
			continue // already part of the prefix
		}
		bound, ok := keyBound(schema, index, comparison, prefix)
		if !ok {
			continue
		}

		switch comparison.op {
		case OP_GT, OP_GE:
			if !haveLowerBound {
				req.StartCmp, req.Start = comparison.op, bound
				haveLowerBound = true
				score++
			}
		case OP_LT, OP_LE:
			if !haveUpperBound {
				req.StopCmp, req.Stop = comparison.op, bound
				haveUpperBound = true
				score++
			}
		}
	}

	if haveUpperBound && !haveLowerBound {
		// Start at the upper bound and walk down to the start of the prefix
		// (or of the index).
		req = &RangeReq{
			IndexNo:  indexNo,
			StartCmp: req.StopCmp, Start: req.Stop,
			StopCmp: OP_GE, Stop: prefix,
		}
	}
	return req, score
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

// keyColumnOffset finds where the compared columns sit in the index. They
// must be consecutive columns of the index in index order, and each value
// must have the type of its column. The result is the position of the first
// column in the index (0 for the first column).
func keyColumnOffset(schema *Schema, index []int, comparison keyComparison) (int, bool) {
	offset := slices.IndexFunc(index, func(colIndex int) bool {
		return schema.Cols[colIndex].Name == comparison.columns[0]
	})
	if offset < 0 || offset+len(comparison.columns) > len(index) {
		return 0, false
	}

	for i, name := range comparison.columns {
		column := schema.Cols[index[offset+i]]
		if column.Name != name || column.Type != comparison.values[i].Type {
			return 0, false
		}
	}
	return offset, true
}

// equalityPrefix collects the values that the condition fixes for the
// leading columns of the index, with no gaps: for the index (a, b, c),
// "a = 1 and c = 3" fixes only a.
func equalityPrefix(schema *Schema, index []int, comparisons []keyComparison) []Cell {
	fixedValues := map[int]Cell{} // position in the index -> required value
	for _, comparison := range comparisons {
		if comparison.op != OP_EQ {
			continue
		}
		offset, ok := keyColumnOffset(schema, index, comparison)
		if !ok {
			continue
		}
		for i, value := range comparison.values {
			fixedValues[offset+i] = value
		}
	}

	var prefix []Cell
	for position := 0; position < len(index); position++ {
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
// the first column of the index (like a tuple), or when it continues right
// after the equality prefix ("a = 1 and b > 5" gives the bound [1, 5]).
func keyBound(schema *Schema, index []int, comparison keyComparison, prefix []Cell) ([]Cell, bool) {
	offset, ok := keyColumnOffset(schema, index, comparison)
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