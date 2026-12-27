package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// An engine stands in for DuckDB on a Runner's connection: it holds defs as
// a file's definitions, answers the check's queries, and keeps the texts of
// each. It parses a text that starts with SELECT and holds no CREATE, as DuckDB
// does, calls query where the text holds "query(", holds a DELETE where the
// text does, finds no statement in one of ; alone, and binds no text that is not UTF-8. A text alone is to come in the query without VALUES and a key.
type engine struct {
	defs    []string
	queries int
	batches [][]string
	// change is what becomes of a batch's rows, each a key and an answer.
	change func(rows [][]driver.Value) [][]driver.Value
	// hang is the batch, counted from 1, that is answered only by the
	// context's end.
	hang int
}

func (e *engine) Connect(context.Context) (driver.Conn, error) { return e, nil }
func (e *engine) Driver() driver.Driver                        { return nil }
func (e *engine) Prepare(string) (driver.Stmt, error)          { return nil, errors.ErrUnsupported }
func (e *engine) Begin() (driver.Tx, error)                    { return nil, errors.ErrUnsupported }
func (e *engine) Close() error                                 { return nil }

func (e *engine) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	e.queries++
	if strings.Contains(q, "duckdb_views()") {
		var rows [][]driver.Value
		for _, def := range e.defs {
			rows = append(rows, []driver.Value{def})
		}
		return &answer{cols: 1, rows: rows}, nil
	}
	alone := len(args) == 1
	if strings.Contains(q, "VALUES") == (len(args) <= 2) {
		return nil, fmt.Errorf("%d arguments in %s", len(args), q)
	}
	if alone {
		args = []driver.NamedValue{{Value: int64(0)}, args[0]}
	}
	var batch []string
	var rows [][]driver.Value
	for pair := range slices.Chunk(args, 2) {
		text, ok := pair[1].Value.(string)
		if !ok {
			return nil, fmt.Errorf("a text is a %T", pair[1].Value)
		}
		if !utf8.ValidString(text) {
			return nil, errors.New("could not bind parameter")
		}
		batch = append(batch, text)
		out := `{"error":true}`
		if strings.Trim(text, "; ") == "" {
			out = `{"error":false,"statements":[]}`
		}
		if strings.HasPrefix(strings.TrimSpace(text), "SELECT ") && !strings.Contains(text, "CREATE") && !strings.Contains(text, "bad") {
			out = parseOf(`{"type":"SELECT_NODE"}`)
			if strings.Contains(text, "query(") {
				out = parseOf(`{"type":"SELECT_NODE","from_table":{"function":{"function_name":"query"}}}`)
			}
			if strings.Contains(text, "DELETE") {
				out = parseOf(with(`{"type":"DELETE_QUERY_NODE"}`))
			}
		}
		rows = append(rows, []driver.Value{pair[0].Value, out})
	}
	e.batches = append(e.batches, batch)
	if len(e.batches) == e.hang {
		<-ctx.Done()
		return nil, errors.New("interrupted")
	}
	if e.change != nil {
		rows = e.change(rows)
	}
	if alone {
		return &answer{cols: 1, rows: [][]driver.Value{rows[0][1:]}}, nil
	}
	return &answer{cols: 2, rows: rows}, nil
}

type answer struct {
	cols int
	rows [][]driver.Value
}

func (a *answer) Columns() []string { return make([]string, a.cols) }
func (a *answer) Close() error      { return nil }
func (a *answer) Next(dest []driver.Value) error {
	if len(a.rows) == 0 {
		return io.EOF
	}
	copy(dest, a.rows[0])
	a.rows = a.rows[1:]
	return nil
}

// check is checkDefinitions on e, under timeout.
func check(t *testing.T, e *engine, timeout time.Duration) error {
	t.Helper()
	db := sql.OpenDB(e)
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{db: db, conn: conn, limits: Limits{Timeout: timeout}}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r.checkDefinitions(t.Context())
}

// view is a view's definition with n texts, two and one for each AS, the
// last of them body.
func view(n int, body string) string {
	return "CREATE VIEW v" + strings.Repeat(" as x", n-3) + " AS " + body
}

// What it costs when this fails: each AS in a file's views is a query of its
// own again, so an open slows with every column a view names.
func TestTheChecksQueriesDoNotGrowWithTheASes(t *testing.T) {
	t.Parallel()
	for _, n := range []int{3, 4, batchTexts / 4} {
		e := &engine{defs: slices.Repeat([]string{view(n, "SELECT 1")}, 4)}
		if err := check(t, e, time.Minute); err != nil {
			t.Fatal(err)
		}
		if e.queries != 2 {
			t.Errorf("4 views of %d texts each: %d queries, want 2, one that reads them and one that parses", n, e.queries)
		}
	}
}

// What it costs when this fails: a text of a definition is not walked, so a
// refused call in it is missed; or a view full of "as" is sent whole, so a
// hostile file takes memory by the square of its length.
func TestEveryTextIsWalkedInBatchesUnderBothBounds(t *testing.T) {
	t.Parallel()
	defs := []string{
		"", "as", "a", "asas", "SELECT 1", "last class AS SELECT 1", "aS As ıſɐ AS SELECT 1",
		view(3000, "SELECT 1"), "SELECT '" + strings.Repeat("x", 2*batchBytes) + "'", view(70, "SELECT 1"),
	}
	var want []string
	for _, def := range defs {
		want = append(want, def, "SELECT "+def)
		for i := range len(def) {
			if strings.EqualFold(def[i:min(i+2, len(def))], "as") {
				want = append(want, def[i+2:])
			}
		}
	}
	var got []string
	most, last := 0, 0
	for batch := range batches(defs) {
		size := 0
		for _, text := range batch {
			got = append(got, text.sql)
			size += len(text.sql)
			if text.last {
				last++
			}
		}
		if len(batch) > batchTexts || size > batchBytes && len(batch) > 1 {
			t.Errorf("a batch of %d texts, %d bytes, want %d and %d at most, or one text", len(batch), size, batchTexts, batchBytes)
		}
		most = max(most, len(batch))
	}
	if !slices.Equal(got, want) {
		t.Errorf("%d texts, want these %d: each definition, it after SELECT, and what follows each AS", len(got), len(want))
	}
	if most != batchTexts {
		t.Errorf("the largest batch holds %d texts, want %d", most, batchTexts)
	}
	if last != len(defs) {
		t.Errorf("%d texts are the last of a definition, want %d", last, len(defs))
	}
}

// What it costs when this fails: a refused call, a write in a WITH, or a
// definition that does not parse, is let through for its place in a batch or for its neighbours,
// or the error names another definition than the first that is refused.
func TestADefinitionIsRefusedWhateverIsBesideIt(t *testing.T) {
	t.Parallel()
	const calls, writes, unparsed = "calls query, which", `holds a query of the kind "DELETE_QUERY_NODE"`, "does not parse"
	call, write, bad, ok := view(3, "SELECT query(1)"), view(3, "SELECT 1 DELETE"), view(3, "bad"), view(3, "SELECT 1")
	for name, c := range map[string]struct {
		defs []string
		want string
	}{
		"the last text of a batch":         {[]string{view(batchTexts, "SELECT query(1)"), ok}, calls},
		"the first text of the next batch": {[]string{view(batchTexts+1, "SELECT query(1)"), ok}, calls},
		"in a text that goes alone":        {[]string{view(3, "SELECT query(1)"+strings.Repeat(" ", batchBytes)), ok}, calls},
		"after one that does not parse":    {[]string{bad, call}, unparsed},
		"before one that does not parse":   {[]string{ok, call, bad}, calls},
		"before one that is not UTF-8":     {[]string{ok, call, view(3, "\xff")}, calls},
		"a write between two that parse":   {[]string{ok, write, ok}, writes},
		"a write before a call":            {[]string{write, call}, writes},
		"a write after a call":             {[]string{call, write}, calls},
		"unparsed between two that parse":  {[]string{ok, bad, ok}, unparsed},
		"unparsed, at a batch's end":       {[]string{ok, view(batchTexts-3, "bad"), ok}, unparsed},
		"unparsed, over two batches":       {[]string{ok, view(batchTexts, "bad"), ok}, unparsed},
		"unparsed and last":                {[]string{ok, bad}, unparsed},
	} {
		if err := check(t, &engine{defs: c.defs}, time.Minute); !errors.Is(err, ErrNotOneSelect) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want ErrNotOneSelect that says %q", name, err, c.want)
		}
	}
	// A parse in one batch holds for its definition's texts in the next.
	if err := check(t, &engine{defs: []string{"SELECT 1" + strings.Repeat(" as x", batchTexts)}}, time.Minute); err != nil {
		t.Errorf("a definition that parses, over two batches: %v", err)
	}
}

// What it costs when this fails: a definition that holds no statement is
// counted as read, or a view of a table whose name ends in as does not open.
func TestADefinitionThatHoldsNoStatementIsNotCountedAsRead(t *testing.T) {
	t.Parallel()
	err := check(t, &engine{defs: []string{view(3, "SELECT bad FROM atlas;")}}, time.Minute)
	if !errors.Is(err, ErrNotOneSelect) || !strings.Contains(err.Error(), "does not parse") {
		t.Errorf("a definition that holds no statement: %v, want ErrNotOneSelect that says it does not parse", err)
	}
	if err := check(t, &engine{defs: []string{view(3, "SELECT 1 FROM atlas;")}}, time.Minute); err != nil {
		t.Errorf("a view of a table whose name ends in as: %v, want it taken", err)
	}
}

// What it costs when this fails: an answer is taken for another text's, or a
// text whose answer never came is taken as walked, so a refused call passes.
func TestAnAnswerIsMatchedToItsTextByKey(t *testing.T) {
	t.Parallel()
	defs := []string{view(3, "bad"), view(3, "SELECT query(1)")}
	reversed := func(rows [][]driver.Value) [][]driver.Value { slices.Reverse(rows); return rows }
	if err := check(t, &engine{defs: defs, change: reversed}, time.Minute); !errors.Is(err, ErrNotOneSelect) || !strings.Contains(err.Error(), "does not parse") {
		t.Errorf("the answers in reverse: %v, want the first definition refused as one that does not parse", err)
	}
	for name, change := range map[string]func([][]driver.Value) [][]driver.Value{
		"missing": func(rows [][]driver.Value) [][]driver.Value { return rows[:len(rows)-1] },
		"doubled": func(rows [][]driver.Value) [][]driver.Value { return append(rows, rows[0]) },
		"no text's": func(rows [][]driver.Value) [][]driver.Value {
			return append(rows, []driver.Value{int64(len(rows)), rows[0][1]})
		},
	} {
		err := check(t, &engine{defs: []string{view(3, "SELECT 1")}, change: change}, time.Minute)
		if err == nil || errors.Is(err, ErrNotOneSelect) || !strings.Contains(err.Error(), "parse a stored definition") {
			t.Errorf("an answer that is %s: %v, want an error of the parse", name, err)
		}
	}
}

// What it costs when this fails: a file full of definitions holds Open past
// Limits.Timeout.
func TestTheChecksTimeLimitHoldsInsideALaterBatch(t *testing.T) {
	t.Parallel()
	e := &engine{defs: slices.Repeat([]string{view(batchTexts, "SELECT 1")}, 3), hang: 2}
	if err := check(t, e, time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a second batch with no answer: %v, want context.DeadlineExceeded", err)
	}
	if len(e.batches) != 2 {
		t.Errorf("%d batches were sent, want none after the second", len(e.batches))
	}
}
