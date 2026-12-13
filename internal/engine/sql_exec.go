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

// execSelect finds the row by primary key and computes each requested
// expression from it.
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
	row, err := buildPrimaryKeyRow(&schema, stmt.keys)
	if err != nil {
		return nil, err
	}

	found, err := db.Select(&schema, row)
	if err != nil || !found {
		return nil, err
	}

	resultRow := make(Row, len(stmt.cols))
	for i, expr := range stmt.cols {
		cell, err := evalExpr(&schema, row, expr)
		if err != nil {
			return nil, err
		}
		resultRow[i] = *cell
	}
	return []Row{resultRow}, nil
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

// execUpdate changes the non-key columns named in SET. db.Update needs a
// complete row, so the current row is loaded first, the new values are
// computed from it, and only then written into it.
func (db *DB) execUpdate(stmt *StmtUpdate) (int, error) {
	schema, err := db.GetSchema(stmt.table)
	if err != nil {
		return 0, err
	}
	row, err := buildPrimaryKeyRow(&schema, stmt.keys)
	if err != nil {
		return 0, err
	}
	// Validate the assignments before touching any data.
	assignments, err := resolveAssignments(&schema, stmt.value)
	if err != nil {
		return 0, err
	}

	found, err := db.Select(&schema, row)
	if err != nil || !found {
		return 0, err
	}

	// Compute every new value from the row as it is now, before changing
	// anything: in "set a = a - b, b = a" the second assignment sees the
	// old value of a.
	newCells := make([]Cell, len(assignments))
	for i, assignment := range assignments {
		cell, err := evalExpr(&schema, row, assignment.expr)
		if err != nil {
			return 0, err
		}
		column := schema.Cols[assignment.colIndex]
		if cell.Type != column.Type {
			return 0, fmt.Errorf("cannot store a %s value in column %q, which is %s",
				cell.Type, column.Name, column.Type)
		}
		newCells[i] = *cell
	}
	for i, assignment := range assignments {
		row[assignment.colIndex] = newCells[i]
	}

	updated, err := db.Update(&schema, row)
	if err != nil {
		return 0, err
	}
	return rowsAffected(updated), nil
}

func (db *DB) execDelete(stmt *StmtDelete) (int, error) {
	schema, err := db.GetSchema(stmt.table)
	if err != nil {
		return 0, err
	}
	row, err := buildPrimaryKeyRow(&schema, stmt.keys)
	if err != nil {
		return 0, err
	}

	deleted, err := db.Delete(&schema, row)
	if err != nil {
		return 0, err
	}
	return rowsAffected(deleted), nil
}

// ---- helpers ----

// schemaFromStmt checks a CREATE TABLE statement and turns it into a Schema.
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

	pkeyIndexes, err := findColumnIndexes(stmt.cols, stmt.pkey)
	if err != nil {
		return Schema{}, err
	}
	return Schema{Table: stmt.table, Cols: stmt.cols, PKey: pkeyIndexes}, nil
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
	if len(conditions) != len(schema.PKey) {
		return nil, fmt.Errorf("WHERE must name exactly the %d primary key column(s) of table %q",
			len(schema.PKey), schema.Table)
	}

	row := schema.NewRow()
	for _, colIndex := range schema.PKey {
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
