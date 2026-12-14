package query

import (
	"bytes"
	"errors"
	"math/big"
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
		`\\host\share\a.db`,
		"//host/share/a.db",
		`\/host/share/a.db`,
		`/\host\share\a.db`,
		`\\.\pipe\a`,
		`\\?\C:\a.db`,
	} {
		if _, err := Open(t.Context(), path, limits); !errors.Is(err, ErrName) {
			t.Errorf("Open(%q) = %v, want ErrName", path, err)
		}
	}
	for _, path := range []string{"a.db", "dir/a b.db", `C:\dir\a.db`, "c:a.db", "ä.db", "/abs/a.db", `\dir\a.db`} {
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
		"bytes":   func(l *Limits) { l.Bytes = -1 },
	} {
		l := ok
		change(&l)
		if _, err := Open(t.Context(), "a.db", l); !errors.Is(err, ErrLimits) {
			t.Errorf("%s: Open = %v, want ErrLimits", name, err)
		}
	}
}

// What it costs when this fails: a value in an answer, a NULL, an empty
// text, a UNION or a big integer among them, counts for less than it holds,
// so Limits.Bytes lets more reach Go.
func TestSizeCountsEveryValueAnAnswerHolds(t *testing.T) {
	t.Parallel()
	type union struct {
		Value any
		Tag   string
	}
	for _, c := range []struct {
		v    any
		want int64
	}{
		{nil, 8},
		{"", 8},
		{"abc", 11},
		{[]byte{1, 2}, 10},
		{[16]byte{}, 24},
		{int64(7), 8},
		{true, 8},
		{time.Time{}, 8},
		{[]any{"ab", int64(1), nil}, 34},
		{[]any{nil, nil, nil}, 32},
		{[]any{"", ""}, 24},
		{[]any{[]any{"abcd"}}, 28},
		{map[string]any{"k": "vv"}, 27},
		{map[any]any{int64(1): []any{"xyz"}}, 35},
		{union{Value: "xyz", Tag: "t"}, 28},
		{(*big.Int)(nil), 8},
		{new(big.Int).SetBytes(bytes.Repeat([]byte{0xff}, 100)), 108},
	} {
		if got := size(c.v); got != c.want {
			t.Errorf("size(%#v) = %d, want %d", c.v, got, c.want)
		}
	}
}

// What it costs when this fails: a SELECT runs SQL given as text, which the
// one-SELECT check never parsed, or turns logging on, empties the log or
// checkpoints, from wherever in the query it calls the function.
func TestAParseThatCallsARefusedFunctionIsRefused(t *testing.T) {
	t.Parallel()
	for _, out := range []string{
		`{"error":false,"statements":[{"node":{"select_list":[{"function_name":"lower","value":"checkpoint"}]}}]}`,
		`{"error":false,"statements":[{"node":{"from_table":{"type":"TABLE_FUNCTION","function":{"function_name":"range"}}}}]}`,
	} {
		if err := parsedOneSelect(out); err != nil {
			t.Errorf("parsedOneSelect(%s) = %v, want it taken", out, err)
		}
	}
	for _, name := range []string{
		"query", "query_table", "json_execute_serialized_sql", "json_serialize_sql",
		"json_serialize_plan", "duckdb_format_sql", "sql_tokenize", "sql_auto_complete",
		"enable_logging", "disable_logging", "truncate_duckdb_logs", "write_log",
		"checkpoint", "force_checkpoint", "enable_checkpoint_on_shutdown",
		"disable_checkpoint_on_shutdown", "duckdb_live_query_metrics", "CHECKPOINT", "Query",
	} {
		for _, out := range []string{
			`{"error":false,"statements":[{"node":{"from_table":{"function":{"function_name":"` + name + `"}}}}]}`,
			`{"error":false,"statements":[{"node":{"cte_map":{"map":[{"value":{"query":{"node":{"select_list":[{"children":[{"function_name":"` + name + `"}]}]}}}}]}}}]}`,
		} {
			if err := parsedOneSelect(out); !errors.Is(err, ErrNotOneSelect) {
				t.Errorf("parsedOneSelect(%s) = %v, want ErrNotOneSelect", out, err)
			}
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
