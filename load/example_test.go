package load_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/birdtable/go-files/jsonl"

	"github.com/birdtable/go-sql/ddl"
	"github.com/birdtable/go-sql/load"
)

// Bulk names the lines of the INSERT the database refused. To name the one
// line, roll back and load the same data with Lines in a new transaction.
func ExampleBulk() {
	dir, err := os.MkdirTemp("", "myprogram")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	db, err := sql.Open("sqlite", filepath.Join(dir, "books.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	books := ddl.Table{Name: "books", PrimaryKey: []string{"isbn"}, Columns: []ddl.Column{
		{Name: "isbn", Type: ddl.Text},
		{Name: "title", Type: ddl.Text},
	}}
	stmts, err := ddl.Render(ddl.SQLite, []ddl.Table{books})
	if err != nil {
		log.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s); err != nil {
			log.Fatal(err)
		}
	}

	type loader func(context.Context, *sql.Tx, ddl.Dialect, ddl.Table, []byte) (int, error)
	try := func(with loader, data []byte, keep bool) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback() // does nothing once the transaction has committed
		if _, err := with(ctx, tx, ddl.SQLite, books, data); err != nil || !keep {
			return err
		}
		return tx.Commit()
	}

	data := []byte(`{"isbn":"1","title":"Emma"}
{"isbn":"2","title":"Persuasion"}
{"isbn":"1","title":"Emma again"}
{"isbn":"3","title":"Sanditon"}
`)
	err = try(load.Bulk, data, true)
	if chunk, ok := errors.AsType[*load.ChunkError](err); ok {
		fmt.Printf("refused: one of lines %d to %d\n", chunk.First, chunk.Last)
		// The second pass only looks for the line, so it never commits. If it
		// finds none, err is still Bulk's.
		again := try(load.Lines, data, false)
		if line, ok := errors.AsType[*jsonl.LineError](again); ok {
			fmt.Println("the line:", line.Line)
			err = again
		}
	}
	fmt.Println("loaded:", err == nil)
	// Output:
	// refused: one of lines 1 to 4
	// the line: 3
	// loaded: false
}
