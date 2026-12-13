package query

import (
	"errors"
	"testing"
	"time"
)

// What it costs when this fails: a path carries settings of its own into the
// DSN, past access_mode READ_ONLY, or opens what is not a local file.
func TestOpenRefusesAHostileName(t *testing.T) {
	t.Parallel()
	limits := Limits{Rows: 1, Timeout: time.Second, Memory: 1 << 20, Threads: 1}
	for _, path := range []string{
		"",
		"a.db?access_mode=READ_WRITE",
		"a#b.db",
		"a%3F.db",
		"a'b.db",
		`a"b.db`,
		"a`b.db",
		"a;b.db",
		"a\nb.db",
		"a\x00b.db",
		"a\x7fb.db",
		"\xff.db",
		":memory:",
		"md:db",
		"s3://bucket/a.db",
		"dir/c:a.db",
	} {
		if _, err := Open(t.Context(), path, limits); !errors.Is(err, ErrName) {
			t.Errorf("Open(%q) = %v, want ErrName", path, err)
		}
	}
	for _, path := range []string{"a.db", "dir/a b.db", `C:\dir\a.db`, "c:a.db", "ä.db"} {
		if err := checkName(path); err != nil {
			t.Errorf("checkName(%q) = %v, want nil", path, err)
		}
	}
}

// What it costs when this fails: a query runs with no time limit, no row cap
// or DuckDB's own memory and thread defaults.
func TestOpenRefusesALimitOfZeroOrLess(t *testing.T) {
	t.Parallel()
	ok := Limits{Rows: 1, Timeout: time.Second, Memory: 1, Threads: 1}
	for name, change := range map[string]func(*Limits){
		"rows":    func(l *Limits) { l.Rows = 0 },
		"timeout": func(l *Limits) { l.Timeout = -1 },
		"memory":  func(l *Limits) { l.Memory = 0 },
		"threads": func(l *Limits) { l.Threads = -1 },
	} {
		l := ok
		change(&l)
		if _, err := Open(t.Context(), "a.db", l); !errors.Is(err, ErrLimits) {
			t.Errorf("%s: Open = %v, want ErrLimits", name, err)
		}
	}
}

// What it costs when this fails: a parse that is not one SELECT, or that
// says nothing, is taken for one.
func TestOnlyOneParsedStatementIsOneSelect(t *testing.T) {
	t.Parallel()
	if err := parsedOneSelect(`{"error":false,"statements":[{"node":{}}]}`); err != nil {
		t.Errorf("one statement: %v", err)
	}
	for _, out := range []string{
		`{"error":false,"statements":[{"node":{}},{"node":{}}]}`,
		`{"error":false,"statements":[]}`,
		`{"error":true,"error_type":"not implemented","error_message":"Only SELECT statements can be serialized"}`,
		`{"statements":[{"node":{}}]}`,
		`not json`,
	} {
		if err := parsedOneSelect(out); !errors.Is(err, ErrNotOneSelect) {
			t.Errorf("parsedOneSelect(%s) = %v, want ErrNotOneSelect", out, err)
		}
	}
}
