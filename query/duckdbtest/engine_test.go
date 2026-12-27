package duckdbtest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-sql/query"
)

// What it costs when this fails: an answer of more bytes than Limits.Bytes
// reaches Go, or a list, a UNION, a big integer or a list of NULLs or empty
// texts in it counts for less than it holds.
func TestRunRefusesAnAnswerPastTheByteCap(t *testing.T) {
	t.Parallel()
	lim := limits()
	lim.Bytes = 1000
	r := open(t, fixture(t), lim)
	a, err := r.Run(t.Context(), `SELECT repeat('x', 100) FROM range(9)`)
	if err != nil || len(a.Rows) != 9 {
		t.Errorf("nine rows of 100 bytes under a cap of 1000: %d rows (%v), want all nine", len(a.Rows), err)
	}
	for _, q := range []string{
		`SELECT repeat('x', 100) FROM range(20)`,
		`SELECT range(200)`,
		`SELECT union_value(t := repeat('x', 2000000))`,
		`SELECT repeat('9', 20000)::BIGNUM`,
		`SELECT list_resize([NULL::INTEGER], 2000000)`,
		`SELECT list_resize([''], 2000000, '')`,
	} {
		if a, err := r.Run(t.Context(), q); !errors.Is(err, query.ErrTooManyBytes) {
			t.Errorf("%s under a cap of 1000 bytes: %d rows (%v), want ErrTooManyBytes", q, len(a.Rows), err)
		}
	}
	r = open(t, fixture(t), limits())
	q := `SELECT repeat('x', 1048576) FROM range(70)`
	if a, err := r.Run(t.Context(), q); !errors.Is(err, query.ErrTooManyBytes) {
		t.Errorf("%s under the default cap: %d rows (%v), want ErrTooManyBytes", q, len(a.Rows), err)
	}
}

// What it costs when this fails: DuckDB runs a query under its own memory
// default, most of the machine's, and not under Limits.Memory.
func TestRunHoldsDuckDBToTheMemoryLimit(t *testing.T) {
	t.Parallel()
	lim := limits()
	lim.Memory = 16 << 20
	r := open(t, fixture(t), lim)
	q := `SELECT len(list(i)) FROM range(20000000) r(i)`
	if a, err := r.Run(t.Context(), q); err == nil {
		t.Errorf("%s, 160 MB of list under a memory limit of 16 MiB: %v, want DuckDB's refusal", q, a.Rows)
	}
}

// What it costs when this fails: one function call that DuckDB does not
// interrupt holds the runner past Limits.Timeout.
func TestRunStopsOneLongFunctionCallNearTheTimeLimit(t *testing.T) {
	t.Parallel()
	lim := limits()
	lim.Timeout = time.Second
	r := open(t, fixture(t), lim)
	start := time.Now()
	_, err := r.Run(t.Context(), `SELECT levenshtein(repeat('a', 150000), repeat('b', 150000))`)
	took := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("levenshtein of two 150000-byte texts under a 1 s limit: %v, want context.DeadlineExceeded", err)
	}
	if took > lim.Timeout+10*time.Second {
		t.Errorf("Run took %v under a 1 s limit, more than 10 s past it", took)
	}
}

// refusedByName is every function the runner refuses by name: those that
// run SQL given as text, and those that change logging or checkpoint.
func refusedByName() []string {
	return []string{
		"checkpoint", "disable_checkpoint_on_shutdown", "disable_logging", "duckdb_format_sql",
		"duckdb_live_query_metrics", "enable_checkpoint_on_shutdown", "enable_logging",
		"force_checkpoint", "json_execute_serialized_sql", "json_serialize_plan",
		"json_serialize_sql", "query", "query_table", "sql_auto_complete", "sql_tokenize",
		"truncate_duckdb_logs", "write_log",
	}
}

// What it costs when this fails: a SELECT turns logging on, so a later
// query's text is kept where another query reads it, checkpoints the
// read-only file, or runs SQL given as text, which the one-SELECT check never
// parsed, in any spelling or at any depth.
func TestRunRefusesLoggingCheckpointAndSQLTextFunctionsByName(t *testing.T) {
	t.Parallel()
	path := fixture(t)
	before := sum(t, path)
	r := open(t, path, limits())
	var qs []string
	for _, name := range refusedByName() {
		qs = append(qs,
			`SELECT * FROM `+name+`()`,
			`SELECT * FROM main.`+strings.ToUpper(name)+`()`,
			`WITH c AS (SELECT * FROM (SELECT 1 FROM `+name+`())) SELECT * FROM c`,
			`SELECT (SELECT count(*) FROM `+name+`('SELECT 1'))`,
		)
	}
	qs = append(qs,
		`SELECT * FROM query('SELECT * FROM enable_logging()')`,
		`SELECT * FROM json_execute_serialized_sql(json_serialize_sql('SELECT * FROM checkpoint()'))`,
		`SELECT * FROM t WHERE id IN (SELECT * FROM query('SELECT 1'))`,
	)
	for _, q := range qs {
		if a, err := r.Run(t.Context(), q); !errors.Is(err, query.ErrNotOneSelect) {
			t.Errorf("%s: %v (%v), want ErrNotOneSelect", q, a.Rows, err)
		}
		if err := query.OneSelect(t.Context(), q); !errors.Is(err, query.ErrNotOneSelect) {
			t.Errorf("%s: OneSelect gives %v, want ErrNotOneSelect", q, err)
		}
	}
	one(t, r, `SELECT 42`)
	a, err := r.Run(t.Context(), `SELECT count(*) FROM duckdb_logs`)
	if err != nil {
		t.Fatalf("duckdb_logs, which this DuckDB has: %v", err)
	}
	if fmt.Sprint(a.Rows) != "[[0]]" {
		t.Errorf("duckdb_logs holds %v rows after a query, want none", a.Rows)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if sum(t, path) != before {
		t.Error("the database file changed")
	}
}

// What it costs when this fails: a function of a new DuckDB runs SQL given as
// text, logs or checkpoints, and the runner lets it through; or a name the
// runner refuses is no function of this DuckDB's, so its refusal guards
// nothing.
func TestEveryFunctionThatRunsSQLTextIsListed(t *testing.T) {
	t.Parallel()
	r := open(t, fixture(t), limits())
	a, err := r.Run(t.Context(), `SELECT DISTINCT function_name FROM duckdb_functions()
		WHERE regexp_matches(lower(function_name), 'sql|query|exec|log|checkpoint|plan|serial') ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range a.Rows {
		got = append(got, fmt.Sprint(row[0]))
	}
	// Each name the pattern finds is refused, or taken for the reason beside it.
	taken := map[string]string{
		"current_catalog":          "returns the catalog's name",
		"current_query":            "returns the text of the query that calls it",
		"current_query_id":         "returns the number of the query that calls it",
		"duckdb_log_contexts":      "reads the log, which stays off",
		"duckdb_logs":              "reads the log, which stays off",
		"duckdb_logs_parsed":       "reads the log, which stays off",
		"json_deserialize_sql":     "turns a parse back into text, and runs nothing",
		"log":                      "the logarithm",
		"log10":                    "the logarithm",
		"log2":                     "the logarithm",
		"parse_duckdb_log_message": "parses a log line handed to it",
	}
	want := refusedByName()
	for name := range taken {
		want = append(want, name)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("functions whose names match sql, query, exec, log, checkpoint, plan or serial:\n got %q\nwant %q", got, want)
	}
}

// What it costs when this fails: a file in SQLite's format is opened
// through the sqlite extension, loaded or fetched while DuckDB opens it.
func TestOpenRefusesASQLiteFile(t *testing.T) {
	t.Parallel()
	r, err := query.Open(t.Context(), legacyFile(t), limits())
	if err == nil {
		t.Error("opened a file in SQLite's format")
		if err := r.Close(); err != nil {
			t.Error(err)
		}
		return
	}
	if !strings.Contains(err.Error(), "Loading external extensions is disabled through configuration") {
		t.Errorf("Open of a SQLite file: %v, want DuckDB's refusal to load an extension", err)
	}
}

// What it costs when this fails: the row above passes on the settings'
// account when DuckDB would refuse the file without them. With access_mode
// alone it reaches for the sqlite extension, from an empty local repository
// so that nothing comes from the network, and fails another way.
func TestWithoutTheSettingsASQLiteFileReachesForTheExtension(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("duckdb", legacyFile(t)+"?access_mode=READ_ONLY&extension_directory="+
		url.QueryEscape(t.TempDir())+"&custom_extension_repository="+url.QueryEscape(t.TempDir()))
	if err == nil {
		err = db.PingContext(t.Context())
		if cerr := db.Close(); cerr != nil {
			t.Error(cerr)
		}
	}
	if err == nil || !strings.Contains(err.Error(), `Failed to install local extension "sqlite_scanner"`) {
		t.Errorf("open with access_mode alone: %v, want DuckDB's try to install sqlite_scanner", err)
	}
}

// legacyFile is a file whose first bytes are SQLite's. Its name does not
// hold the word, and the row above asserts DuckDB's text, not the path.
func legacyFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy.db")
	head := append([]byte("SQLite format 3\x00"), make([]byte, 4080)...)
	if err := os.WriteFile(path, head, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// stored makes a DuckDB file holding what stmts make, and closes it.
func stored(t *testing.T, stmts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stored.db")
	db, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// What it costs when this fails: a view, a macro or a generated column
// stored in the file runs SQL given as text, logs or checkpoints when a
// SELECT names it, past the refusal by name that reads only the query.
func TestOpenRefusesAFileWhoseStoredDefinitionsCallARefusedFunction(t *testing.T) {
	t.Parallel()
	refusedBody := ` AS SELECT * FROM query('SELECT 1') UNION ALL SELECT 2`
	files := map[string][]string{
		"view of query":   {`CREATE VIEW vq AS SELECT * FROM query('SELECT 42 AS x')`},
		"table macro":     {`CREATE MACRO lg() AS TABLE SELECT * FROM enable_logging()`},
		"view checkpoint": {`CREATE VIEW vck AS SELECT * FROM checkpoint()`},
		"view of a view": {
			`CREATE VIEW inner_v AS SELECT * FROM query('SELECT 1 AS x')`,
			`CREATE VIEW outer_v AS SELECT * FROM inner_v`,
		},
		"scalar macro":           {`CREATE MACRO m() AS (SELECT count(*) FROM query('SELECT 1'))`},
		"name that hides the AS": {`CREATE VIEW "x AS SELECT 1 --" AS SELECT * FROM query('SELECT 1')`},
		"name that hides the AS before dotless i letters": {
			`CREATE VIEW "AS SELECT 1 --ıı" AS SELECT * FROM query('SELECT 42 AS x')`,
		},
		"generated column of json_serialize_plan": {
			`CREATE TABLE g (a INTEGER, b VARCHAR AS (json_serialize_plan('SELECT 1')))`,
		},
		"generated column of write_log": {`CREATE TABLE g (a INTEGER, b VARCHAR AS (write_log('x')))`},
		"last of many views":            append(plainViews(40), `CREATE VIEW vq AS SELECT * FROM query('SELECT 1')`),
		"behind a hundred ASes in a name": {
			`CREATE VIEW "` + strings.Repeat("as ", 100) + `" AS SELECT * FROM query('SELECT 1')`,
		},
	}
	for _, letter := range letters() {
		files["view named with "+letter] = []string{`CREATE VIEW "` + strings.Repeat(letter, 20) + `"` + refusedBody}
	}
	for name, stmts := range files {
		if r, err := query.Open(t.Context(), stored(t, stmts...), limits()); !errors.Is(err, query.ErrNotOneSelect) {
			t.Errorf("%s: Open = %v, want ErrNotOneSelect", name, err)
			if err == nil {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			}
		}
	}
	r := open(t, stored(t, `CREATE VIEW ok AS SELECT 1 AS x`, `CREATE MACRO add1(a) AS a + 1`,
		`CREATE TABLE g (a INTEGER, b INTEGER AS (a + 1))`, `INSERT INTO g (a) VALUES (1)`), limits())
	if got := one(t, r, `SELECT add1(x) + b FROM ok, g`); fmt.Sprint(got) != "4" {
		t.Errorf("a file of a plain view, macro and generated column answers %v, want 4", got)
	}
	r = open(t, stored(t, `CREATE TABLE atlas (n INTEGER)`, `INSERT INTO atlas VALUES (5)`, `CREATE VIEW maps AS SELECT n FROM atlas`), limits())
	if got := one(t, r, `SELECT n FROM maps`); fmt.Sprint(got) != "5" {
		t.Errorf("a file of a plain view of a table whose name ends in as answers %v, want 5", got)
	}
	for _, letter := range letters() {
		name := strings.Repeat(letter, 20)
		r := open(t, stored(t, `CREATE VIEW "`+name+`" AS SELECT 1 AS x`), limits())
		if got := one(t, r, `SELECT x FROM "`+name+`"`); fmt.Sprint(got) != "1" {
			t.Errorf("a file of a plain view named with %s answers %v, want 1", letter, got)
		}
	}
	r = open(t, stored(t, append(plainViews(40), `CREATE VIEW "`+strings.Repeat("as ", 100)+`" AS SELECT 7 AS x`)...), limits())
	if got := one(t, r, `SELECT v39.x + w.x FROM v39, "`+strings.Repeat("as ", 100)+`" AS w`); fmt.Sprint(got) != "46" {
		t.Errorf("a file of 41 plain views, one named with a hundred ASes, answers %v, want 46", got)
	}
	for name, text := range map[string]string{
		"50 turned a letters":                 strings.Repeat("ɐ", 50),
		"20,000 letters, which goes in alone": strings.Repeat("x", 20_000),
	} {
		r := open(t, stored(t, `CREATE VIEW v AS SELECT '`+text+`' AS x`), limits())
		if got := one(t, r, `SELECT x FROM v`); got != text {
			t.Errorf("a file of a plain view of %s does not answer them", name)
		}
	}
}

// What it costs when this fails: DuckDB has started to keep a macro's default
// as an expression, which Open would have to check as it checks a definition.
// The pinned DuckDB runs the default once, when the macro is made, and stores
// its value, or refuses the macro. A default stands in no column of
// duckdb_functions(), so it is read where DuckDB shows it: in its error for a
// call that no form of the macro takes, from the file closed and opened again.
func TestDuckDBStoresAMacrosDefaultAsItsValue(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ def, call, value string }{
		{`json_serialize_sql('SELECT 1')`, "json_serialize_sql", "SELECT_NODE"},
		{`upper('kept')`, "upper", "KEPT"},
		// DuckDB's page on CREATE MACRO names this one as not run when the
		// macro is made.
		{`CURRENT_SCHEMA`, "current_schema", "main"},
	} {
		for form, body := range map[string]string{"SELECT m(1, 2)": `a`, "SELECT * FROM m(1, 2)": `TABLE SELECT a`} {
			r := open(t, stored(t, `CREATE MACRO m(a := `+c.def+`) AS `+body), limits())
			_, err := r.Run(t.Context(), form)
			if err == nil {
				t.Errorf("%s of a default %s: DuckDB takes two arguments for one", form, c.def)
				continue
			}
			_, shown, ok := strings.Cut(err.Error(), "a := ")
			if !ok {
				t.Errorf("%s of a default %s: DuckDB's error shows no default: %v", form, c.def, err)
				continue
			}
			t.Logf("%s of a default %s: DuckDB shows a := %s", form, c.def, shown)
			if strings.Contains(strings.ToLower(shown), c.call) || !strings.Contains(shown, c.value) {
				t.Errorf("%s: DuckDB stores the default %s as %s, want its value, which holds %s", form, c.def, shown, c.value)
			}
		}
	}
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, def := range []string{`random()`, `(SELECT 1)`} {
		if _, err := db.ExecContext(t.Context(), `CREATE MACRO m(a := `+def+`) AS a`); err == nil || !strings.Contains(err.Error(), "Default value") {
			t.Errorf("a macro of the default %s: %v, want DuckDB to refuse the default", def, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// plainViews makes n views, v0 and on, each of its own number as x.
func plainViews(n int) []string {
	stmts := make([]string, n)
	for i := range stmts {
		stmts[i] = fmt.Sprintf(`CREATE VIEW v%d AS SELECT %d AS x`, i, i)
	}
	return stmts
}

// letters change their length in bytes when Go upper-cases them: the
// dotless i and the long s to one byte, the turned a to three.
func letters() []string { return []string{"ı", "ſ", "ɐ"} }

// What it costs when this fails: a second Runner on a file answers while
// the first lives, so two runners share one database and its lockdown.
func TestASecondOpenOfAFileFailsWhileTheFirstLives(t *testing.T) {
	t.Parallel()
	path := fixture(t)
	r := open(t, path, limits())
	if r2, err := query.Open(t.Context(), path, limits()); err == nil {
		t.Error("a second Open of the file answered while the first lives")
		if err := r2.Close(); err != nil {
			t.Error(err)
		}
	}
	if got := one(t, r, `SELECT count(*) FROM t`); fmt.Sprint(got) != "5" {
		t.Errorf("the first runner counts %v rows, want 5", got)
	}
}
