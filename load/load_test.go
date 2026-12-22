package load_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-files/jsonl"
	moderncsqlite "modernc.org/sqlite"

	"github.com/birdtable/go-sql/ddl"
	"github.com/birdtable/go-sql/load"
)

// every is a table with a column of each type, and a required one, a
// defaulted one and an Identity beside them.
func every() ddl.Table {
	kind := "'x'"
	opt := func(name string, t ddl.Type) ddl.Column { return ddl.Column{Name: name, Type: t, Nullable: true} }
	return ddl.Table{
		Name:       "rows",
		PrimaryKey: []string{"id"},
		Indexes:    []ddl.Index{{Name: "rows_label", Columns: []string{"label"}, Unique: true}},
		Columns: []ddl.Column{
			{Name: "id", Type: ddl.Integer, Identity: true},
			{Name: "label", Type: ddl.Text},
			opt("n", ddl.Integer), opt("r", ddl.Real), opt("ok", ddl.Bool), opt("at", ddl.Time),
			opt("amount", ddl.Decimal), opt("took", ddl.Duration), opt("tags", ddl.List),
			opt("doc", ddl.JSON), opt("raw", ddl.Blob),
			{Name: "kind", Type: ddl.Text, Default: &kind},
		},
	}
}

// sqlite is a SQLite file holding tables, and a transaction on it the test
// rolls back.
func sqlite(t *testing.T, tables ...ddl.Table) (*sql.DB, *sql.Tx) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "load.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	stmts, err := ddl.Render(ddl.SQLite, tables)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return db, tx
}

const lines = `{"label":"a","n":-9007199254740992,"r":1.5,"ok":true,"at":"2026-12-14T01:02:03.456789+01:00","amount":"-123456789.123456789","took":"1h1.0019s","tags":["a","b \"c\""],"doc":{"b": [1, 2.50, null]},"raw":"AAEC"}
{"label":"b","n":null,"r":null,"ok":null,"at":null,"amount":null,"took":null,"tags":null,"doc":null,"raw":null,"kind":"y"}
{"label":"c"}
{"label":"d","n":9007199254740992,"ok":false,"amount":0.5,"took":"-1.5ms","tags":[],"doc":"s","raw":""}
`

func TestLinesStoresEachKindAsSQLiteKeepsIt(t *testing.T) {
	t.Parallel()
	_, tx := sqlite(t, every())
	n, err := load.Lines(t.Context(), tx, ddl.SQLite, every(), []byte(lines))
	if err != nil || n != 4 {
		t.Fatalf("Lines = %d, %v, want 4 rows", n, err)
	}
	at := time.Date(2026, 12, 14, 0, 2, 3, 456e6, time.UTC).UnixMilli()
	want := []string{
		fmt.Sprintf(`1|a|-9007199254740992|1.5|1|%d|-1.2345678912345679e+08|3601001|["a","b \"c\""]|{"b":[1,2.50,null]}|[0 1 2] blob|x`, at),
		"2|b|<nil>|<nil>|<nil>|<nil>|<nil>|<nil>|<nil>|<nil>|<nil> null|y",
		"3|c|<nil>|<nil>|<nil>|<nil>|<nil>|<nil>|<nil>|<nil>|<nil> null|x",
		`4|d|9007199254740992|<nil>|0|<nil>|0.5|-1|[]|"s"|[] blob|x`,
	}
	rows, err := tx.QueryContext(t.Context(), `SELECT id, label, n, r, ok, at, amount, took, tags, doc, raw, typeof(raw), kind FROM rows ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		v := make([]any, 13)
		ptrs := make([]any, len(v))
		for i := range v {
			ptrs[i] = &v[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		cells := make([]string, len(v))
		for i, c := range v {
			cells[i] = fmt.Sprintf("%v", c)
		}
		got = append(got, strings.Join(cells[:10], "|")+"|"+cells[10]+" "+cells[11]+"|"+cells[12])
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestLinesRefusesABadLineAndNamesIt(t *testing.T) {
	t.Parallel()
	const good = `{"label":"first"}` + "\n"
	cases := map[string]struct {
		line string
		want error
	}{
		"a member that names no column":      {`{"label":"a","nope":1}`, load.ErrUnknownColumn},
		"a required column left out":         {`{"n":1}`, load.ErrMissingColumn},
		"an Identity column named":           {`{"id":5,"label":"a"}`, load.ErrColumnType},
		"null in a column not Nullable":      {`{"label":null}`, load.ErrColumnType},
		"a number for text":                  {`{"label":1}`, load.ErrColumnType},
		"an integer with a fraction":         {`{"label":"a","n":1.0}`, load.ErrColumnType},
		"an integer with an exponent":        {`{"label":"a","n":1e3}`, load.ErrColumnType},
		"an integer past 2^53":               {`{"label":"a","n":9007199254740993}`, load.ErrColumnType},
		"an integer below -2^53":             {`{"label":"a","n":-9007199254740993}`, load.ErrColumnType},
		"a string for an integer":            {`{"label":"a","n":"1"}`, load.ErrColumnType},
		"a real a float64 cannot hold":       {`{"label":"a","r":1e400}`, load.ErrColumnType},
		"a string for a real":                {`{"label":"a","r":"1.5"}`, load.ErrColumnType},
		"a number for a bool":                {`{"label":"a","ok":1}`, load.ErrColumnType},
		"a time that is not RFC 3339":        {`{"label":"a","at":"secret 14 Dec"}`, load.ErrColumnType},
		"a number for a time":                {`{"label":"a","at":1765670523456}`, load.ErrColumnType},
		"an amount with ten places":          {`{"label":"a","amount":"0.0000000001"}`, load.ErrColumnType},
		"an amount with ten whole digits":    {`{"label":"a","amount":1234567890}`, load.ErrColumnType},
		"an amount with an exponent":         {`{"label":"a","amount":1e3}`, load.ErrColumnType},
		"an amount that is no number":        {`{"label":"a","amount":"secret"}`, load.ErrColumnType},
		"a duration with no unit":            {`{"label":"a","took":"5"}`, load.ErrColumnType},
		"a number for a duration":            {`{"label":"a","took":5}`, load.ErrColumnType},
		"a list holding a number":            {`{"label":"a","tags":["secret",1]}`, load.ErrColumnType},
		"a list holding null":                {`{"label":"a","tags":["a",null]}`, load.ErrColumnType},
		"a string for a list":                {`{"label":"a","tags":"secret"}`, load.ErrColumnType},
		"a blob that is not base64":          {`{"label":"a","raw":"secret!"}`, load.ErrColumnType},
		"a blob missing its padding":         {`{"label":"a","raw":"YQ"}`, load.ErrColumnType},
		"a blob whose padding bits are set":  {`{"label":"a","raw":"YR=="}`, load.ErrColumnType},
		"null in a json column not Nullable": {`{"label":"a","doc":null}`, load.ErrColumnType},
		"a duplicate member":                 {`{"label":"a","label":"b"}`, jsonl.ErrDuplicateName},
		"a blank line":                       {``, jsonl.ErrBlankLine},
		"a line that is no object":           {`["label"]`, jsonl.ErrNotObject},
	}
	table := every()
	doc := "'{}'"
	table.Columns[9].Nullable = false // doc: a json column that is not Nullable
	table.Columns[9].Default = &doc
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, tx := sqlite(t, table)
			n, err := load.Lines(t.Context(), tx, ddl.SQLite, table, []byte(good+c.line+"\n"+good))
			var line *jsonl.LineError
			if _, ok := err.(*jsonl.LineError); !ok { //nolint:errorlint // the error is a *jsonl.LineError itself, as ruled, not one wrapped
				t.Errorf("Lines = %T, want a *jsonl.LineError", err)
			}
			if n != 0 || !errors.As(err, &line) || line.Line != 2 {
				t.Fatalf("Lines = %d, %v, want 0 and a *jsonl.LineError on line 2", n, err)
			}
			if !errors.Is(err, c.want) {
				t.Errorf("Lines = %v, want %v", err, c.want)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("Lines = %v, which says what the line holds", err)
			}
			_, tx = sqlite(t, table)
			_, bulkErr := load.Bulk(t.Context(), tx, ddl.SQLite, table, []byte(good+c.line+"\n"+good))
			if !errors.As(bulkErr, &line) || bulkErr.Error() != err.Error() {
				t.Errorf("Bulk = %v, want what Lines answers, %v", bulkErr, err)
			}
		})
	}
}

func TestLinesTakesALineThatNamesNoColumn(t *testing.T) {
	t.Parallel()
	notes := ddl.Table{Name: "notes", PrimaryKey: []string{"id"}, Columns: []ddl.Column{
		{Name: "id", Type: ddl.Integer, Identity: true},
		{Name: "body", Type: ddl.Text, Nullable: true},
	}}
	_, tx := sqlite(t, notes)
	for data, want := range map[string]int{"": 0, "{}\n{}": 2} {
		if n, err := load.Lines(t.Context(), tx, ddl.SQLite, notes, []byte(data)); err != nil || n != want {
			t.Errorf("Lines(%q) = %d, %v, want %d", data, n, err, want)
		}
	}
	var count int
	if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM notes WHERE body IS NULL`).Scan(&count); err != nil || count != 2 {
		t.Errorf("count = %d, %v, want 2", count, err)
	}
}

func TestLinesRefusesATableRenderRefusesAndADialectItDoesNotKnow(t *testing.T) {
	t.Parallel()
	_, tx := sqlite(t, every())
	bad := every()
	bad.Name = "Rows"
	cases := map[string]struct {
		d     ddl.Dialect
		table ddl.Table
	}{
		"a table Render refuses":           {ddl.SQLite, bad},
		"no dialect":                       {nil, every()},
		"a dialect that embeds PostgreSQL": {struct{ ddl.Dialect }{ddl.Postgres}, every()},
	}
	for name, c := range cases {
		n, err := load.Lines(t.Context(), tx, c.d, c.table, []byte(`{"label":"a"}`))
		var line *jsonl.LineError
		if n != 0 || err == nil || errors.As(err, &line) {
			t.Errorf("%s: Lines = %d, %v, want 0 and an error of no line", name, n, err)
		}
	}
}

func TestLinesWritesEachDialectsStatement(t *testing.T) {
	t.Parallel()
	data := []byte(strings.SplitN(lines, "\n", 2)[0] + "\n" + `{"label":"c"}` + "\n")
	cols := `("label", "n", "r", "ok", "at", "amount", "took", "tags", "doc", "raw")`
	cases := map[string]struct {
		d    ddl.Dialect
		want []string
	}{
		"postgres": {ddl.Postgres, []string{
			`INSERT INTO "rows" ` + cols + ` VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) [a -9007199254740992 1.5 1 1797206523456 -1.2345678912345679e+08 3601001 ["a","b \"c\""] {"b":[1,2.50,null]} [0 1 2]]`,
			`INSERT INTO "rows" ("label") VALUES ($1) [c]`,
		}},
		"duckdb": {ddl.DuckDB, []string{
			`INSERT INTO "rows" ` + cols + ` VALUES (?, ?, ?, ?, CAST(? AS TIMESTAMPTZ), CAST(? AS DECIMAL(18, 9)), to_milliseconds(CAST(? AS BIGINT)), CAST(CAST(? AS JSON) AS VARCHAR[]), CAST(? AS JSON), ?) [a -9007199254740992 1.5 true 2026-12-14T00:02:03.456Z -123456789.123456789 3601001 ["a","b \"c\""] {"b":[1,2.50,null]} [0 1 2]]`,
			`INSERT INTO "rows" ("label") VALUES (?) [c]`,
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := &recorder{}
			db := sql.OpenDB(rec)
			t.Cleanup(func() { _ = db.Close() })
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if n, err := load.Lines(t.Context(), tx, c.d, every(), data); err != nil || n != 2 {
				t.Fatalf("Lines = %d, %v, want 2 rows", n, err)
			}
			if got := strings.Join(rec.execs, "\n"); got != strings.Join(c.want, "\n") {
				t.Errorf("statements:\n%s\nwant:\n%s", got, strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestLinesPassesOnTheDatabasesRefusalOnItsLine(t *testing.T) {
	t.Parallel()
	_, tx := sqlite(t, every())
	data := `{"label":"secret 1"}` + "\n" + `{"label":"secret 1"}` + "\n" + `{"label":"b"}` + "\n"
	n, err := load.Lines(t.Context(), tx, ddl.SQLite, every(), []byte(data))
	if _, ok := err.(*jsonl.LineError); !ok { //nolint:errorlint // the error is a *jsonl.LineError itself, as ruled, not one wrapped
		t.Errorf("Lines = %T, want a *jsonl.LineError", err)
	}
	var line *jsonl.LineError
	if n != 0 || !errors.As(err, &line) || line.Line != 2 {
		t.Fatalf("Lines = %d, %v, want 0 and a *jsonl.LineError on line 2", n, err)
	}
	var driverErr *moderncsqlite.Error
	if !errors.As(err, &driverErr) || !errors.Is(line.Err, driverErr) {
		t.Errorf("Lines = %v (%T), want the driver's *sqlite.Error as it gave it", err, line.Err)
	}
	for _, sentinel := range []error{load.ErrUnknownColumn, load.ErrMissingColumn, load.ErrColumnType} {
		if errors.Is(err, sentinel) {
			t.Errorf("Lines = %v, want the database's error, not %v", err, sentinel)
		}
	}
}

func TestLinesLoadsLinesThatAlternateTwoSetsOfColumns(t *testing.T) {
	t.Parallel()
	_, tx := sqlite(t, every())
	data := `{"label":"a","n":1}` + "\n" + `{"label":"b","r":2.5}` + "\n" + `{"label":"c","n":3}` + "\n" + `{"label":"d","r":4.5}` + "\n"
	if n, err := load.Lines(t.Context(), tx, ddl.SQLite, every(), []byte(data)); err != nil || n != 4 {
		t.Fatalf("Lines = %d, %v, want 4 rows", n, err)
	}
	rows, err := tx.QueryContext(t.Context(), `SELECT label || '|' || coalesce(n, '-') || '|' || coalesce(r, '-') FROM "rows" ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a|1|-", "b|-|2.5", "c|3|-", "d|-|4.5"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("rows = %q, want %q", got, want)
	}
}

func TestLinesHoldsOneStatementOpen(t *testing.T) {
	t.Parallel()
	members := []string{`"n":1`, `"r":1.5`, `"ok":true`, `"took":"1s"`, `"tags":[]`, `"doc":{}`}
	var data strings.Builder
	for i := range 40 {
		line := []string{fmt.Sprintf(`"label":"l%d"`, i)}
		for b, m := range members {
			if i&(1<<b) != 0 {
				line = append(line, m)
			}
		}
		data.WriteString("{" + strings.Join(line, ",") + "}\n")
	}
	rec := &recorder{}
	db := sql.OpenDB(rec)
	t.Cleanup(func() { _ = db.Close() })
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if n, err := load.Lines(t.Context(), tx, ddl.Postgres, every(), []byte(data.String())); err != nil || n != 40 {
		t.Fatalf("Lines = %d, %v, want 40 rows", n, err)
	}
	if rec.most != 1 || rec.open != 0 {
		t.Errorf("Lines held %d statements open at most and left %d open, want 1 and 0", rec.most, rec.open)
	}
}

// recorder is a database/sql driver that runs nothing and keeps each
// statement it executes with its arguments, and how many it held prepared
// at most and prepared in all.
type recorder struct {
	execs                []string
	open, most, prepared int
}

func (r *recorder) Connect(context.Context) (driver.Conn, error) { return conn{r}, nil }
func (r *recorder) Driver() driver.Driver                        { return nil }

type conn struct{ r *recorder }

func (c conn) Prepare(query string) (driver.Stmt, error) {
	c.r.open++
	c.r.prepared++
	c.r.most = max(c.r.most, c.r.open)
	return stmt{c.r, query}, nil
}
func (conn) Close() error              { return nil }
func (conn) Begin() (driver.Tx, error) { return tx{}, nil }

type tx struct{}

func (tx) Commit() error   { return nil }
func (tx) Rollback() error { return nil }

type stmt struct {
	r     *recorder
	query string
}

func (s stmt) Close() error {
	s.r.open--
	return nil
}
func (stmt) NumInput() int { return -1 }
func (s stmt) Exec(args []driver.Value) (driver.Result, error) {
	s.r.execs = append(s.r.execs, fmt.Sprintf("%s %v", s.query, args))
	return driver.RowsAffected(1), nil
}
func (stmt) Query([]driver.Value) (driver.Rows, error) { return nil, errors.New("no query") }
