package duckdbtest

import (
	"database/sql"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
)

// What it costs when this fails: the driver has started to refuse a query of
// more than one statement, so query's own one-statement check repeats it and
// can go.
func TestTheDriverRunsEveryStatementOfAQuery(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE t (n INTEGER)`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(t.Context(), `INSERT INTO t VALUES (1); SELECT count(*) FROM t`).Scan(&n); err != nil {
		t.Fatalf("the driver refused two statements: %v", err)
	}
	if n != 1 {
		t.Fatalf("the second statement counts %d rows, want 1: the first did not run", n)
	}
}
