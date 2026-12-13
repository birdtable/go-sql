package duckdbtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/birdtable/go-sql/query"
)

// What it costs when this fails: an answer of more bytes than Limits.Bytes
// reaches Go, or a list in it counts for less than it holds.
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

// What it costs when this fails: a SELECT of a table function turns logging
// on, so a later query's text is kept where another query reads it, or
// checkpoints the read-only file.
func TestRunRefusesLoggingAndCheckpointFunctions(t *testing.T) {
	t.Parallel()
	path := fixture(t)
	before := sum(t, path)
	r := open(t, path, limits())
	for _, q := range []string{
		`SELECT * FROM enable_logging()`,
		`SELECT * FROM truncate_duckdb_logs()`,
		`SELECT * FROM checkpoint()`,
		`SELECT * FROM force_checkpoint()`,
	} {
		if a, err := r.Run(t.Context(), q); err == nil {
			t.Errorf("%s: %v, want it refused", q, a.Rows)
		}
	}
	one(t, r, `SELECT 42`)
	if a, err := r.Run(t.Context(), `SELECT count(*) FROM duckdb_logs`); err == nil && fmt.Sprint(a.Rows) != "[[0]]" {
		t.Errorf("duckdb_logs holds %v rows after a query, want none", a.Rows)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if sum(t, path) != before {
		t.Error("the database file changed")
	}
}

// What it costs when this fails: a file in SQLite's format is opened
// through the sqlite extension, loaded or fetched while DuckDB opens it.
func TestOpenRefusesASQLiteFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sqlite.db")
	head := append([]byte("SQLite format 3\x00"), make([]byte, 4080)...)
	if err := os.WriteFile(path, head, 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := query.Open(t.Context(), path, limits()); err == nil {
		t.Error("opened a file in SQLite's format")
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}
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
