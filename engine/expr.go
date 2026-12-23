package engine

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ExprOp identifies an operator in an expression. The numbers are
// arbitrary; only the names matter.
type ExprOp uint8

// ExprTuple is a parenthesized list of expressions, such as "(a, b)". It
// can only be used on both sides of a comparison, as in "(a, b) > (1, 2)",
// which compares the two lists element by element.
type ExprTuple struct {
	kids []Expr
}

const (
	OP_ADD ExprOp = 1  // +
	OP_SUB ExprOp = 2  // -
	OP_MUL ExprOp = 3  // *
	OP_DIV ExprOp = 4  // /
	OP_EQ  ExprOp = 5  // =
	OP_NE  ExprOp = 6  // <> or !=
	OP_AND ExprOp = 10 // and
	OP_OR  ExprOp = 11 // or
	OP_LE  ExprOp = 12 // <=
	OP_GE  ExprOp = 13 // >=
	OP_LT  ExprOp = 14 // <
	OP_GT  ExprOp = 15 // >
	OP_NOT ExprOp = 20 // not (one operand)
	OP_NEG ExprOp = 21 // - (one operand)
)

// String returns the operator as written in SQL, for error messages.
func (op ExprOp) String() string {
	switch op {
	case OP_ADD:
		return "+"
	case OP_SUB:
		return "-"
	case OP_MUL:
		return "*"
	case OP_DIV:
		return "/"
	case OP_EQ:
		return "="
	case OP_NE:
		return "<>"
	case OP_AND:
		return "and"
	case OP_OR:
		return "or"
	case OP_LE:
		return "<="
	case OP_GE:
		return ">="
	case OP_LT:
		return "<"
	case OP_GT:
		return ">"
	case OP_NOT:
		return "not"
	case OP_NEG:
		return "-"
	default:
		return fmt.Sprintf("operator#%d", uint8(op))
	}
}

// isOrderingComparison reports whether op is one of <=, >=, <, >, the
// comparisons a range query can start or stop at.
func (op ExprOp) isOrderingComparison() bool {
	switch op {
	case OP_LE, OP_GE, OP_LT, OP_GT:
		return true
	}
	return false
}

// Expr is an expression tree. It is one of:
//
//	string       a column name
//	*Cell        a constant value
//	*ExprUnOp    an operator applied to one sub-expression
//	*ExprBinOp   an operator applied to two sub-expressions
type Expr = any

// ExprUnOp applies an operator to one operand: "not a" or "-a".
type ExprUnOp struct {
	op  ExprOp
	kid Expr
}

// ExprBinOp applies an operator to a left and a right operand, each of
// which is itself an Expr. For example, "a + b - 3" is:
//
//	&ExprBinOp{op: OP_SUB,
//	    left:  &ExprBinOp{op: OP_ADD, left: "a", right: "b"},
//	    right: &Cell{Type: TypeI64, I64: 3}}
type ExprBinOp struct {
	op    ExprOp
	left  Expr
	right Expr
}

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

// There is no boolean type. Comparisons and logic produce int64 values:
// 1 for true and 0 for false. When a value is used as a condition, 0 is
// false and anything else is true.

// evalExpr computes the value of an expression for one row. It evaluates
// the sub-expressions first and then applies the operator, so it works
// from the leaves of the tree up to the root. The result is always a new
// cell, never a pointer into the row or the expression.
func evalExpr(schema *Schema, row Row, expr Expr) (*Cell, error) {
	switch node := expr.(type) {
	case string:
		return evalColumn(schema, row, node)

	case *Cell:
		constant := *node
		return &constant, nil

	case *ExprUnOp:
		operand, err := evalExpr(schema, row, node.kid)
		if err != nil {
			return nil, err
		}
		return evalUnOp(node.op, operand)

	case *ExprTuple:
		return nil, errors.New("a tuple can only be used on both sides of a comparison, as in (a, b) > (1, 2)")

	case *ExprBinOp:
		_, leftIsTuple := node.left.(*ExprTuple)
		_, rightIsTuple := node.right.(*ExprTuple)
		if leftIsTuple || rightIsTuple {
			return evalTupleComparison(schema, row, node)
		}
		left, err := evalExpr(schema, row, node.left)
		if err != nil {
			return nil, err
		}
		right, err := evalExpr(schema, row, node.right)
		if err != nil {
			return nil, err
		}
		return evalBinOp(node.op, left, right)

	default:
		return nil, fmt.Errorf("cannot evaluate an expression of type %T", expr)
	}
}

// evalColumn returns a copy of the cell of the named column.
func evalColumn(schema *Schema, row Row, name string) (*Cell, error) {
	colIndex := slices.IndexFunc(schema.Cols, func(column Column) bool {
		return column.Name == name
	})
	if colIndex < 0 {
		return nil, fmt.Errorf("unknown column %q", name)
	}

	hasValue := colIndex < len(row) && row[colIndex].Type == schema.Cols[colIndex].Type
	if !hasValue {
		return nil, fmt.Errorf("column %q has no value in this row", name)
	}

	cell := row[colIndex]
	return &cell, nil
}

// evalUnOp applies "-" or "not" to an already-computed operand.
func evalUnOp(op ExprOp, operand *Cell) (*Cell, error) {
	if operand.Type != TypeI64 {
		return nil, fmt.Errorf("operator %s needs an int64 operand", op)
	}

	switch op {
	case OP_NEG:
		return newI64Cell(-operand.I64), nil
	case OP_NOT:
		return newBoolCell(operand.I64 == 0), nil
	default:
		return nil, fmt.Errorf("operator %s is not a one-operand operator", op)
	}
}

// evalBinOp applies an operator to two already-computed operands, which
// must have the same type.
func evalBinOp(op ExprOp, left, right *Cell) (*Cell, error) {
	if left.Type != right.Type {
		return nil, fmt.Errorf("operator %s needs two operands of the same type", op)
	}

	switch op {
	case OP_ADD, OP_SUB, OP_MUL, OP_DIV:
		return evalArithmetic(op, left, right)
	case OP_EQ, OP_NE, OP_LT, OP_LE, OP_GT, OP_GE:
		return evalComparison(op, left, right)
	case OP_AND, OP_OR:
		return evalLogic(op, left, right)
	default:
		return nil, fmt.Errorf("operator %s is not a two-operand operator", op)
	}
}

func evalArithmetic(op ExprOp, left, right *Cell) (*Cell, error) {
	switch left.Type {
	case TypeI64:
		return evalIntArithmetic(op, left.I64, right.I64)
	case TypeStr:
		return evalStrArithmetic(op, left.Str, right.Str)
	default:
		return nil, fmt.Errorf("operands have unknown type %d", left.Type)
	}
}

func evalIntArithmetic(op ExprOp, left, right int64) (*Cell, error) {
	switch op {
	case OP_ADD:
		return newI64Cell(left + right), nil
	case OP_SUB:
		return newI64Cell(left - right), nil
	case OP_MUL:
		return newI64Cell(left * right), nil
	case OP_DIV:
		if right == 0 {
			return nil, errors.New("division by zero")
		}
		return newI64Cell(left / right), nil
	default:
		return nil, fmt.Errorf("operator %s is not arithmetic", op)
	}
}

// evalStrArithmetic supports only +, which joins two strings.
func evalStrArithmetic(op ExprOp, left, right []byte) (*Cell, error) {
	if op != OP_ADD {
		return nil, fmt.Errorf("operator %s is not supported on strings (only + joins them)", op)
	}
	joined := append(slices.Clone(left), right...)
	return &Cell{Type: TypeStr, Str: joined}, nil
}

// evalComparison compares two cells and returns 1 or 0.
func evalComparison(op ExprOp, left, right *Cell) (*Cell, error) {
	order, err := compareCells(left, right)
	if err != nil {
		return nil, err
	}
	holds, err := orderSatisfies(op, order)
	if err != nil {
		return nil, err
	}
	return newBoolCell(holds), nil
}

// compareCells compares two integers numerically or two strings byte by
// byte. The result is negative if left < right, zero if they are equal and
// positive if left > right.
func compareCells(left, right *Cell) (int, error) {
	if left.Type != right.Type {
		return 0, fmt.Errorf("cannot compare a %s with a %s", left.Type, right.Type)
	}

	switch left.Type {
	case TypeI64:
		return cmp.Compare(left.I64, right.I64), nil
	case TypeStr:
		return bytes.Compare(left.Str, right.Str), nil
	default:
		return 0, fmt.Errorf("cannot compare values of unknown type %d", left.Type)
	}
}

// orderSatisfies reports whether a comparison operator holds, given how
// the left side compares to the right side (see compareCells).
func orderSatisfies(op ExprOp, order int) (bool, error) {
	switch op {
	case OP_EQ:
		return order == 0, nil
	case OP_NE:
		return order != 0, nil
	case OP_LT:
		return order < 0, nil
	case OP_LE:
		return order <= 0, nil
	case OP_GT:
		return order > 0, nil
	case OP_GE:
		return order >= 0, nil
	default:
		return false, fmt.Errorf("operator %s is not a comparison", op)
	}
}

// evalTupleComparison compares two tuples element by element, like tuples
// in Python: the first pair that differs decides. "(a, b) > (1, 2)" is
// true when a > 1, or when a = 1 and b > 2.
func evalTupleComparison(schema *Schema, row Row, node *ExprBinOp) (*Cell, error) {
	left, leftIsTuple := node.left.(*ExprTuple)
	right, rightIsTuple := node.right.(*ExprTuple)
	if !leftIsTuple || !rightIsTuple {
		return nil, errors.New("a tuple can only be compared with another tuple")
	}
	if len(left.kids) != len(right.kids) {
		return nil, errors.New("tuples of different lengths cannot be compared")
	}

	order := 0
	for i := range left.kids {
		leftCell, err := evalExpr(schema, row, left.kids[i])
		if err != nil {
			return nil, err
		}
		rightCell, err := evalExpr(schema, row, right.kids[i])
		if err != nil {
			return nil, err
		}

		pairOrder, err := compareCells(leftCell, rightCell)
		if err != nil {
			return nil, err
		}
		if pairOrder != 0 {
			order = pairOrder
			break
		}
	}

	holds, err := orderSatisfies(node.op, order)
	if err != nil {
		return nil, err
	}
	return newBoolCell(holds), nil
}

// evalLogic applies "and" / "or" to two int64 operands, where 0 is false
// and anything else is true.
func evalLogic(op ExprOp, left, right *Cell) (*Cell, error) {
	if left.Type != TypeI64 {
		return nil, fmt.Errorf("operator %s needs int64 operands (0 is false, anything else is true)", op)
	}

	leftIsTrue, rightIsTrue := left.I64 != 0, right.I64 != 0
	if op == OP_AND {
		return newBoolCell(leftIsTrue && rightIsTrue), nil
	}
	return newBoolCell(leftIsTrue || rightIsTrue), nil
}

func newI64Cell(value int64) *Cell {
	return &Cell{Type: TypeI64, I64: value}
}

func newBoolCell(value bool) *Cell {
	if value {
		return newI64Cell(1)
	}
	return newI64Cell(0)
}

// Priority levels, lowest first. They match the parser functions and decide
// where parentheses are needed when an expression is written as text.
const (
	priorityOr = iota + 1
	priorityAnd
	priorityNot
	priorityCmp
	priorityAdd
	priorityMul
	priorityNeg
)

func binaryPriority(op ExprOp) int {
	switch op {
	case OP_OR:
		return priorityOr
	case OP_AND:
		return priorityAnd
	case OP_EQ, OP_NE, OP_LT, OP_LE, OP_GT, OP_GE:
		return priorityCmp
	case OP_ADD, OP_SUB:
		return priorityAdd
	case OP_MUL, OP_DIV:
		return priorityMul
	default:
		panic(fmt.Sprintf("operator %s is not a two-operand operator", op))
	}
}

// exprString writes an expression back as SQL text, adding parentheses only
// where the shape of the tree needs them. It is used for result headers.
func exprString(expr Expr) string {
	return formatExpr(expr, 0)
}

// columnHeaders returns the header of each result column of a SELECT.
func columnHeaders(exprs []Expr) []string {
	headers := make([]string, len(exprs))
	for i, expr := range exprs {
		headers[i] = exprString(expr)
	}
	return headers
}

// formatExpr writes expr. minPriority is the lowest priority that may
// appear here without parentheses.
func formatExpr(expr Expr, minPriority int) string {
	switch node := expr.(type) {
	case string:
		return node

	case *Cell:
		return formatConstant(node)

	case *ExprUnOp:
		priority, text := priorityNot, "not "
		if node.op == OP_NEG {
			priority, text = priorityNeg, "-"
		}

		kidText := formatExpr(node.kid, priority)
		if node.op == OP_NEG && strings.HasPrefix(kidText, "-") {
			kidText = " " + kidText // write "- -3", not "--3"
		}
		return parenthesizeIf(priority < minPriority, text+kidText)

	case *ExprBinOp:
		priority := binaryPriority(node.op)
		// Operators of one level group to the left, so only a right operand
		// of the same priority needs parentheses.
		text := formatExpr(node.left, priority) + " " + node.op.String() + " " + formatExpr(node.right, priority+1)
		return parenthesizeIf(priority < minPriority, text)
	case *ExprTuple:
		parts := make([]string, len(node.kids))
		for i, kid := range node.kids {
			parts[i] = formatExpr(kid, 0)
		}
		return "(" + strings.Join(parts, ", ") + ")"
	default:
		return fmt.Sprintf("<%T>", expr)
	}
}

func parenthesizeIf(needed bool, text string) string {
	if needed {
		return "(" + text + ")"
	}
	return text
}

// formatConstant writes a constant the way the parser reads it.
func formatConstant(cell *Cell) string {
	if cell.Type == TypeI64 {
		return strconv.FormatInt(cell.I64, 10)
	}
	escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(string(cell.Str))
	return "'" + escaped + "'"
}
