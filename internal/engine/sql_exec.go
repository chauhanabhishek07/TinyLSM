package engine

import (
	"errors"
	"fmt"
	"slices"
)

// SQLResult is what running a statement returns.
type SQLResult struct {
	Updated int      // rows changed by INSERT, UPDATE or DELETE (0 or 1 for now)
	Header  []string // column names of a SELECT result
	Values  []Row    // rows of a SELECT result
}

// ExecStmt runs a statement produced by Parser.parseStmt.
func (db *DB) ExecStmt(stmt any) (result SQLResult, err error) {
	switch stmt := stmt.(type) {
	case *StmtCreatTable:
		err = db.execCreateTable(stmt)
	case *StmtSelect:
		result.Header = columnHeaders(stmt.cols)
		result.Values, err = db.execSelect(stmt)
	case *StmtInsert:
		result.Updated, err = db.execInsert(stmt)
	case *StmtUpdate:
		result.Updated, err = db.execUpdate(stmt)
	case *StmtDelete:
		result.Updated, err = db.execDelete(stmt)
	default:
		err = fmt.Errorf("cannot execute a statement of type %T", stmt)
	}
	return result, err
}

// ---- the statements ----

func (db *DB) execCreateTable(stmt *StmtCreatTable) error {
	schema, err := schemaFromStmt(stmt)
	if err != nil {
		return err
	}
	return db.createTable(schema)
}

func (db *DB) execInsert(stmt *StmtInsert) (int, error) {
	schema, err := db.GetSchema(stmt.table)
	if err != nil {
		return 0, err
	}
	if err := checkValuesMatchSchema(&schema, stmt.value); err != nil {
		return 0, err
	}

	inserted, err := db.Insert(&schema, stmt.value)
	if err != nil {
		return 0, err
	}
	return rowsAffected(inserted), nil
}

// execCond starts a scan over the part of the table that can match cond.
func (db *DB) execCond(schema *Schema, cond Expr) (*RowIterator, error) {
	return db.Range(schema, makeRange(schema, cond))
}

// findRows returns every row that satisfies cond, in primary key order. The
// range from makeRange decides which rows are visited, and each visited row
// is then checked against the complete condition.
//
// The rows are collected before the caller changes anything, because
// changing the KV while an iterator is open is not safe.
func (db *DB) findRows(schema *Schema, cond Expr) ([]Row, error) {
	if err := checkExprColumns(schema, cond); err != nil {
		return nil, err
	}

	iter, err := db.execCond(schema, cond)
	if err != nil {
		return nil, err
	}

	var rows []Row
	for ; err == nil && iter.Valid(); err = iter.Next() {
		row := iter.Row()
		matches, matchErr := rowMatches(schema, row, cond)
		if matchErr != nil {
			return nil, matchErr
		}
		if matches {
			rows = append(rows, row)
		}
	}
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// rowMatches evaluates a WHERE condition for one row. A condition is true
// when it produces a number other than 0.
func rowMatches(schema *Schema, row Row, cond Expr) (bool, error) {
	result, err := evalExpr(schema, row, cond)
	if err != nil {
		return false, err
	}
	if result.Type != TypeI64 {
		return false, errors.New("a WHERE condition must produce a number (0 means false), not a string")
	}
	return result.I64 != 0, nil
}

// execSelect computes the requested expressions for every matching row.
func (db *DB) execSelect(stmt *StmtSelect) ([]Row, error) {
	schema, err := db.GetSchema(stmt.table)
	if err != nil {
		return nil, err
	}
	for _, expr := range stmt.cols {
		if err := checkExprColumns(&schema, expr); err != nil {
			return nil, err
		}
	}

	rows, err := db.findRows(&schema, stmt.cond)
	if err != nil {
		return nil, err
	}

	var output []Row
	for _, row := range rows {
		resultRow := make(Row, len(stmt.cols))
		for i, expr := range stmt.cols {
			cell, err := evalExpr(&schema, row, expr)
			if err != nil {
				return nil, err
			}
			resultRow[i] = *cell
		}
		output = append(output, resultRow)
	}
	return output, nil
}

// execUpdate changes the non-key columns named in SET in every matching
// row. All new rows are computed before any is written, so an error while
// computing (such as a division by zero) leaves the table unchanged.
func (db *DB) execUpdate(stmt *StmtUpdate) (int, error) {
	schema, err := db.GetSchema(stmt.table)
	if err != nil {
		return 0, err
	}
	// Validate the assignments before touching any data.
	assignments, err := resolveAssignments(&schema, stmt.value)
	if err != nil {
		return 0, err
	}

	rows, err := db.findRows(&schema, stmt.cond)
	if err != nil {
		return 0, err
	}

	newRows := make([]Row, len(rows))
	for i, row := range rows {
		newRows[i], err = computeUpdatedRow(&schema, row, assignments)
		if err != nil {
			return 0, err
		}
	}

	count := 0
	for _, newRow := range newRows {
		updated, err := db.Update(&schema, newRow)
		if err != nil {
			return count, err
		}
		count += rowsAffected(updated)
	}
	return count, nil
}

// computeUpdatedRow returns a copy of row with the assignments applied.
// Every right-hand side is evaluated against the old row: in
// "set a = a - b, b = a" the second assignment sees the old value of a.
func computeUpdatedRow(schema *Schema, row Row, assignments []cellAssignment) (Row, error) {
	newRow := slices.Clone(row)
	for _, assignment := range assignments {
		cell, err := evalExpr(schema, row, assignment.expr)
		if err != nil {
			return nil, err
		}

		column := schema.Cols[assignment.colIndex]
		if cell.Type != column.Type {
			return nil, fmt.Errorf("cannot store a %s value in column %q, which is %s",
				cell.Type, column.Name, column.Type)
		}
		newRow[assignment.colIndex] = *cell
	}
	return newRow, nil
}

// execDelete removes every matching row.
func (db *DB) execDelete(stmt *StmtDelete) (int, error) {
	schema, err := db.GetSchema(stmt.table)
	if err != nil {
		return 0, err
	}

	rows, err := db.findRows(&schema, stmt.cond)
	if err != nil {
		return 0, err
	}

	count := 0
	for _, row := range rows {
		deleted, err := db.Delete(&schema, row)
		if err != nil {
			return count, err
		}
		count += rowsAffected(deleted)
	}
	return count, nil
}

// schemaFromStmt checks a CREATE TABLE statement and turns it into a Schema.
// The primary key becomes Indices[0], and the secondary indexes follow in
// the order they were declared.
func schemaFromStmt(stmt *StmtCreatTable) (Schema, error) {
	if len(stmt.cols) == 0 {
		return Schema{}, errors.New("a table needs at least one column")
	}
	if len(stmt.pkey) == 0 {
		return Schema{}, errors.New("a table needs a PRIMARY KEY")
	}

	columnNames := make([]string, len(stmt.cols))
	for i, column := range stmt.cols {
		columnNames[i] = column.Name
	}
	if duplicate, found := findDuplicate(columnNames); found {
		return Schema{}, fmt.Errorf("column %q is defined twice", duplicate)
	}
	if duplicate, found := findDuplicate(stmt.pkey); found {
		return Schema{}, fmt.Errorf("column %q appears twice in the PRIMARY KEY", duplicate)
	}

	primaryKey, err := findColumnIndexes(stmt.cols, stmt.pkey)
	if err != nil {
		return Schema{}, err
	}

	indices := [][]int{primaryKey}
	for _, names := range stmt.indices {
		index, err := buildIndexColumns(stmt.cols, names, primaryKey)
		if err != nil {
			return Schema{}, err
		}
		indices = append(indices, index)
	}
	if len(indices) > maxIndices {
		return Schema{}, fmt.Errorf("a table can have at most %d indexes besides the primary key", maxIndices-1)
	}

	return Schema{Table: stmt.table, Cols: stmt.cols, Indices: indices}, nil
}

// buildIndexColumns turns the column names of a secondary index into column
// positions, and appends the primary key columns that the index does not
// contain yet. That makes the keys of the index unique and leads from an
// entry to its row.
func buildIndexColumns(cols []Column, names []string, primaryKey []int) ([]int, error) {
	if len(names) == 0 {
		return nil, errors.New("an index needs at least one column")
	}
	if duplicate, found := findDuplicate(names); found {
		return nil, fmt.Errorf("column %q appears twice in an index", duplicate)
	}

	index, err := findColumnIndexes(cols, names)
	if err != nil {
		return nil, err
	}
	for _, colIndex := range primaryKey {
		if !slices.Contains(index, colIndex) {
			index = append(index, colIndex)
		}
	}
	return index, nil
}

// findDuplicate returns the first name that appears twice, if any.
func findDuplicate(names []string) (duplicate string, found bool) {
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			return name, true
		}
		seen[name] = true
	}
	return "", false
}

// findColumnIndexes turns column names into their positions in columns.
func findColumnIndexes(columns []Column, names []string) ([]int, error) {
	indexes := make([]int, 0, len(names))
	for _, name := range names {
		index := slices.IndexFunc(columns, func(column Column) bool {
			return column.Name == name
		})
		if index < 0 {
			return nil, fmt.Errorf("column %q not found", name)
		}
		indexes = append(indexes, index)
	}
	return indexes, nil
}

// buildPrimaryKeyRow turns the WHERE conditions into a row whose primary
// key cells are filled in and whose other cells are empty. The conditions
// must name exactly the primary key columns, in any order.
func buildPrimaryKeyRow(schema *Schema, conditions []NamedCell) (Row, error) {
	primaryKey := schema.primaryKey() // the column positions of Indices[0]

	if len(conditions) != len(primaryKey) {
		return nil, fmt.Errorf("WHERE must name exactly the %d primary key column(s) of table %q",
			len(primaryKey), schema.Table)
	}

	row := schema.NewRow()
	for _, colIndex := range primaryKey {
		column := schema.Cols[colIndex]

		conditionIndex := slices.IndexFunc(conditions, func(condition NamedCell) bool {
			return condition.column == column.Name
		})
		if conditionIndex < 0 {
			return nil, fmt.Errorf("WHERE is missing primary key column %q", column.Name)
		}

		value := conditions[conditionIndex].value
		if value.Type != column.Type {
			return nil, fmt.Errorf("value for primary key column %q has the wrong type", column.Name)
		}
		row[colIndex] = value
	}
	return row, nil
}

// pickCells returns the cells at the given positions, in that order.
func pickCells(row Row, indexes []int) Row {
	picked := make(Row, 0, len(indexes))
	for _, index := range indexes {
		picked = append(picked, row[index])
	}
	return picked
}

// checkValuesMatchSchema verifies INSERT values: one per column, same types.
func checkValuesMatchSchema(schema *Schema, values []Cell) error {
	if len(values) != len(schema.Cols) {
		return fmt.Errorf("table %q has %d columns but %d values were given",
			schema.Table, len(schema.Cols), len(values))
	}
	for i, column := range schema.Cols {
		if values[i].Type != column.Type {
			return fmt.Errorf("value %d does not match the type of column %q", i+1, column.Name)
		}
	}
	return nil
}

// cellAssignment says: set the cell at colIndex to the value of expr.
type cellAssignment struct {
	colIndex int
	expr     Expr
}

// resolveAssignments checks the SET part of an UPDATE and turns column
// names into positions. Primary key columns cannot be updated, because the
// key is the row's address in KV.
func resolveAssignments(schema *Schema, assignments []ExprAssign) ([]cellAssignment, error) {
	resolved := make([]cellAssignment, 0, len(assignments))
	for _, assignment := range assignments {
		colIndex := slices.IndexFunc(schema.Cols, func(column Column) bool {
			return column.Name == assignment.column
		})
		if colIndex < 0 {
			return nil, fmt.Errorf("column %q not found", assignment.column)
		}
		if schema.isPrimaryKeyColumn(colIndex) {
			return nil, fmt.Errorf("cannot update primary key column %q", assignment.column)
		}
		if err := checkExprColumns(schema, assignment.expr); err != nil {
			return nil, err
		}
		resolved = append(resolved, cellAssignment{colIndex: colIndex, expr: assignment.expr})
	}
	return resolved, nil
}

// checkExprColumns verifies that every column name used in expr exists.
func checkExprColumns(schema *Schema, expr Expr) error {
	switch node := expr.(type) {
	case string:
		exists := slices.ContainsFunc(schema.Cols, func(column Column) bool {
			return column.Name == node
		})
		if !exists {
			return fmt.Errorf("column %q not found", node)
		}
		return nil

	case *ExprUnOp:
		return checkExprColumns(schema, node.kid)

	case *ExprBinOp:
		if err := checkExprColumns(schema, node.left); err != nil {
			return err
		}
		return checkExprColumns(schema, node.right)
	case *ExprTuple:
		for _, kid := range node.kids {
			if err := checkExprColumns(schema, kid); err != nil {
				return err
			}
		}
		return nil
	default: // constants contain no columns
		return nil
	}
}

func rowsAffected(changed bool) int {
	if changed {
		return 1
	}
	return 0
}
