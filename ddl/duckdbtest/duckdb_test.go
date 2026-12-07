package duckdbtest

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"

	"github.com/birdtable/go-sql/ddl"
)

// open is a new DuckDB in memory.
func open(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

// What it costs when this fails: DuckDB cannot make the tables, or cannot be
// started a second time on them.
func TestDuckDBRunsTheGoldenTwice(t *testing.T) {
	t.Parallel()
	db := open(t)
	golden, err := os.ReadFile("../testdata/duckdb.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := db.ExecContext(t.Context(), string(golden)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO authors (name) VALUES ('a'), ('b')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT max(id) FROM authors`).Scan(&n); err != nil || n != 2 {
		t.Errorf("the last author is %d (%v), want 2", n, err)
	}
	const book = `INSERT INTO books (author_id, isbn, "at", reading, cover) VALUES (1, ?, to_timestamp(?), to_seconds(?), ?)`
	if _, err := db.ExecContext(t.Context(), book, "1", 0, 1, []byte{0}); err != nil {
		t.Fatal(err)
	}
	for why, args := range map[string][]any{
		"a time before 1970": {"2", -1, 1, []byte{0}},
		"no length of time":  {"3", 0, 0, []byte{0}},
		"a cover of 9 bytes": {"4", 0, 1, make([]byte, 9)},
	} {
		if _, err := db.ExecContext(t.Context(), book, args...); err == nil {
			t.Errorf("stored %s", why)
		}
	}
	references, err := os.ReadFile("../testdata/references.sql")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(references)) {
		if !strings.HasPrefix(line, "SELECT") {
			continue
		}
		if err := db.QueryRowContext(t.Context(), line).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s counts %d (%v), want 0", line, n, err)
		}
	}
}

// What it costs when this fails: a table with a column named for one of
// DuckDB's own words cannot be made. The words are the running DuckDB's.
func TestDuckDBTakesEveryKeywordAsAName(t *testing.T) {
	t.Parallel()
	db := open(t)
	rows, err := db.QueryContext(t.Context(), `SELECT lower(keyword_name) FROM duckdb_keywords()`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Error(err)
		}
	}()
	var words []string
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err != nil {
			t.Fatal(err)
		}
		words = append(words, w)
	}
	if err := rows.Err(); err != nil || len(words) == 0 {
		t.Fatalf("%d keywords (%v)", len(words), err)
	}
	for _, w := range words {
		statements, err := ddl.Render(ddl.DuckDB, []ddl.Table{{
			Name:       w,
			Columns:    []ddl.Column{{Name: w, Type: ddl.Integer, Check: w + " >= 0"}},
			PrimaryKey: []string{w},
		}})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range statements {
			if _, err := db.ExecContext(t.Context(), s); err != nil {
				t.Errorf("%s: %v", s, err)
			}
		}
	}
}
