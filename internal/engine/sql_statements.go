package engine

import (
	"errors"
	"fmt"
	"strings"
)

// ---- statement types ----
// The field names are fixed by the course's tests.

// NamedCell is a "column = value" pair: a WHERE condition or a SET assignment.
type NamedCell struct {
	column string
	value  Cell
}

// StmtSelect is: SELECT cols FROM table WHERE keys;
type StmtSelect struct {
	table string
	cols  []Expr      // what to return: column names or expressions
	keys  []NamedCell // WHERE conditions; they must name the primary key
}

// StmtCreatTable is: CREATE TABLE table (cols..., PRIMARY KEY (pkey...));
type StmtCreatTable struct {
	table string
	cols  []Column
	pkey  []string // names of the primary key columns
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

// StmtUpdate is: UPDATE table SET value... WHERE keys;
type StmtUpdate struct {
	table string
	keys  []NamedCell  // WHERE conditions; they must name the primary key
	value []ExprAssign // SET assignments
}

// StmtDelete is: DELETE FROM table WHERE keys;
type StmtDelete struct {
	table string
	keys  []NamedCell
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

	return p.parseWhere(&stmt.keys)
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

// parseCreateTableItem reads one item inside CREATE TABLE ( ... ): either
// a column definition or the PRIMARY KEY clause.
func (p *Parser) parseCreateTableItem(stmt *StmtCreatTable) error {
	if p.tryKeyword("PRIMARY", "KEY") {
		if len(stmt.pkey) > 0 {
			return errors.New("a table can have only one PRIMARY KEY clause")
		}
		return p.parseParenthesizedList(func() error { return p.parseNameInto(&stmt.pkey) })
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

	return p.parseWhere(&stmt.keys)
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

	return p.parseWhere(&stmt.keys)
}

// ---- smaller pieces shared by the statements ----

// parseWhere reads: WHERE <column> = <value> {AND <column> = <value>} ;
// It also consumes the semicolon that ends the statement.
func (p *Parser) parseWhere(conditions *[]NamedCell) error {
	if !p.tryKeyword("WHERE") {
		return errors.New("expected a WHERE clause")
	}

	for {
		var condition NamedCell
		if err := p.parseEqual(&condition); err != nil {
			return err
		}
		*conditions = append(*conditions, condition)

		if !p.tryKeyword("AND") {
			break
		}
	}

	return p.expectSemicolon()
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