package migrate_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/birdtable/go-sql/ddl"
	"github.com/birdtable/go-sql/migrate"
	"github.com/birdtable/go-sql/write"
)

// open is a new database file and its writer.
func open(t *testing.T) (*sql.DB, *write.Writer) {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "steps.db"))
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

// steps are three changes, none of which can be made twice.
func steps() []migrate.Step {
	return []migrate.Step{
		{Version: 1, Statements: []string{`CREATE TABLE a (n INTEGER)`, `INSERT INTO a VALUES (1)`}},
		{Version: 2, Statements: []string{`ALTER TABLE a ADD COLUMN m INTEGER`}},
		{Version: 3, Statements: []string{`CREATE TABLE b (n INTEGER)`}},
	}
}

// run is Run, which must succeed.
func run(t *testing.T, w *write.Writer, s []migrate.Step) {
	t.Helper()
	if err := migrate.Run(t.Context(), w, ddl.SQLite, s); err != nil {
		t.Fatal(err)
	}
}

// state is the database's schema, its rows of a and the versions it holds.
func state(t *testing.T, db *sql.DB) []string {
	t.Helper()
	var out []string
	for _, query := range []string{
		`SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY name`,
		`SELECT 'a row ' || n FROM a`,
		`SELECT 'version ' || version FROM migrate_version ORDER BY version`,
	} {
		out = append(out, column(t, db, query)...)
	}
	return out
}

// column is the one column query answers, a string a row.
func column(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Error(err)
		}
	}()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// has says whether the database holds version v.
func has(t *testing.T, db *sql.DB, v int) bool {
	t.Helper()
	return slices.Contains(state(t, db), "version "+strconv.Itoa(v))
}

// What it costs when this fails: a new install lacks a table or a column.
func TestRunGivesAFreshDatabaseEveryStep(t *testing.T) {
	t.Parallel()
	db, w := open(t)
	run(t, w, steps())
	for v := 1; v <= 3; v++ {
		if !has(t, db, v) {
			t.Errorf("no version %d: %q", v, state(t, db))
		}
	}
	if _, err := db.ExecContext(t.Context(), `SELECT a.m, b.n FROM a, b`); err != nil {
		t.Error(err)
	}
}

// What it costs when this fails: an upgrade makes a change again, or skips one.
func TestRunMakesOnlyTheStepsPastTheDatabasesVersion(t *testing.T) {
	t.Parallel()
	db, w := open(t)
	run(t, w, steps()[:1])
	run(t, w, steps())
	if _, err := db.ExecContext(t.Context(), `SELECT a.m, b.n FROM a, b`); err != nil {
		t.Error(err)
	}
	if !has(t, db, 3) {
		t.Errorf("no version 3: %q", state(t, db))
	}
}

// What it costs when this fails: a failed upgrade leaves a database no version
// of the program can read.
func TestAFailedStepLeavesTheVersionAndTablesAsTheyWere(t *testing.T) {
	t.Parallel()
	db, w := open(t)
	run(t, w, steps()[:1])
	before := state(t, db)
	bad := append(steps()[:1], migrate.Step{Version: 2, Statements: []string{
		`ALTER TABLE a ADD COLUMN m INTEGER`, `INSERT INTO a (n) VALUES (2)`, `INSERT INTO nowhere VALUES (1)`,
	}})
	if err := migrate.Run(t.Context(), w, ddl.SQLite, bad); err == nil {
		t.Fatal("a step that fails was made")
	}
	if after := state(t, db); !slices.Equal(before, after) {
		t.Errorf("the database changed:\n%q\n%q", before, after)
	}
}

// What it costs when this fails: an old program writes to tables it does not
// know.
func TestRunRefusesANewerDatabase(t *testing.T) {
	t.Parallel()
	db, w := open(t)
	run(t, w, steps())
	before := state(t, db)
	err := migrate.Run(t.Context(), w, ddl.SQLite, steps()[:2])
	if !errors.Is(err, migrate.ErrNewer) {
		t.Errorf("a database at 3 given 2 steps: %v, want ErrNewer", err)
	}
	// The error says what the program is told, once: ErrNewer's words, then the versions.
	if want := migrate.ErrNewer.Error() + ": it is at version 3 and the last step is 2"; err == nil || err.Error() != want {
		t.Errorf("the error reads %v, want %q", err, want)
	}
	if after := state(t, db); !slices.Equal(before, after) {
		t.Errorf("the database changed:\n%q\n%q", before, after)
	}
}

// What it costs when this fails: a program cannot be started twice.
func TestRunningTwiceChangesNothing(t *testing.T) {
	t.Parallel()
	db, w := open(t)
	run(t, w, steps())
	before := state(t, db)
	run(t, w, steps())
	if after := state(t, db); !slices.Equal(before, after) {
		t.Errorf("the database changed:\n%q\n%q", before, after)
	}
}

// What it costs when this fails: a list with a version missing or given twice
// is half made before anyone sees it.
func TestRunRefusesStepsOutOfOrderBeforeAnythingRuns(t *testing.T) {
	t.Parallel()
	db, w := open(t)
	s := steps()
	for why, bad := range map[string][]migrate.Step{
		"a gap":           {s[0], s[2]},
		"a repeat":        {s[0], s[0]},
		"a start past 1":  {s[1], s[2]},
		"a start under 1": {{Version: 0}},
	} {
		if err := migrate.Run(t.Context(), w, ddl.SQLite, bad); err == nil {
			t.Errorf("%s was taken", why)
		}
	}
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_master`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d objects were made (%v), want 0", n, err)
	}
}
