package duckdbtest

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"

	"github.com/birdtable/go-sql/ddl"
	"github.com/birdtable/go-sql/migrate"
	"github.com/birdtable/go-sql/write"
)

// open is a new DuckDB in memory and its writer.
func open(t *testing.T) (*sql.DB, *write.Writer) {
	t.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	w := write.New(db, write.Options{})
	t.Cleanup(func() {
		if err := errors.Join(w.Close(), db.Close()); err != nil {
			t.Error(err)
		}
	})
	return db, w
}

// count is the one number query answers.
func count(t *testing.T, db *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// What it costs when this fails: a DuckDB database is not upgraded once, in
// order, or a failed upgrade leaves it half changed.
func TestDuckDBIsMigrated(t *testing.T) {
	t.Parallel()
	db, w := open(t)
	steps := []migrate.Step{
		{Version: 1, Statements: []string{`CREATE TABLE a (n INTEGER)`, `INSERT INTO a VALUES (1)`}},
		{Version: 2, Statements: []string{`ALTER TABLE a ADD COLUMN m INTEGER`}},
	}
	run := func(s []migrate.Step) error { return migrate.Run(t.Context(), w, ddl.DuckDB, s) }
	if err := run(steps[:1]); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := run(steps); err != nil {
			t.Fatal(err)
		}
	}
	bad := append(steps, migrate.Step{Version: 3, Statements: []string{
		`ALTER TABLE a ADD COLUMN k INTEGER`, `INSERT INTO a (n) VALUES (2)`, `INSERT INTO nowhere VALUES (1)`,
	}})
	if err := run(bad); err == nil {
		t.Fatal("a step that fails was made")
	}
	if n := count(t, db, `SELECT max(version) FROM migrate_version`); n != 2 {
		t.Errorf("the version is %d, want 2", n)
	}
	if n := count(t, db, `SELECT count(*) FROM a`); n != 1 {
		t.Errorf("a holds %d rows, want 1", n)
	}
	if n := count(t, db, `SELECT count(*) FROM duckdb_columns() WHERE table_name = 'a'`); n != 2 {
		t.Errorf("a has %d columns, want 2", n)
	}
	if err := run(steps[:1]); !errors.Is(err, migrate.ErrNewer) {
		t.Errorf("a database at 2 given 1 step: %v, want ErrNewer", err)
	}
}

// What it costs when this fails: DuckDB's answer to a change a step may want
// has moved, so a step written to the old answer fails, or a way round it is no
// longer needed. refused is a part of DuckDB's error, "" where the form holds.
// breaks, where the form holds a constraint, is a statement the constraint
// must then refuse, so a form DuckDB takes but does not keep is not called
// held.
func TestWhichAlterFormsDuckDBHolds(t *testing.T) {
	t.Parallel()
	for _, form := range []struct{ name, statement, refused, breaks string }{
		{"a column", `ALTER TABLE a ADD COLUMN m INTEGER`, "", ""},
		{"a column with a default", `ALTER TABLE a ADD COLUMN m INTEGER DEFAULT 7`, "", ""},
		{"a column that is NOT NULL", `ALTER TABLE a ADD COLUMN m INTEGER NOT NULL DEFAULT 7`, "", `INSERT INTO a (n, m) VALUES (2, NULL)`},
		{"a column with a CHECK", `ALTER TABLE a ADD COLUMN m INTEGER CHECK (m > 0)`, "CHECK constraints is not supported", ""},
		{"a column with a unique key", `ALTER TABLE a ADD COLUMN m INTEGER UNIQUE`, "", `INSERT INTO a (n, m) VALUES (2, 5), (3, 5)`},
		{"a column that is the primary key", `ALTER TABLE a ADD COLUMN m INTEGER PRIMARY KEY`, "PRIMARY KEY constraints is not supported", ""},
		{"a primary key on a column there", `ALTER TABLE a ADD PRIMARY KEY (n)`, "", `INSERT INTO a (n) VALUES (1)`},
	} {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()
			db, w := open(t)
			err := migrate.Run(t.Context(), w, ddl.DuckDB, []migrate.Step{
				{Version: 1, Statements: []string{`CREATE TABLE a (n INTEGER)`, `INSERT INTO a VALUES (1)`}},
				{Version: 2, Statements: []string{form.statement}},
			})
			t.Logf("%s: DuckDB answers %v", form.statement, err)
			switch {
			case form.refused == "" && err != nil:
				t.Errorf("refused: %v", err)
			case form.refused != "" && (err == nil || !strings.Contains(err.Error(), form.refused)):
				t.Errorf("got %v, want an error saying %q", err, form.refused)
			}
			want := 2
			if err != nil {
				want = 1
			}
			if n := count(t, db, `SELECT max(version) FROM migrate_version`); n != want {
				t.Errorf("the version is %d, want %d", n, want)
			}
			if form.breaks != "" && err == nil {
				if _, err := db.ExecContext(t.Context(), form.breaks); err == nil {
					t.Errorf("%s was taken: DuckDB took the form and does not keep its constraint", form.breaks)
				}
			}
		})
	}
}
