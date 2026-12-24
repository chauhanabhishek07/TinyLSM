// Command tinylsm is a small interactive SQL shell for the TinyLSM database.
//
//	go run ./cmd/tinylsm -dir mydata
//
// End every statement with ';'. A statement can span several lines.
// Type .exit to quit.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/chauhanabhishek07/TinyLSM/engine"
)

func main() {
	dir := flag.String("dir", "tinylsm_data", "directory that holds the database files")
	flag.Parse()

	if err := run(*dir); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(dir string) error {
	db := &engine.DB{}
	db.KV.Options = engine.KVOptions{
		Dirpath:      dir,
		LogShreshold: 1000, // keys in the log before it becomes an SSTable
		AutoCompact:  true, // compact in the background
	}
	if err := db.Open(); err != nil {
		return err
	}
	defer db.Close()

	fmt.Printf("TinyLSM, data in %q. End each statement with ';'. Type .exit to quit.\n", dir)

	input := bufio.NewScanner(os.Stdin)
	input.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var statement strings.Builder
	showPrompt(statement.Len() == 0)
	for input.Scan() {
		line := input.Text()
		trimmed := strings.TrimSpace(line)

		if statement.Len() == 0 {
			if trimmed == ".exit" {
				break
			}
			if trimmed == "" {
				showPrompt(true)
				continue
			}
		}

		statement.WriteString(line)
		statement.WriteString("\n")
		if strings.HasSuffix(trimmed, ";") {
			runStatement(db, statement.String())
			statement.Reset()
		}
		showPrompt(statement.Len() == 0)
	}
	return input.Err()
}

func showPrompt(startOfStatement bool) {
	if startOfStatement {
		fmt.Print("tinylsm> ")
	} else {
		fmt.Print("      -> ")
	}
}

func runStatement(db *engine.DB, sql string) {
	result, err := db.Exec(sql)
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	switch {
	case len(result.Header) > 0:
		printTable(result)
	case result.Updated > 0:
		fmt.Printf("ok, %d row(s) changed\n", result.Updated)
	default:
		fmt.Println("ok")
	}
}

func printTable(result engine.SQLResult) {
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, strings.Join(result.Header, "\t"))
	for _, row := range result.Values {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = formatCell(cell)
		}
		fmt.Fprintln(table, strings.Join(cells, "\t"))
	}
	table.Flush()
	fmt.Printf("(%d row(s))\n", len(result.Values))
}

func formatCell(cell engine.Cell) string {
	if cell.Type == engine.TypeI64 {
		return strconv.FormatInt(cell.I64, 10)
	}
	return string(cell.Str)
}
