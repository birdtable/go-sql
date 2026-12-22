package load_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/birdtable/go-files/jsonl"
	moderncsqlite "modernc.org/sqlite"

	"github.com/birdtable/go-sql/ddl"
	"github.com/birdtable/go-sql/load"
)

// labels is n lines that each name a label of their own, l1 to ln, with
// line i in place of the i-th for each i of instead.
func labels(n int, instead map[int]string) []byte {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		line, ok := instead[i]
		if !ok {
			line = fmt.Sprintf(`{"label":"l%d"}`, i)
		}
		b.WriteString(line + "\n")
	}
	return []byte(b.String())
}

// recorded is a transaction on a recorder.
func recorded(t *testing.T) (*recorder, *sql.Tx) {
	t.Helper()
	rec := &recorder{}
	db := sql.OpenDB(rec)
	t.Cleanup(func() { _ = db.Close() })
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return rec, tx
}

// wide is a table of n nullable integers, and rows lines that name each.
func wide(n, rows int) (ddl.Table, []byte) {
	table := ddl.Table{Name: "wide"}
	members := make([]string, n)
	for i := range n {
		name := fmt.Sprintf("c%d", i)
		table.Columns = append(table.Columns, ddl.Column{Name: name, Type: ddl.Integer, Nullable: true})
		members[i] = fmt.Sprintf(`"%s":%d`, name, i)
	}
	return table, []byte(strings.Repeat("{"+strings.Join(members, ",")+"}\n", rows))
}

func TestBulkSendsUpTo100RowsAStatement(t *testing.T) {
	t.Parallel()
	for rows, want := range map[int]int{0: 0, 1: 1, 99: 1, 100: 1, 101: 2, 250: 3} {
		rec, tx := recorded(t)
		n, err := load.Bulk(t.Context(), tx, ddl.DuckDB, every(), labels(rows, nil))
		if err != nil || n != rows {
			t.Errorf("Bulk = %d, %v, want %d rows", n, err, rows)
		}
		if len(rec.execs) != want {
			t.Errorf("Bulk ran %d statements for %d rows, want %d", len(rec.execs), rows, want)
		}
		if rec.most > 1 || rec.open != 0 {
			t.Errorf("Bulk held %d statements open at most and left %d open, want 1 and 0", rec.most, rec.open)
		}
	}
}

func TestBulkKeepsToTheDialectsParameterLimit(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		d          ddl.Dialect
		cols, fill int // fill rows of cols columns are the limit exactly
	}{
		"sqlite's 32766":   {ddl.SQLite, 381, 86},
		"postgres's 65535": {ddl.Postgres, 771, 85},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for rows, want := range map[int]int{c.fill: 1, c.fill + 1: 2} {
				table, data := wide(c.cols, rows)
				rec, tx := recorded(t)
				if n, err := load.Bulk(t.Context(), tx, c.d, table, data); err != nil || n != rows || len(rec.execs) != want {
					t.Errorf("Bulk = %d, %v in %d statements, want %d rows in %d", n, err, len(rec.execs), rows, want)
				}
				if c.d != ddl.SQLite {
					continue
				}
				_, tx = sqlite(t, table)
				if n, err := load.Bulk(t.Context(), tx, c.d, table, data); err != nil || n != rows {
					t.Errorf("Bulk = %d, %.200v from SQLite, want %d rows", n, err, rows)
				}
			}
		})
	}
}

func TestBulkWritesEachDialectsStatement(t *testing.T) {
	t.Parallel()
	data := []byte(`{"label":"a","took":"1s"}` + "\n" + `{"label":"b","took":null}` + "\n" + `{"label":"c"}` + "\n")
	cases := map[string]struct {
		d    ddl.Dialect
		want []string
	}{
		"sqlite": {ddl.SQLite, []string{
			`INSERT INTO "rows" ("label", "took") VALUES (?, ?), (?, ?) [a 1000 b <nil>]`,
			`INSERT INTO "rows" ("label") VALUES (?) [c]`,
		}},
		"postgres": {ddl.Postgres, []string{
			`INSERT INTO "rows" ("label", "took") VALUES ($1, $2), ($3, $4) [a 1000 b <nil>]`,
			`INSERT INTO "rows" ("label") VALUES ($1) [c]`,
		}},
		"duckdb": {ddl.DuckDB, []string{
			`INSERT INTO "rows" ("label", "took") VALUES (?, to_milliseconds(CAST(? AS BIGINT))), (?, to_milliseconds(CAST(? AS BIGINT))) [a 1000 b <nil>]`,
			`INSERT INTO "rows" ("label") VALUES (?) [c]`,
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec, tx := recorded(t)
			if n, err := load.Bulk(t.Context(), tx, c.d, every(), data); err != nil || n != 3 {
				t.Fatalf("Bulk = %d, %v, want 3 rows", n, err)
			}
			if !slices.Equal(rec.execs, c.want) {
				t.Errorf("statements:\n%s\nwant:\n%s", strings.Join(rec.execs, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// dump is every row of the table rows in tx, by id.
func dump(t *testing.T, tx *sql.Tx) string {
	t.Helper()
	var all sql.NullString
	err := tx.QueryRowContext(t.Context(), `SELECT group_concat(line, char(10)) FROM (SELECT concat_ws('|', id, label,
		quote(n), quote(r), quote(ok), quote("at"), quote(amount), quote(took), quote(tags), quote(doc), quote(raw), kind) AS line
		FROM "rows" ORDER BY id)`).Scan(&all)
	if err != nil {
		t.Fatal(err)
	}
	return all.String
}

func TestBulkMakesTheRowsLinesMakes(t *testing.T) {
	t.Parallel()
	turns := map[int]string{}
	for i := 2; i <= 20; i += 2 {
		turns[i] = fmt.Sprintf(`{"label":"r%d","r":%d.5}`, i, i)
	}
	for name, data := range map[string][]byte{
		"each kind, and null":          []byte(lines),
		"two sets of columns in turn":  labels(21, turns),
		"more rows than one statement": labels(203, nil),
	} {
		_, one := sqlite(t, every())
		_, many := sqlite(t, every())
		n, err := load.Lines(t.Context(), one, ddl.SQLite, every(), data)
		got, bulkErr := load.Bulk(t.Context(), many, ddl.SQLite, every(), data)
		if err != nil || bulkErr != nil || got != n {
			t.Fatalf("%s: Bulk = %d, %v, and Lines = %d, %v", name, got, bulkErr, n, err)
		}
		if got, want := dump(t, many), dump(t, one); got != want || got == "" {
			t.Errorf("%s: rows by Bulk:\n%s\nby Lines:\n%s", name, got, want)
		}
	}
}

func TestBulkTakesLinesThatNameNoColumnOneByOne(t *testing.T) {
	t.Parallel()
	notes := ddl.Table{Name: "notes", PrimaryKey: []string{"id"}, Columns: []ddl.Column{
		{Name: "id", Type: ddl.Integer, Identity: true},
		{Name: "body", Type: ddl.Text, Nullable: true},
	}}
	_, tx := sqlite(t, notes)
	if n, err := load.Bulk(t.Context(), tx, ddl.SQLite, notes, []byte("{}\n{}\n{\"body\":\"a\"}\n{}")); err != nil || n != 4 {
		t.Fatalf("Bulk = %d, %v, want 4 rows", n, err)
	}
	var count, named int
	if err := tx.QueryRowContext(t.Context(), `SELECT count(*), max(CASE body WHEN 'a' THEN id END) FROM notes`).Scan(&count, &named); err != nil || count != 4 || named != 3 {
		t.Errorf("%d rows, the one with a body numbered %d, %v, want 4 and 3", count, named, err)
	}
}

func TestBulkNamesTheRowsRefusedAndLinesTheLine(t *testing.T) {
	t.Parallel()
	again, bad := `{"label":"l1"}`, `{"label":`
	other := `{"label":"l1","n":1}`
	cases := map[string]struct {
		data              []byte
		first, last, line int
	}{
		"the first row of a statement":        {labels(250, map[int]string{101: again}), 101, 200, 101},
		"a middle row":                        {labels(250, map[int]string{150: again}), 101, 200, 150},
		"the last row":                        {labels(250, map[int]string{200: again}), 101, 200, 200},
		"a row of the last, short statement":  {labels(250, map[int]string{240: again}), 201, 250, 240},
		"a row before a line that is bad":     {labels(9, map[int]string{4: again, 7: bad}), 1, 6, 4},
		"a row of its own set of columns":     {labels(9, map[int]string{4: other}), 4, 4, 4},
		"a row before another set of columns": {labels(9, map[int]string{3: again, 5: other}), 1, 4, 3},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, tx := sqlite(t, every())
			n, err := load.Bulk(t.Context(), tx, ddl.SQLite, every(), c.data)
			var refused *load.ChunkError
			if n != 0 || !errors.As(err, &refused) || refused.First != c.first || refused.Last != c.last {
				t.Fatalf("Bulk = %d, %v, want 0 and a *ChunkError of lines %d to %d", n, err, c.first, c.last)
			}
			if _, ok := errors.AsType[*moderncsqlite.Error](err); !ok {
				t.Errorf("Bulk = %v (%T), which hides the driver's *sqlite.Error", err, refused.Err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			tx, err = db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			_, err = load.Lines(t.Context(), tx, ddl.SQLite, every(), c.data)
			var line *jsonl.LineError
			if !errors.As(err, &line) || line.Line != c.line {
				t.Errorf("Lines after the rollback = %v, want a *jsonl.LineError on line %d", err, c.line)
			}
		})
	}
}

func TestChunkErrorNamesItsLines(t *testing.T) {
	t.Parallel()
	why := errors.New("why")
	for want, e := range map[string]*load.ChunkError{
		"line 4: why":                  {First: 4, Last: 4, Err: why},
		"one of lines 101 to 200: why": {First: 101, Last: 200, Err: why},
	} {
		if got := e.Error(); got != want || !errors.Is(e, why) {
			t.Errorf("the error is %q, want %q, wrapping its Err", got, want)
		}
	}
}

func TestBulkStopsWhenItsContextEnds(t *testing.T) {
	t.Parallel()
	_, tx := sqlite(t, every())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if n, err := load.Bulk(ctx, tx, ddl.SQLite, every(), labels(3, nil)); n != 0 || !errors.Is(err, context.Canceled) {
		t.Errorf("Bulk = %d, %v, want 0 and context.Canceled", n, err)
	}
}
