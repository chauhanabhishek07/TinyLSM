package engine

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Parser reads SQL text from left to right. It works like a cursor: every
// method starts reading at pos and, when it succeeds, moves pos past the
// text it consumed.
type Parser struct {
	input string // the SQL text being parsed
	pos   int    // index of the next unread byte of input
}

func NewParser(sql string) Parser {
	return Parser{input: sql, pos: 0}
}

// ---- character classes ----

func isSpace(ch byte) bool {
	switch ch {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

func isLetter(ch byte) bool {
	return ('a' <= ch && ch <= 'z') || ('A' <= ch && ch <= 'Z')
}

func isDigit(ch byte) bool {
	return '0' <= ch && ch <= '9'
}

// A name starts with a letter or underscore ...
func isNameStart(ch byte) bool {
	return isLetter(ch) || ch == '_'
}

// ... and continues with letters, digits or underscores.
func isNameContinue(ch byte) bool {
	return isNameStart(ch) || isDigit(ch)
}

// isSeparator reports whether ch ends a word: an ASCII character that
// cannot be part of a name. Bytes of 128 or more belong to non-ASCII
// UTF-8 characters and are not separators.
func isSeparator(ch byte) bool {
	const firstNonASCIIByte = 128
	return ch < firstNonASCIIByte && !isNameContinue(ch)
}

// ---- moving the cursor ----

func (p *Parser) skipSpaces() {
	for p.pos < len(p.input) && isSpace(p.input[p.pos]) {
		p.pos++
	}
}

// isEnd reports whether only spaces are left in the input.
func (p *Parser) isEnd() bool {
	p.skipSpaces()
	return p.pos >= len(p.input)
}

// ---- names and keywords ----

// tryKeyword consumes the given keywords one after another, ignoring
// case, for example tryKeyword("CREATE", "TABLE"). It is all-or-nothing:
// if any keyword is missing, nothing is consumed.
func (p *Parser) tryKeyword(keywords ...string) bool {
	startPos := p.pos
	for _, keyword := range keywords {
		if !p.tryWord(keyword) {
			p.pos = startPos
			return false
		}
	}
	return true
}

// tryWord consumes one keyword if it comes next. It must be a whole
// word: "sel" does not match the start of "select".
func (p *Parser) tryWord(word string) bool {
	p.skipSpaces()

	wordEnd := p.pos + len(word)
	if wordEnd > len(p.input) {
		return false
	}
	if !strings.EqualFold(p.input[p.pos:wordEnd], word) {
		return false
	}

	isStartOfLongerWord := wordEnd < len(p.input) && !isSeparator(p.input[wordEnd])
	if isStartOfLongerWord {
		return false
	}

	p.pos = wordEnd
	return true
}

// peekPunctuation reports whether symbol comes next, without consuming it.
func (p *Parser) peekPunctuation(symbol string) bool {
	p.skipSpaces()
	return strings.HasPrefix(p.input[p.pos:], symbol)
}

// tryPunctuation consumes a symbol such as "," or ";" if it comes next.
// Unlike keywords, symbols need no whole-word check.
func (p *Parser) tryPunctuation(symbol string) bool {
	if !p.peekPunctuation(symbol) {
		return false
	}
	p.pos += len(symbol)
	return true
}

// tryName consumes a table or column name if one comes next. On failure
// nothing is consumed (leading spaces may be skipped).
func (p *Parser) tryName() (name string, ok bool) {
	p.skipSpaces()

	if p.pos >= len(p.input) || !isNameStart(p.input[p.pos]) {
		return "", false
	}

	nameEnd := p.pos + 1
	for nameEnd < len(p.input) && isNameContinue(p.input[nameEnd]) {
		nameEnd++
	}

	name = p.input[p.pos:nameEnd]
	p.pos = nameEnd
	return name, true
}

// ---- values ----

// parseValue parses an integer or a quoted string into out. The first
// character decides which one to expect.
func (p *Parser) parseValue(out *Cell) error {
	p.skipSpaces()
	if p.pos >= len(p.input) {
		return errors.New("expected a value but reached the end of the input")
	}

	firstChar := p.input[p.pos]
	switch {
	case firstChar == '"' || firstChar == '\'':
		return p.parseString(out)
	case isDigit(firstChar) || firstChar == '-' || firstChar == '+':
		return p.parseInt(out)
	default:
		return fmt.Errorf("expected a value at position %d, found %q", p.pos, firstChar)
	}
}

// parseInt parses an optional sign followed by digits. p.pos must point
// at the first character of the number. out and p.pos change only on success.
func (p *Parser) parseInt(out *Cell) error {
	numberEnd := p.pos
	if p.input[numberEnd] == '-' || p.input[numberEnd] == '+' {
		numberEnd++
	}
	for numberEnd < len(p.input) && isDigit(p.input[numberEnd]) {
		numberEnd++
	}

	text := p.input[p.pos:numberEnd]
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid integer %q: %w", text, err)
	}

	out.Type = TypeI64
	out.I64 = number
	p.pos = numberEnd
	return nil
}

// isEscapableInString reports whether ch may follow a backslash in a string.
func isEscapableInString(ch byte) bool {
	return ch == '\'' || ch == '"' || ch == '\\'
}

// parseString parses a string in single or double quotes. Inside it, a
// backslash must be followed by a quote or another backslash, and stands
// for that character. p.pos must point at the opening quote. out and
// p.pos change only on success.
func (p *Parser) parseString(out *Cell) error {
	openingQuote := p.input[p.pos]
	var content []byte

	cur := p.pos + 1
	for cur < len(p.input) {
		ch := p.input[cur]

		switch {
		case ch == openingQuote:
			out.Type = TypeStr
			out.Str = content
			p.pos = cur + 1
			return nil

		case ch == '\\':
			cur++ // move to the escaped character
			if cur >= len(p.input) || !isEscapableInString(p.input[cur]) {
				return errors.New("bad escape sequence in string")
			}
			content = append(content, p.input[cur])
			cur++

		default:
			content = append(content, ch)
			cur++
		}
	}

	return errors.New("string is not terminated")
}

// ---- statement types ----
// The field names are fixed by the course's tests.

// NamedCell is a "column = value" pair: a WHERE condition or a SET assignment.
type NamedCell struct {
	column string
	value  Cell
}

// StmtSelect is: SELECT cols FROM table WHERE cond;
type StmtSelect struct {
	table string
	cols  []Expr // what to return: column names or expressions
	cond  Expr   // the WHERE condition
}

// StmtCreatTable is: CREATE TABLE table (cols..., PRIMARY KEY (pkey...), INDEX (...)...);
type StmtCreatTable struct {
	table   string
	cols    []Column
	pkey    []string   // names of the primary key columns
	indices [][]string // the column names of each secondary index, in order
}

// ExprAssign is one "column = expression" item of an UPDATE's SET list.
type ExprAssign struct {
	column string
	expr   Expr
}

// StmtInsert is: INSERT INTO table VALUES (value...);
type StmtInsert struct {
	table string
	value []Cell // one value per column, in column order
}

// StmtUpdate is: UPDATE table SET value... WHERE cond;
type StmtUpdate struct {
	table string
	cond  Expr         // the WHERE condition
	value []ExprAssign // SET assignments
}

// StmtDelete is: DELETE FROM table WHERE cond;
type StmtDelete struct {
	table string
	cond  Expr // the WHERE condition
}

// ---- choosing the statement type ----

// parseStmt reads one complete statement. The first one or two keywords
// say what kind it is, then the matching function reads the rest. On
// success it returns a pointer to the matching Stmt struct.
func (p *Parser) parseStmt() (any, error) {
	var stmt any
	var err error

	switch {
	case p.tryKeyword("SELECT"):
		selectStmt := &StmtSelect{}
		err = p.parseSelect(selectStmt)
		stmt = selectStmt

	case p.tryKeyword("CREATE", "TABLE"):
		createStmt := &StmtCreatTable{}
		err = p.parseCreateTable(createStmt)
		stmt = createStmt

	case p.tryKeyword("INSERT", "INTO"):
		insertStmt := &StmtInsert{}
		err = p.parseInsert(insertStmt)
		stmt = insertStmt

	case p.tryKeyword("UPDATE"):
		updateStmt := &StmtUpdate{}
		err = p.parseUpdate(updateStmt)
		stmt = updateStmt

	case p.tryKeyword("DELETE", "FROM"):
		deleteStmt := &StmtDelete{}
		err = p.parseDelete(deleteStmt)
		stmt = deleteStmt

	default:
		return nil, errors.New("unknown statement: expected SELECT, CREATE TABLE, INSERT INTO, UPDATE or DELETE FROM")
	}

	if err != nil {
		return nil, err
	}
	return stmt, nil
}

// parseSelect reads what follows SELECT:
//
//	<expression> {, <expression>} FROM <table> WHERE <conditions> ;
func (p *Parser) parseSelect(stmt *StmtSelect) error {
	for {
		column, err := p.parseExpr()
		if err != nil {
			return err
		}
		stmt.cols = append(stmt.cols, column)

		if !p.tryPunctuation(",") {
			break
		}
	}

	if !p.tryKeyword("FROM") {
		return errors.New("expected FROM after the column list")
	}

	table, err := p.parseTableName()
	if err != nil {
		return err
	}
	stmt.table = table

	stmt.cond, err = p.parseWhere()
	return err
}

// parseCreateTable reads what follows CREATE TABLE:
//
//	<table> ( <column> <type> {, <column> <type>} , PRIMARY KEY ( <column> {, <column>} ) ) ;
func (p *Parser) parseCreateTable(stmt *StmtCreatTable) error {
	table, err := p.parseTableName()
	if err != nil {
		return err
	}
	stmt.table = table

	err = p.parseParenthesizedList(func() error { return p.parseCreateTableItem(stmt) })
	if err != nil {
		return err
	}
	return p.expectSemicolon()
}

// parseCreateTableItem reads one item inside CREATE TABLE ( ... ): the
// PRIMARY KEY clause, an INDEX clause, or a column definition.
func (p *Parser) parseCreateTableItem(stmt *StmtCreatTable) error {
	if p.tryKeyword("PRIMARY", "KEY") {
		if len(stmt.pkey) > 0 {
			return errors.New("a table can have only one PRIMARY KEY clause")
		}
		return p.parseParenthesizedList(func() error { return p.parseNameInto(&stmt.pkey) })
	}

	if p.tryKeyword("INDEX") {
		var columns []string
		err := p.parseParenthesizedList(func() error { return p.parseNameInto(&columns) })
		if err != nil {
			return err
		}
		stmt.indices = append(stmt.indices, columns)
		return nil
	}

	column, err := p.parseColumnDefinition()
	if err != nil {
		return err
	}
	stmt.cols = append(stmt.cols, column)
	return nil
}

// parseColumnDefinition reads "<name> <type>", where type is int64 or string.
func (p *Parser) parseColumnDefinition() (Column, error) {
	name, ok := p.tryName()
	if !ok {
		return Column{}, errors.New("expected a column name")
	}
	typeName, ok := p.tryName()
	if !ok {
		return Column{}, fmt.Errorf("expected a type for column %q", name)
	}

	switch strings.ToLower(typeName) {
	case "int64":
		return Column{Name: name, Type: TypeI64}, nil
	case "string":
		return Column{Name: name, Type: TypeStr}, nil
	default:
		return Column{}, fmt.Errorf("unknown type %q for column %q (use int64 or string)", typeName, name)
	}
}

// parseInsert reads what follows INSERT INTO:
//
//	<table> VALUES ( <value> {, <value>} ) ;
func (p *Parser) parseInsert(stmt *StmtInsert) error {
	table, err := p.parseTableName()
	if err != nil {
		return err
	}
	stmt.table = table

	if !p.tryKeyword("VALUES") {
		return errors.New("expected VALUES after the table name")
	}

	err = p.parseParenthesizedList(func() error { return p.parseValueInto(&stmt.value) })
	if err != nil {
		return err
	}
	return p.expectSemicolon()
}

// parseUpdate reads what follows UPDATE:
//
//	<table> SET <column> = <value> {, <column> = <value>} WHERE <conditions> ;
func (p *Parser) parseUpdate(stmt *StmtUpdate) error {
	table, err := p.parseTableName()
	if err != nil {
		return err
	}
	stmt.table = table

	if !p.tryKeyword("SET") {
		return errors.New("expected SET after the table name")
	}
	for {
		var assignment ExprAssign
		if err := p.parseAssign(&assignment); err != nil {
			return err
		}
		stmt.value = append(stmt.value, assignment)

		if !p.tryPunctuation(",") {
			break
		}
	}

	stmt.cond, err = p.parseWhere()
	return err
}

// parseDelete reads what follows DELETE FROM:
//
//	<table> WHERE <conditions> ;
func (p *Parser) parseDelete(stmt *StmtDelete) error {
	table, err := p.parseTableName()
	if err != nil {
		return err
	}
	stmt.table = table

	stmt.cond, err = p.parseWhere()
	return err
}

// parseWhere reads: WHERE <expression> ;
// It also consumes the semicolon that ends the statement.
func (p *Parser) parseWhere() (Expr, error) {
	if !p.tryKeyword("WHERE") {
		return nil, errors.New("expected a WHERE clause")
	}

	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectSemicolon(); err != nil {
		return nil, err
	}
	return cond, nil
}

// parseEqual reads "<column> = <value>".
func (p *Parser) parseEqual(out *NamedCell) error {
	column, ok := p.tryName()
	if !ok {
		return errors.New("expected a column name")
	}
	if !p.tryPunctuation("=") {
		return fmt.Errorf("expected '=' after column %q", column)
	}

	var value Cell
	if err := p.parseValue(&value); err != nil {
		return err
	}

	out.column = column
	out.value = value
	return nil
}

// parseParenthesizedList reads "( item {, item} )", calling parseItem once
// for each item. An empty list "()" is accepted here.
func (p *Parser) parseParenthesizedList(parseItem func() error) error {
	if !p.tryPunctuation("(") {
		return errors.New("expected '('")
	}

	itemCount := 0
	for !p.tryPunctuation(")") {
		if itemCount > 0 && !p.tryPunctuation(",") {
			return errors.New("expected ',' or ')'")
		}
		if err := parseItem(); err != nil {
			return err
		}
		itemCount++
	}
	return nil
}

func (p *Parser) parseTableName() (string, error) {
	name, ok := p.tryName()
	if !ok {
		return "", errors.New("expected a table name")
	}
	return name, nil
}

// parseNameInto reads one name and appends it to names.
func (p *Parser) parseNameInto(names *[]string) error {
	name, ok := p.tryName()
	if !ok {
		return errors.New("expected a column name")
	}
	*names = append(*names, name)
	return nil
}

// parseValueInto reads one value and appends it to values.
func (p *Parser) parseValueInto(values *[]Cell) error {
	var value Cell
	if err := p.parseValue(&value); err != nil {
		return err
	}
	*values = append(*values, value)
	return nil
}

func (p *Parser) expectSemicolon() error {
	if !p.tryPunctuation(";") {
		return errors.New("expected ';' at the end of the statement")
	}
	return nil
}

// parseAssign reads "<column> = <expression>".
func (p *Parser) parseAssign(out *ExprAssign) error {
	column, ok := p.tryName()
	if !ok {
		return errors.New("expected a column name")
	}
	if !p.tryPunctuation("=") {
		return fmt.Errorf("expected '=' after column %q", column)
	}

	expr, err := p.parseExpr()
	if err != nil {
		return err
	}

	out.column = column
	out.expr = expr
	return nil
}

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
