package duckdbtest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "github.com/duckdb/duckdb-go/v2"

	"github.com/birdtable/go-sql/query"
)

// limits are the runner's limits in these tests but where one says.
func limits() query.Limits {
	return query.Limits{Rows: 100, Timeout: time.Minute, Memory: 256 << 20, Threads: 1}
}

// fixture makes a DuckDB file of table t, five rows, and sequence s, and
// closes it, so the runner opens it alone. It gives the file's path.
func fixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.db")
	db, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE t (n INTEGER, label VARCHAR)`,
		`INSERT INTO t SELECT i, 'row ' || i FROM range(5) r(i)`,
		`CREATE SEQUENCE s`,
		`CHECKPOINT`,
	} {
		if _, err := db.ExecContext(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// open is the runner on path with lim, closed when the test ends.
func open(t *testing.T, path string, lim query.Limits) *query.Runner {
	t.Helper()
	r, err := query.Open(t.Context(), path, lim)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

// sum is the sha256 of the file at path.
func sum(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

// one is the single value of r's answer to q.
func one(t *testing.T, r *query.Runner, q string, args ...any) any {
	t.Helper()
	a, err := r.Run(t.Context(), q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	if len(a.Rows) != 1 || len(a.Rows[0]) != 1 {
		t.Fatalf("%s: %d rows, want one value", q, len(a.Rows))
	}
	return a.Rows[0][0]
}

// What it costs when this fails: a hostile value changes what the query
// does, so it went into the text and not in as a bound value.
func TestRunTakesValuesOnlyAsBoundValues(t *testing.T) {
	t.Parallel()
	r := open(t, fixture(t), limits())
	if got := one(t, r, `SELECT n FROM t WHERE label = ?`, "row 3"); fmt.Sprint(got) != "3" {
		t.Errorf("label row 3 is n %v, want 3", got)
	}
	for _, hostile := range []string{"row 3' OR '1'='1", "row 3'; DELETE FROM t; --", "row 3\n; SELECT 1", `row 3" --`} {
		a, err := r.Run(t.Context(), `SELECT n FROM t WHERE label = ?`, hostile)
		if err != nil || len(a.Rows) != 0 {
			t.Errorf("label %q: %d rows (%v), want none", hostile, len(a.Rows), err)
		}
		if got := one(t, r, `SELECT ? AS v`, hostile); fmt.Sprint(got) != hostile {
			t.Errorf("value %q came back as %q", hostile, got)
		}
	}
}

// What it costs when this fails: one of DuckDB's lockdown settings is not in
// force on the database the runner answers from.
func TestOpenLeavesEverySettingLockedDown(t *testing.T) {
	t.Parallel()
	r := open(t, fixture(t), limits())
	for name, want := range map[string]string{
		// disabled_filesystems reads back empty whatever it holds: the
		// local file reads of TestEachRefusalChangesNothing hold it.
		"access_mode":                  "read_only",
		"enable_external_access":       "false",
		"autoload_known_extensions":    "false",
		"autoinstall_known_extensions": "false",
		"allow_community_extensions":   "false",
		"allow_unsigned_extensions":    "false",
		"threads":                      "1",
		"lock_configuration":           "true",
	} {
		got := one(t, r, `SELECT value FROM duckdb_settings() WHERE name = ?`, name)
		if s, _ := got.(string); strings.ToLower(s) != want {
			t.Errorf("%s is %v, want %s", name, got, want)
		}
	}
}

// What it costs when this fails: a query the runner should refuse wrote to
// the database, read a file or the network, loaded an extension or changed
// a setting.
func TestEachRefusalChangesNothing(t *testing.T) {
	t.Parallel()
	path := fixture(t)
	dir := filepath.Dir(path)
	csv := filepath.Join(dir, "outside.csv")
	if err := os.WriteFile(csv, []byte("a\n1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.csv")
	before := sum(t, path)
	r := open(t, path, limits())
	// says is DuckDB's own refusal, for a query that is one SELECT and so
	// reaches DuckDB: pinning it shows which lockdown setting refused it.
	// Where says is empty the runner refuses first, with ErrNotOneSelect.
	for _, c := range []struct{ why, q, says string }{
		{"a write", `INSERT INTO t VALUES (9, 'nine')`, ""},
		{"a write", `UPDATE t SET n = 9`, ""},
		{"a write in a SELECT", `SELECT nextval('s')`, ""},
		{"a write in a SELECT", `SELECT setval('s', 7)`, ""},
		{"a file read", `SELECT * FROM read_csv('` + csv + `')`, "LocalFileSystem has been disabled"},
		{"a file write", `COPY t TO '` + out + `'`, ""},
		// No httpfs is loaded or loadable, so DuckDB takes the URL for a
		// local path, which the disabled LocalFileSystem refuses.
		{"a network read", `SELECT * FROM read_csv('https://example.com/a.csv')`, "LocalFileSystem has been disabled"},
		// getenv is the DuckDB shell's alone: should the library gain it,
		// this goes red, and the environment's secrets want a refusal.
		{"an environment read", `SELECT getenv('HOME')`, "getenv does not exist"},
		{"an extension load", `LOAD httpfs`, ""},
		{"an extension install", `INSTALL httpfs`, ""},
		{"an extension autoload", `SELECT * FROM sqlite_scan('` + path + `', 't')`, `"sqlite_scan" is not in the catalog`},
		{"a settings change", `SET threads = 4`, ""},
		{"a settings change", `RESET threads`, ""},
		{"a settings change", `PRAGMA threads = 4`, ""},
		{"an attach", `ATTACH ':memory:' AS m`, ""},
		{"a second statement", `SELECT 1; SELECT 2`, ""},
		{"a second statement", `SELECT 1; DELETE FROM t`, ""},
		{"a second statement", `DELETE FROM t; SELECT 1`, ""},
		{"no statement", ``, ""},
	} {
		_, err := r.Run(t.Context(), c.q)
		switch {
		case err == nil:
			t.Errorf("%s, %q: answered, want refused", c.why, c.q)
		case c.says == "" && !errors.Is(err, query.ErrNotOneSelect):
			t.Errorf("%s, %q: %v, want ErrNotOneSelect", c.why, c.q, err)
		case c.says != "" && !strings.Contains(err.Error(), c.says):
			t.Errorf("%s, %q: %v, want DuckDB's %q", c.why, c.q, err, c.says)
		}
		if err := query.OneSelect(t.Context(), c.q); c.says == "" && !errors.Is(err, query.ErrNotOneSelect) {
			t.Errorf("%s, %q: OneSelect gives %v, want ErrNotOneSelect", c.why, c.q, err)
		}
	}
	if got := one(t, r, `SELECT count(*) FROM t`); fmt.Sprint(got) != "5" {
		t.Errorf("t holds %v rows, want 5", got)
	}
	if got := one(t, r, `SELECT current_setting('threads')`); fmt.Sprint(got) != "1" {
		t.Errorf("threads is %v, want 1", got)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("COPY made %s: %v", out, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if sum(t, path) != before {
		t.Error("the database file changed")
	}
}

// openConn is the connection Open made for r. A query on it goes past the
// runner's own check, so what refuses it is DuckDB's lockdown alone.
func openConn(t *testing.T, r *query.Runner) *sql.Conn {
	t.Helper()
	field := reflect.ValueOf(r).Elem().FieldByName("conn")
	if !field.IsValid() {
		t.Fatal("a Runner has no field conn")
	}
	conn, ok := reflect.TypeAssert[*sql.Conn](reflect.NewAt(field.Type(), field.Addr().UnsafePointer()).Elem())
	if !ok {
		t.Fatalf("a Runner's conn is a %s, want a *sql.Conn", field.Type())
	}
	return conn
}

// What it costs when this fails: read only does not hold by itself, so a
// write that the runner's own check let through would change the file.
func TestReadOnlyHoldsPastTheRunnersCheck(t *testing.T) {
	t.Parallel()
	path := fixture(t)
	before := sum(t, path)
	r := open(t, path, limits())
	conn := openConn(t, r)
	for _, q := range []string{`SELECT nextval('s')`, `SELECT setval('s', 7)`} {
		var n int64
		if err := conn.QueryRowContext(t.Context(), q).Scan(&n); err == nil || !strings.Contains(err.Error(), "attached in read-only mode") {
			t.Errorf("%s: %d (%v), want DuckDB's %q", q, n, err, "attached in read-only mode")
		}
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if sum(t, path) != before {
		t.Error("the database file changed")
	}
}

// What it costs when this fails: an answer past the cap is read whole, or
// handed back cut short as if it were all.
func TestRunRefusesAnAnswerPastTheRowCap(t *testing.T) {
	t.Parallel()
	lim := limits()
	lim.Rows = 4
	r := open(t, fixture(t), lim)
	if _, err := r.Run(t.Context(), `SELECT n FROM t`); !errors.Is(err, query.ErrTooManyRows) {
		t.Errorf("five rows past a cap of four: %v, want ErrTooManyRows", err)
	}
	a, err := r.Run(t.Context(), `SELECT n FROM t ORDER BY n LIMIT 4`)
	if err != nil || len(a.Rows) != 4 || len(a.Columns) != 1 || a.Columns[0] != "n" {
		t.Errorf("four rows at a cap of four: %d rows of %v (%v)", len(a.Rows), a.Columns, err)
	}
}

// What it costs when this fails: a query runs on past the time limit, or
// the runner answers nothing after one did.
func TestRunRefusesAQueryPastTheTimeLimit(t *testing.T) {
	t.Parallel()
	lim := limits()
	lim.Timeout = time.Second
	r := open(t, fixture(t), lim)
	// One range, streamed into a count: it holds next to no memory, so it
	// runs until it is stopped. A cross join would spill past memory_limit
	// and be refused at the disabled LocalFileSystem first.
	_, err := r.Run(t.Context(), `SELECT count(*) FROM range(9223372036854775807)`)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("an endless query: %v, want context.DeadlineExceeded", err)
	}
	if got := one(t, r, `SELECT count(*) FROM t`); fmt.Sprint(got) != "5" {
		t.Errorf("after the timeout t holds %v rows, want 5", got)
	}
}

// What it costs when this fails: Open of a path with no database makes one,
// or answers from an empty one.
func TestOpenRefusesAMissingFileAndMakesNone(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "missing.db")
	if r, err := query.Open(t.Context(), path, limits()); err == nil {
		t.Error("opened a database that is not there")
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Open made %s: %v", path, err)
	}
}

// What it costs when this fails: the runner answers from a database the
// program also holds open to write, so its lockdown is not the database's.
func TestOpenRefusesAFileOpenToWrite(t *testing.T) {
	t.Parallel()
	path := fixture(t)
	w, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := w.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r, err := query.Open(t.Context(), path, limits()); err == nil {
		t.Error("opened a database the program holds open to write")
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}
	if _, err := w.ExecContext(t.Context(), `INSERT INTO t VALUES (5, 'row 5')`); err != nil {
		t.Errorf("the writer after the refused Open: %v", err)
	}
}

// guardInputs are queries of every kind the runner's guards judge, one or
// more a guard, and of every form that only reads.
func guardInputs() []string {
	qs := []string{
		`SELECT 42`,
		`SELECT n, label FROM t WHERE n > ? ORDER BY n`,
		`WITH c AS (SELECT * FROM t) SELECT count(*) FROM c`,
		`SELECT nextval('s')`,
		`SELECT * FROM read_csv('outside.csv')`,
		`SELECT (n + 1) FROM t`,
		`INSERT INTO t VALUES (9, 'nine')`,
		`UPDATE t SET n = 9`,
		`COPY t TO 'out.csv'`,
		`LOAD httpfs`,
		`INSTALL httpfs`,
		`SET threads = 4`,
		`RESET threads`,
		`PRAGMA threads = 4`,
		`ATTACH ':memory:' AS m`,
		`SELECT 1; SELECT 2`,
		`SELECT 1; DELETE FROM t`,
		`DELETE FROM t; SELECT 1`,
		`SELECT (1); DELETE FROM t; SELECT (1)`,
		`SELECT`,
		`not sql`,
		``,
	}
	for _, name := range refusedByName() {
		qs = append(qs,
			`SELECT * FROM `+name+`()`,
			`SELECT * FROM main.`+strings.ToUpper(name)+`()`,
			`SELECT (SELECT count(*) FROM `+name+`('SELECT 1'))`,
		)
	}
	qs = append(qs, reading()...)
	for _, w := range writes("out.csv") {
		for _, q := range placed(w.sql) {
			qs = append(qs, q)
		}
	}
	return qs
}

// What it costs when this fails: a caller that vets a query with OneSelect
// is told it is one SELECT where Run would refuse it, or refused where Run
// would take it, so what it vetted is not what Run checks.
func TestOneSelectAgreesWithRunOnEveryGuardInput(t *testing.T) {
	t.Parallel()
	path := fixture(t)
	r := open(t, path, limits())
	for _, q := range guardInputs() {
		_, errRun := r.Run(t.Context(), q, 1)
		errOne := query.OneSelect(t.Context(), q)
		refused := errors.Is(errRun, query.ErrNotOneSelect)
		switch {
		case refused && errOne == nil:
			t.Errorf("%q: Run refuses it (%v) and OneSelect takes it", q, errRun)
		case !refused && errOne != nil:
			t.Errorf("%q: OneSelect refuses it (%v) and Run does not (%v)", q, errOne, errRun)
		case refused && errOne.Error() != errRun.Error():
			t.Errorf("%q: OneSelect gives %q and Run %q, want one error", q, errOne, errRun)
		}
	}
}

// What it costs when this fails: a scalar macro's body, vetted in the wrap
// OneSelect's doc gives, closes the parenthesis and adds a statement that
// the macro's CREATE would run.
func TestOneSelectRefusesAMacroBodyThatAddsAStatement(t *testing.T) {
	t.Parallel()
	wrap := func(body string) string { return "SELECT (" + body + ")" }
	for _, body := range []string{`a + 1`, `CASE WHEN a > 0 THEN 'yes' ELSE 'no' END`, `(SELECT max(n) FROM t)`} {
		if err := query.OneSelect(t.Context(), wrap(body)); err != nil {
			t.Errorf("body %q: %v, want it taken", body, err)
		}
	}
	for _, body := range []string{
		`1); DELETE FROM t; SELECT (1`,
		`1); SELECT (2`,
		`1); ATTACH ':memory:' AS m; SELECT (1`,
		`1); SET threads = 4; --`,
		`1), (SELECT count(*) FROM query('SELECT 1')`,
	} {
		if err := query.OneSelect(t.Context(), wrap(body)); !errors.Is(err, query.ErrNotOneSelect) {
			t.Errorf("body %q: %v, want ErrNotOneSelect", body, err)
		}
	}
}

// What it costs when this fails: a vet whose caller's deadline has passed
// opens a database and parses on as if it had none.
func TestOneSelectStopsAtTheCallersDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if err := query.OneSelect(ctx, `SELECT 1`); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("OneSelect past its deadline: %v, want context.DeadlineExceeded", err)
	}
}

// What it costs when this fails: a short time for queries fails the open of a
// file that takes longer, or the opening's time is not the one that holds.
func TestOpenTimeoutIsTheOpeningsTimeAndTimeoutTheQuerys(t *testing.T) {
	t.Parallel()
	path := fixture(t)

	lim := limits()
	lim.Timeout, lim.OpenTimeout = time.Nanosecond, time.Hour
	if _, err := open(t, path, lim).Run(t.Context(), `SELECT 1`); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run under a Timeout of 1ns: %v, want context.DeadlineExceeded", err)
	}

	for name, lim := range map[string]query.Limits{
		"OpenTimeout 1ns": {Rows: 1, Timeout: time.Hour, OpenTimeout: time.Nanosecond, Memory: 256 << 20, Threads: 1},
		// As before OpenTimeout: the check of the definitions is under Timeout.
		"no OpenTimeout, Timeout 1ns": {Rows: 1, Timeout: time.Nanosecond, Memory: 256 << 20, Threads: 1},
	} {
		r, err := query.Open(t.Context(), path, lim)
		if r != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: Open = %v, %v, want no Runner and context.DeadlineExceeded", name, r, err)
		}
	}
}

// What it costs when this fails: a caller cannot end an opening before its
// OpenTimeout does.
func TestTheCallersContextEndsAnOpeningSooner(t *testing.T) {
	t.Parallel()
	lim := limits()
	lim.OpenTimeout = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r, err := query.Open(ctx, fixture(t), lim)
	if r != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("Open = %v, %v, want no Runner and context.Canceled", r, err)
	}
}

// What it costs when this fails: the Runner holds on to the opening's context,
// which is cancelled when Open returns, and answers nothing.
func TestARunnerAnswersAfterItsOpeningsContextIsCancelled(t *testing.T) {
	t.Parallel()
	lim := limits()
	lim.OpenTimeout = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	r, err := query.Open(ctx, fixture(t), lim)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	if got := fmt.Sprint(one(t, r, `SELECT count(*) FROM t`)); got != "5" {
		t.Errorf("count = %s, want 5", got)
	}
}

// What it costs when this fails: a file Open refuses is opened when the
// opening has a time of its own.
func TestOpenTimeoutChangesNoRefusalOfAFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "view.db")
	db, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`CREATE VIEW v AS SELECT * FROM query('SELECT 1')`, `CHECKPOINT`} {
		if _, err := db.ExecContext(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, openTimeout := range []time.Duration{0, time.Hour} {
		lim := limits()
		lim.OpenTimeout = openTimeout
		r, err := query.Open(t.Context(), path, lim)
		if r != nil || !errors.Is(err, query.ErrNotOneSelect) {
			t.Errorf("OpenTimeout %v: Open = %v, %v, want no Runner and ErrNotOneSelect", openTimeout, r, err)
		}
	}
}
