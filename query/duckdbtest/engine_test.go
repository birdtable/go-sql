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
		`SELECT list_resize([''], 2000000)`,
	} {
		if a, err := r.Run(t.Context(), q); !errors.Is(err, query.ErrTooManyBytes) {
			t.Errorf("%s under a cap of 1000 bytes: %d rows (%v), want ErrTooManyBytes", q, len(a.Rows), err)
		}
	}
	r = open(t, fixture(t), limits())
	q := `SELECT repeat('x', 1024) FROM range(70000)`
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
		"checkpoint", "disable_logging", "enable_logging", "force_checkpoint",
		"json_execute_serialized_sql", "query", "query_table", "truncate_duckdb_logs",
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
		WHERE regexp_matches(lower(function_name), 'sql|query|exec|log|checkpoint') ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range a.Rows {
		got = append(got, fmt.Sprint(row[0]))
	}
	// Each name the pattern finds is refused, or taken for the reason beside it.
	taken := map[string]string{
		"current_query":        "returns the text of the query that calls it",
		"duckdb_log_contexts":  "reads the log, which stays off",
		"duckdb_logs":          "reads the log, which stays off",
		"json_deserialize_sql": "turns a parse back into text, and runs nothing",
		"json_serialize_sql":   "parses, and runs nothing",
		"log":                  "the logarithm",
		"log10":                "the logarithm",
		"log2":                 "the logarithm",
		"sql_auto_complete":    "suggests text, and runs nothing",
	}
	want := refusedByName()
	for name := range taken {
		want = append(want, name)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("functions whose names match sql, query, exec, log or checkpoint:\n got %q\nwant %q", got, want)
	}
}

// What it costs when this fails: a file in SQLite's format is opened
// through the sqlite extension, loaded or fetched while DuckDB opens it.
func TestOpenRefusesASQLiteFile(t *testing.T) {
	t.Parallel()
	path := sqliteFile(t)
	r, err := query.Open(t.Context(), path, limits())
	if err == nil {
		t.Error("opened a file in SQLite's format")
		if err := r.Close(); err != nil {
			t.Error(err)
		}
		return
	}
	t.Logf("Open with the settings: %v", err)
	if !strings.Contains(strings.ToLower(err.Error()), "sqlite") {
		t.Errorf("Open of a SQLite file: %v, want DuckDB's refusal of the sqlite extension", err)
	}
}

// What it costs when this fails: without the extension settings DuckDB
// fetches the sqlite extension to open a SQLite file. The row opens with
// access_mode alone and an empty extension directory and repository, so
// nothing is fetched from the network, and logs the error beside the one
// above.
func TestASQLiteFileOpenedWithoutTheSettingsFetchesNothing(t *testing.T) {
	t.Parallel()
	path := sqliteFile(t)
	ext, repo := t.TempDir(), t.TempDir()
	db, err := sql.Open("duckdb", path+"?access_mode=READ_ONLY&extension_directory="+url.QueryEscape(ext)+
		"&custom_extension_repository="+url.QueryEscape(repo))
	if err == nil {
		err = db.PingContext(t.Context())
		if cerr := db.Close(); cerr != nil {
			t.Error(cerr)
		}
	}
	t.Logf("open with access_mode alone: %v", err)
	if err != nil && strings.Contains(err.Error(), "configuration") {
		t.Errorf("the row's own settings were refused: %v", err)
	}
	if entries, rerr := os.ReadDir(ext); rerr != nil || len(entries) != 0 {
		t.Errorf("the extension directory holds %d entries (%v), want none", len(entries), rerr)
	}
}

func sqliteFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sqlite.db")
	head := append([]byte("SQLite format 3\x00"), make([]byte, 4080)...)
	if err := os.WriteFile(path, head, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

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
