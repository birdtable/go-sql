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

func TestBulkPreparesOneStatementForNullableColumnsThatComeAndGo(t *testing.T) {
	t.Parallel()
	turns := map[int]string{}
	for i := 1; i <= 300; i++ {
		turns[i] = fmt.Sprintf([]string{`{"label":"l%d"}`, `{"label":"l%d","n":1}`, `{"label":"l%d","r":1,"ok":true}`}[i%3], i)
	}
	for name, c := range map[string]struct {
		instead  map[int]string
		prepared int
	}{
		"three sets of columns in turn":              {turns, 1},
		"a column named once, in the second hundred": {map[int]string{150: `{"label":"l150","n":1}`}, 2},
	} {
		for _, d := range []ddl.Dialect{ddl.SQLite, ddl.Postgres, ddl.DuckDB} {
			rec, tx := recorded(t)
			if n, err := load.Bulk(t.Context(), tx, d, every(), labels(300, c.instead)); err != nil || n != 300 {
				t.Errorf("%s: Bulk = %d, %v, want 300 rows", name, n, err)
			}
			if len(rec.execs) != 3 || rec.prepared != c.prepared {
				t.Errorf("%s: Bulk ran %d statements and prepared %d, want 3 and %d", name, len(rec.execs), rec.prepared, c.prepared)
			}
			if strings.Contains(strings.Join(rec.execs, "\n"), `"doc"`) {
				t.Errorf("%s: Bulk names doc, which no line does", name)
			}
		}
	}
}

// The live table may have a default the ddl.Table does not declare, which a
// column no INSERT names would take in place of the line's null.
func TestANullALineNamesIsSent(t *testing.T) {
	t.Parallel()
	const want = `INSERT INTO "rows" ("label", "n") VALUES (?, ?) [a <nil>]`
	for name, f := range map[string]func(context.Context, *sql.Tx, ddl.Dialect, ddl.Table, []byte) (int, error){"Lines": load.Lines, "Bulk": load.Bulk} {
		rec, tx := recorded(t)
		if n, err := f(t.Context(), tx, ddl.DuckDB, every(), []byte(`{"label":"a","n":null}`)); err != nil || n != 1 {
			t.Errorf("%s = %d, %v, want 1 row", name, n, err)
		}
		if got := strings.Join(rec.execs, "\n"); got != want {
			t.Errorf("%s ran %s, want %s", name, got, want)
		}
	}
}

// leftOut is every with a Nullable column that has a Default too, and 250
// lines that each leave out one column, or every one but label, in turn.
func leftOut() (ddl.Table, []byte) {
	seven := "7"
	table := every()
	table.Columns = append(table.Columns, ddl.Column{Name: "score", Type: ddl.Integer, Nullable: true, Default: &seven})
	members := []string{
		`"n":5`, `"r":1.5`, `"ok":true`, `"at":"2026-12-14T01:02:03.456Z"`, `"amount":"1.5"`, `"took":"1s"`,
		`"tags":["a"]`, `"doc":{"b":[1,null]}`, `"raw":"AAEC"`, `"kind":"y"`, `"score":null`,
	}
	var b strings.Builder
	for i := range 250 {
		at := i % (len(members) + 1)
		fmt.Fprintf(&b, `{"label":"l%d"`, i)
		for m, member := range members {
			if at < len(members) && m != at {
				b.WriteString("," + member)
			}
		}
		b.WriteString("}\n")
	}
	return table, []byte(b.String())
}

func TestBulkGivesAColumnLeftOutWhatLinesDoes(t *testing.T) {
	t.Parallel()
	table, data := leftOut()
	var made [2]string
	for i, f := range []func(context.Context, *sql.Tx, ddl.Dialect, ddl.Table, []byte) (int, error){load.Lines, load.Bulk} {
		_, tx := sqlite(t, table)
		if n, err := f(t.Context(), tx, ddl.SQLite, table, data); err != nil || n != 250 {
			t.Fatalf("%d, %v, want 250 rows", n, err)
		}
		var scores string
		if err := tx.QueryRowContext(t.Context(), `SELECT group_concat(quote(score)) FROM (SELECT score FROM "rows" ORDER BY id)`).Scan(&scores); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(scores, "7") || !strings.Contains(scores, "NULL") {
			t.Fatalf("scores %s, want the Default of the lines that leave it out and the NULL of those that say null", scores)
		}
		made[i] = dump(t, tx) + "\n" + scores
	}
	if made[0] != made[1] {
		t.Errorf("rows by Bulk:\n%.3000s\nby Lines:\n%.3000s", made[1], made[0])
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
	kind := "'x'"
	table := ddl.Table{Name: "few", PrimaryKey: []string{"id"}, Columns: []ddl.Column{
		{Name: "id", Type: ddl.Integer, Identity: true},
		{Name: "label", Type: ddl.Text},
		{Name: "took", Type: ddl.Duration, Nullable: true},
		{Name: "kind", Type: ddl.Text, Default: &kind},
	}}
	data := []byte(`{"label":"a","took":"1s"}` + "\n" + `{"label":"b"}` + "\n" + `{"label":"c","kind":"y"}` + "\n")
	cases := map[string]struct {
		d    ddl.Dialect
		want []string
	}{
		"sqlite": {ddl.SQLite, []string{
			`INSERT INTO "few" ("label", "took") VALUES (?, ?), (?, ?) [a 1000 b <nil>]`,
			`INSERT INTO "few" ("label", "took", "kind") VALUES (?, ?, ?) [c <nil> y]`,
		}},
		"postgres": {ddl.Postgres, []string{
			`INSERT INTO "few" ("label", "took", "kind") VALUES ($1, $2, DEFAULT), ($3, $4, DEFAULT), ($5, $6, $7) [a 1000 b <nil> c <nil> y]`,
		}},
		"duckdb": {ddl.DuckDB, []string{
			`INSERT INTO "few" ("label", "took", "kind") VALUES (?, to_milliseconds(CAST(? AS BIGINT)), DEFAULT), (?, to_milliseconds(CAST(? AS BIGINT)), DEFAULT), (?, to_milliseconds(CAST(? AS BIGINT)), ?) [a 1000 b <nil> c <nil> y]`,
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec, tx := recorded(t)
			if n, err := load.Bulk(t.Context(), tx, c.d, table, data); err != nil || n != 3 {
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
	other := `{"label":"l1","kind":"y"}` // SQLite's INSERT of kind, which has a Default, is its own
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
