package engine

import (
	"errors"
	"fmt"
)

// The expression parser has one function per priority level. A level
// reads its own operators and asks the next, higher level for its
// operands, so higher-priority operators end up deeper in the tree.
//
//	priority  function    operators
//	lowest    parseOr     or
//	          parseAnd    and
//	          parseNot    not              (prefix)
//	          parseCmp    = <> != < <= > >=
//	          parseAdd    + -
//	          parseMul    * /
//	          parseNeg    -                (prefix)
//	highest   parseAtom   column, constant, ( expression )

// binaryOperator pairs the SQL text of an operator with its ExprOp.
type binaryOperator struct {
	text string
	op   ExprOp
}

// The operators of each level. Inside a list, an operator that begins with
// another one ("<=" and "<>" begin with "<") must come first.
var (
	orOperators  = []binaryOperator{{"OR", OP_OR}}
	andOperators = []binaryOperator{{"AND", OP_AND}}
	cmpOperators = []binaryOperator{
		{"=", OP_EQ}, {"!=", OP_NE}, {"<>", OP_NE},
		{"<=", OP_LE}, {">=", OP_GE}, {"<", OP_LT}, {">", OP_GT},
	}
	addOperators = []binaryOperator{{"+", OP_ADD}, {"-", OP_SUB}}
	mulOperators = []binaryOperator{{"*", OP_MUL}, {"/", OP_DIV}}
)

// parseExpr reads a complete expression. It is the entry point.
func (p *Parser) parseExpr() (Expr, error) { return p.parseOr() }

func (p *Parser) parseOr() (Expr, error)  { return p.parseBinop(orOperators, p.parseAnd) }
func (p *Parser) parseAnd() (Expr, error) { return p.parseBinop(andOperators, p.parseNot) }
func (p *Parser) parseCmp() (Expr, error) { return p.parseBinop(cmpOperators, p.parseAdd) }
func (p *Parser) parseAdd() (Expr, error) { return p.parseBinop(addOperators, p.parseMul) }
func (p *Parser) parseMul() (Expr, error) { return p.parseBinop(mulOperators, p.parseNeg) }

// parseBinop is the loop shared by all binary levels. It reads an operand
// from the next level, then, as long as one of operators follows, reads
// another operand and makes a node with the tree so far as its left child.
// So operators of one level group to the left: "a - b - c" is "(a - b) - c".
func (p *Parser) parseBinop(operators []binaryOperator, parseOperand func() (Expr, error)) (Expr, error) {
	tree, err := parseOperand()
	if err != nil {
		return nil, err
	}

	for {
		op, found := p.tryBinaryOperator(operators)
		if !found {
			return tree, nil
		}

		rightOperand, err := parseOperand()
		if err != nil {
			return nil, err
		}
		tree = &ExprBinOp{op: op, left: tree, right: rightOperand}
	}
}

// tryBinaryOperator consumes the first of operators that comes next.
func (p *Parser) tryBinaryOperator(operators []binaryOperator) (ExprOp, bool) {
	for _, operator := range operators {
		if p.tryOperatorText(operator.text) {
			return operator.op, true
		}
	}
	return 0, false
}

// tryOperatorText matches an operator written as a word (OR, AND) as a
// keyword, and an operator written as symbols as punctuation.
func (p *Parser) tryOperatorText(text string) bool {
	if isLetter(text[0]) {
		return p.tryKeyword(text)
	}
	return p.tryPunctuation(text)
}

// parseNot reads "not <expr>" or falls through to the comparison level.
// The operand is parsed at the same level, so "not not a" works.
func (p *Parser) parseNot() (Expr, error) {
	if !p.tryKeyword("NOT") {
		return p.parseCmp()
	}

	kid, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	return &ExprUnOp{op: OP_NOT, kid: kid}, nil
}

// parseNeg reads "-<expr>" or falls through to the atom level. A minus
// directly in front of a digit is part of the number ("-3" is the constant
// -3), which also makes the smallest int64 parseable.
func (p *Parser) parseNeg() (Expr, error) {
	if p.nextIsNegativeNumber() {
		return p.parseAtom()
	}
	if !p.tryPunctuation("-") {
		return p.parseAtom()
	}

	kid, err := p.parseNeg()
	if err != nil {
		return nil, err
	}
	return &ExprUnOp{op: OP_NEG, kid: kid}, nil
}

// nextIsNegativeNumber reports whether a minus sign followed directly by a
// digit comes next.
func (p *Parser) nextIsNegativeNumber() bool {
	p.skipSpaces()
	return p.pos+1 < len(p.input) && p.input[p.pos] == '-' && isDigit(p.input[p.pos+1])
}

// parseAtom reads the highest-priority things: a parenthesized expression
// or tuple, a column name, or a constant value.
func (p *Parser) parseAtom() (Expr, error) {
	if p.peekPunctuation("(") {
		return p.parseTuple()
	}

	if name, ok := p.tryName(); ok {
		return name, nil
	}

	constant := &Cell{}
	if err := p.parseValue(constant); err != nil {
		return nil, fmt.Errorf("invalid operand: %w", err)
	}
	return constant, nil
}

// parseTuple reads "( expression {, expression} )". With a single
// expression the parentheses only group, and the expression itself is
// returned. With several it is a tuple. Each element starts over from the
// lowest priority.
func (p *Parser) parseTuple() (Expr, error) {
	if !p.tryPunctuation("(") {
		return nil, errors.New("expected '('")
	}

	var kids []Expr
	for {
		kid, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		kids = append(kids, kid)

		if !p.tryPunctuation(",") {
			break
		}
	}
	if !p.tryPunctuation(")") {
		return nil, errors.New("expected ',' or ')' inside parentheses")
	}

	if len(kids) == 1 {
		return kids[0], nil
	}
	return &ExprTuple{kids: kids}, nil
}
