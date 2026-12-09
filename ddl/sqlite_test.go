package ddl_test

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/birdtable/go-sql/ddl"
	_ "modernc.org/sqlite"
)

// made is a new SQLite file holding the library, its statements run twice,
// with foreign keys on or off.
func made(t *testing.T, foreignKeys string) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "library.db")+"?_pragma=foreign_keys("+foreignKeys+")")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	statements, err := ddl.Render(ddl.SQLite, library())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		for _, s := range statements {
			run(t, db, s)
		}
	}
	return db
}

// run runs one statement that must succeed.
func run(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

// What it costs when this fails: a program cannot start on a database it made
// before, or its rows are numbered by hand.
func TestSQLiteRunsTheStatementsAgainAndNumbersRows(t *testing.T) {
	t.Parallel()
	db := made(t, "1")
	run(t, db, `INSERT INTO authors (name) VALUES ('a'), ('b')`)
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT id FROM authors WHERE name = 'b' AND active = 1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("the second author is %d, want 2", n)
	}
}

// What it costs when this fails: a row the definition forbids is stored.
func TestSQLiteRefusesWhatAColumnForbids(t *testing.T) {
	t.Parallel()
	db := made(t, "1")
	run(t, db, `INSERT INTO authors (name) VALUES ('a')`)
	run(t, db, `INSERT INTO books (author_id, isbn, at, reading, cover) VALUES (1, '1', 0, 1, x'00')`)
	for _, s := range []string{
		`INSERT INTO books (author_id, isbn, at) VALUES (1, 'x', 0)`,
		`INSERT INTO books (author_id, isbn, at, "order") VALUES (1, '2', 0, -1)`,
		`INSERT INTO books (author_id, isbn, at) VALUES (1, '2', -1)`,
		`INSERT INTO books (author_id, isbn, at) VALUES (1, '2', 'noon')`,
		`INSERT INTO books (author_id, isbn, at, reading) VALUES (1, '2', 0, 0)`,
		`INSERT INTO books (author_id, isbn, at, cover) VALUES (1, '2', 0, x'000000000000000000')`,
		`INSERT INTO authors (name, active) VALUES ('b', 2)`,
		`INSERT INTO books (author_id, isbn, at) VALUES (1, '1', 0)`,
	} {
		if _, err := db.ExecContext(t.Context(), s); err == nil {
			t.Errorf("stored: %s", s)
		}
	}
}

// What it costs when this fails: rows of one transaction must be written parent
// first, or an orphan is committed.
func TestSQLiteChecksForeignKeysAtCommit(t *testing.T) {
	t.Parallel()
	db := made(t, "1")
	commit := func(statements ...string) error {
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range statements {
			if _, err := tx.ExecContext(t.Context(), s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
		if err := tx.Commit(); err != nil {
			if back := tx.Rollback(); back != nil {
				t.Log(back)
			}
			return err
		}
		return nil
	}
	if err := commit(
		`INSERT INTO loans (id, isbn) VALUES ('l', '1')`,
		`INSERT INTO books (author_id, isbn, at) VALUES (1, '1', 0)`,
		`INSERT INTO authors (name) VALUES ('a')`,
	); err != nil {
		t.Errorf("children before parents: %v", err)
	}
	if err := commit(`INSERT INTO loans (id, isbn) VALUES ('m', '9')`); err == nil {
		t.Error("an orphan was committed")
	}
}

// What it costs when this fails: a database with no foreign keys holds rows
// with no parent and its check counts none.
func TestReferencesCountTheRowsWithNoParent(t *testing.T) {
	t.Parallel()
	db := made(t, "0")
	counts := func() []int {
		references, err := ddl.References(library())
		if err != nil {
			t.Fatal(err)
		}
		var out []int
		for _, r := range references {
			var n int
			if err := db.QueryRowContext(t.Context(), r.Query).Scan(&n); err != nil {
				t.Fatalf("%s: %v", r.Name, err)
			}
			out = append(out, n)
		}
		return out
	}
	run(t, db, `INSERT INTO authors (name) VALUES ('a')`)
	run(t, db, `INSERT INTO books (author_id, isbn, at) VALUES (1, '1', 0)`)
	run(t, db, `INSERT INTO loans (id, isbn, previous) VALUES ('a', '1', NULL), ('b', '1', 'a')`)
	if got := counts(); !slices.Equal(got, []int{0, 0, 0}) {
		t.Fatalf("counts %v with every parent there, want 0 each", got)
	}
	run(t, db, `INSERT INTO books (author_id, isbn, at) VALUES (7, '2', 0), (8, '3', 0), (9, '4', 0)`)
	run(t, db, `INSERT INTO loans (id, isbn, previous) VALUES ('c', '8', NULL), ('d', '9', NULL)`)
	run(t, db, `INSERT INTO loans (id, isbn, previous) VALUES ('e', '1', 'z')`)
	if got := counts(); !slices.Equal(got, []int{3, 2, 1}) {
		t.Errorf("counts %v, want 3, 2 and 1", got)
	}
}
