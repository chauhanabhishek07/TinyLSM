package engine

import "errors"

// matchAllEq recognizes a condition made only of "column = constant" parts
// joined by AND, such as  a = 1 and b = 'x'. It appends the (column,
// constant) pairs to out in the order they appear. For any other
// condition it reports false.
func matchAllEq(cond Expr, out []NamedCell) ([]NamedCell, bool) {
	node, ok := cond.(*ExprBinOp)
	if !ok {
		return nil, false
	}

	switch node.op {
	case OP_AND:
		out, ok = matchAllEq(node.left, out)
		if !ok {
			return nil, false
		}
		return matchAllEq(node.right, out)

	case OP_EQ:
		column, isColumn := node.left.(string)
		value, isConstant := node.right.(*Cell)
		if !isColumn || !isConstant {
			return nil, false
		}
		return append(out, NamedCell{column: column, value: *value}), true

	default:
		return nil, false
	}
}

// matchPKey turns a condition of the form "pkey_col = value and ..." into
// a row whose primary key cells are filled in.
func matchPKey(schema *Schema, cond Expr) (Row, error) {
	conditions, ok := matchAllEq(cond, nil)
	if !ok {
		return nil, errors.New("unsupported WHERE: only 'column = value' joined by AND is supported for now")
	}
	return buildPrimaryKeyRow(schema, conditions)
}