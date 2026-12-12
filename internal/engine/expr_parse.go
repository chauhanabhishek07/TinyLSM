package engine

import "fmt"

// parseAtom reads one operand: a column name or a constant value.
func (p *Parser) parseAtom() (Expr, error) {
	if name, ok := p.tryName(); ok {
		return name, nil
	}

	constant := &Cell{}
	if err := p.parseValue(constant); err != nil {
		return nil, fmt.Errorf("invalid operand: %w", err)
	}
	return constant, nil
}

// parseAdd reads operands joined by + and -. For now there is no operator
// priority and no other operator.
//
// Each new operator becomes the root of the tree built so far, so the
// operators are left-associative: "a - b - c" is "(a - b) - c".
func (p *Parser) parseAdd() (Expr, error) {
	tree, err := p.parseAtom()
	if err != nil {
		return nil, err
	}

	for {
		var op ExprOp
		switch {
		case p.tryPunctuation("+"):
			op = OP_ADD
		case p.tryPunctuation("-"):
			op = OP_SUB
		default:
			return tree, nil // no more operators
		}

		rightOperand, err := p.parseAtom()
		if err != nil {
			return nil, err
		}
		tree = &ExprBinOp{op: op, left: tree, right: rightOperand}
	}
}