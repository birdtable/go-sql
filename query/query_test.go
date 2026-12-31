package query

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"math/big"
	"slices"
	"strings"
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

		"open timeout": func(l *Limits) { l.OpenTimeout = -1 },
	} {
		l := ok
		change(&l)
		if _, err := Open(t.Context(), "a.db", l); !errors.Is(err, ErrLimits) {
			t.Errorf("%s: Open = %v, want ErrLimits", name, err)
		}
	}
}

// What it costs when this fails: an opening that ran out of its time inside a
// driver call that does not look at its context gives a Runner all the same.
func TestAnOpeningThatOutlivesItsTimeIsAnError(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		openTimeout time.Duration
		want        error
	}{
		{time.Hour, context.Canceled},
		{0, nil},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		r := &Runner{limits: Limits{OpenTimeout: c.openTimeout}}
		err := r.opening(ctx, func(context.Context) error {
			cancel()
			return nil
		})
		if !errors.Is(err, c.want) {
			t.Errorf("OpenTimeout %v: opening = %v, want %v", c.openTimeout, err, c.want)
		}
	}
}

// A stalled is a driver whose every statement ends only with its context.
type stalled struct{}

func (stalled) Open(string) (driver.Conn, error)    { return stalled{}, nil }
func (stalled) Prepare(string) (driver.Stmt, error) { return nil, errors.ErrUnsupported }
func (stalled) Begin() (driver.Tx, error)           { return nil, errors.ErrUnsupported }
func (stalled) Close() error                        { return nil }

func (stalled) ExecContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// What it costs when this fails: OpenTimeout bounds nothing, and an opening
// runs on past it.
func TestOpenPastOpenTimeoutGivesNoRunner(t *testing.T) {
	t.Parallel()
	// This package imports no driver, so the name is free.
	if !slices.Contains(sql.Drivers(), driverName) {
		sql.Register(driverName, stalled{})
	}
	limits := Limits{Rows: 1, Timeout: time.Hour, OpenTimeout: time.Nanosecond, Memory: 1, Threads: 1}
	r, err := Open(t.Context(), "a.db", limits)
	if r != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Open = %v, %v, want no Runner and context.DeadlineExceeded", r, err)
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

// parseOf is json_serialize_sql's answer of one statement whose query is
// node.
func parseOf(node string) string {
	return `{"error":false,"statements":[{"node":` + node + `,"named_param_map":[]}]}`
}

// with is a SELECT whose WITH holds node.
func with(node string) string {
	return `{"type":"SELECT_NODE","cte_map":{"map":[{"key":"d","value":{"query_node":` + node + `}}]}}`
}

// What it costs when this fails: a query, or a view or macro of a file, that
// writes inside a WITH is taken for a SELECT, at some depth or for some verb,
// or one a later DuckDB adds.
func TestAParseThatHoldsAQueryThatDoesMoreThanReadIsRefused(t *testing.T) {
	t.Parallel()
	sub := func(node string) string { return `{"type":"SUBQUERY","subquery":{"node":` + node + `}}` }
	places := map[string]func(node string) string{
		"the statement's own query": func(node string) string { return node },
		"in a WITH":                 with,
		"in a WITH in a WITH":       func(node string) string { return with(with(node)) },
		"in a FROM subquery": func(node string) string {
			return `{"type":"SELECT_NODE","from_table":` + sub(with(node)) + `}`
		},
		"in an expression's subquery": func(node string) string {
			return `{"type":"SELECT_NODE","select_list":[{"type":"FUNCTION","function_name":"abs","arguments":[{"expression":` + sub(with(node)) + `}]}]}`
		},
		"in a side of a UNION": func(node string) string {
			return `{"type":"SET_OPERATION_NODE","children":[{"type":"SELECT_NODE"},` + with(node) + `]}`
		},
		"in a recursive WITH": func(node string) string {
			return with(`{"type":"RECURSIVE_CTE_NODE","left":{"type":"SELECT_NODE"},"right":` + with(node) + `}`)
		},
	}
	reads := []string{
		`{"type":"SELECT_NODE","cte_map":{"map":[]}}`,
		`{"type":"SET_OPERATION_NODE","cte_map":{"map":[]}}`,
		`{"type":"RECURSIVE_CTE_NODE","cte_map":{"map":[]}}`,
		// Text of the query that spells a kind or a key is only a value.
		`{"type":"SELECT_NODE","select_list":[{"type":"VALUE_CONSTANT","alias":"query_node","literal":{"kind":"STRING","text":"DELETE_QUERY_NODE"}}]}`,
		`{"type":"SELECT_NODE","from_table":{"type":"BASE_TABLE","alias":"cte_map","table_name":"INSERT_QUERY_NODE"}}`,
	}
	others := []string{
		`{"type":"INSERT_QUERY_NODE","cte_map":{"map":[]}}`,
		`{"type":"UPDATE_QUERY_NODE","cte_map":{"map":[]}}`,
		`{"type":"DELETE_QUERY_NODE","cte_map":{"map":[]}}`,
		`{"type":"COPY_QUERY_NODE","cte_map":{"map":[]}}`,
		// DuckDB writes none of these today.
		`{"type":"MERGE_QUERY_NODE","cte_map":{"map":[]}}`,
		`{"type":"LATER_NODE"}`,
		`{"type":"select_node"}`,
		`{"type":7}`,
		`{"cte_map":{"map":[]}}`,
		`{}`,
		`null`,
		`"SELECT_NODE"`,
		`[{"type":"SELECT_NODE"}]`,
	}
	for place, in := range places {
		for _, node := range reads {
			out := parseOf(in(node))
			if err := parsedOneSelect(out); err != nil {
				t.Errorf("%s, %s: parsedOneSelect = %v, want it taken", place, node, err)
			}
			if ok, err := checkText(out); !ok || err != nil {
				t.Errorf("%s, %s: checkText = %t, %v, want it taken", place, node, ok, err)
			}
		}
		for _, node := range others {
			out := parseOf(in(node))
			if err := parsedOneSelect(out); !errors.Is(err, ErrNotOneSelect) {
				t.Errorf("%s, %s: parsedOneSelect = %v, want ErrNotOneSelect", place, node, err)
			}
			if _, err := checkText(out); !errors.Is(err, ErrNotOneSelect) {
				t.Errorf("%s, %s: checkText = %v, want ErrNotOneSelect", place, node, err)
			}
		}
	}
	// A query is known by its cte_map too, under a key no other row has.
	for _, out := range []string{
		parseOf(`{"type":"SELECT_NODE","from_table":{"later":{"type":"DELETE_QUERY_NODE","cte_map":{"map":[]}}}}`),
		`{"error":false,"statements":[{"named_param_map":[]}]}`,
		`{"error":false,"statements":[null]}`,
	} {
		if err := parsedOneSelect(out); !errors.Is(err, ErrNotOneSelect) {
			t.Errorf("parsedOneSelect(%s) = %v, want ErrNotOneSelect", out, err)
		}
		if _, err := checkText(out); !errors.Is(err, ErrNotOneSelect) {
			t.Errorf("checkText(%s) = %v, want ErrNotOneSelect", out, err)
		}
	}
}

// What it costs when this fails: a SELECT runs a function or SQL given as a
// string, which the one-SELECT check never parsed, writes to a database, or
// changes a setting or a registry, from wherever in the query it calls the
// function.
func TestAParseThatCallsARefusedFunctionIsRefused(t *testing.T) {
	t.Parallel()
	for _, out := range []string{
		parseOf(`{"type":"SELECT_NODE","select_list":[{"function_name":"lower","value":"checkpoint"}]}`),
		parseOf(`{"type":"SELECT_NODE","from_table":{"type":"TABLE_FUNCTION","function":{"function_name":"range"}}}`),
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
		"disable_checkpoint_on_shutdown", "duckdb_live_query_metrics",
		"create_external_resource", "destroy_external_resource", "register_external_resource",
		"deregister_external_resource", "register_external_resource_type",
		"duckdb_external_resources", "check_peg_parser", "dbgen", "dsdgen", "enable_profiling",
		"disable_profiling", "add_grammar_extension", "remove_grammar_extension", "nextval", "setval",
		"CHECKPOINT", "Query",
	} {
		for _, out := range []string{
			parseOf(`{"type":"SELECT_NODE","from_table":{"function":{"function_name":"` + name + `"}}}`),
			parseOf(with(`{"type":"SELECT_NODE","select_list":[{"children":[{"function_name":"` + name + `"}]}]}`)),
		} {
			if err := parsedOneSelect(out); !errors.Is(err, ErrNotOneSelect) || !strings.Contains(err.Error(), "calls "+name) {
				t.Errorf("parsedOneSelect(%s) = %v, want ErrNotOneSelect that names %s", out, err, name)
			}
		}
	}
}

// What it costs when this fails: a parse that is not one SELECT, or that
// says nothing, is taken for one.
func TestOnlyOneParsedStatementIsOneSelect(t *testing.T) {
	t.Parallel()
	const node = `{"node":{"type":"SELECT_NODE"}}`
	if err := parsedOneSelect(`{"error":false,"statements":[` + node + `]}`); err != nil {
		t.Errorf("one statement: %v", err)
	}
	for _, out := range []string{
		`{"error":false,"statements":[` + node + `,` + node + `]}`,
		`{"error":false,"statements":[]}`,
		`{"error":true,"error_type":"not implemented","error_message":"Only SELECT statements can be serialized"}`,
		`{"statements":[` + node + `]}`,
		`not json`,
	} {
		if err := parsedOneSelect(out); !errors.Is(err, ErrNotOneSelect) {
			t.Errorf("parsedOneSelect(%s) = %v, want ErrNotOneSelect", out, err)
		}
	}
}
