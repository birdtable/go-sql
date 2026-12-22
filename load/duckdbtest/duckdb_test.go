package duckdbtest

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/birdtable/go-files/jsonl"
	_ "github.com/duckdb/duckdb-go/v2"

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

// open is a new DuckDB in memory holding every, and a transaction on it the
// test rolls back.
func open(t *testing.T) (*sql.DB, *sql.Tx) {
	t.Helper()
	return holding(t, every())
}

// holding is open for table in place of every.
func holding(t *testing.T, table ddl.Table) (*sql.DB, *sql.Tx) {
	t.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	stmts, err := ddl.Render(ddl.DuckDB, []ddl.Table{table})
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

func TestLinesStoresEachKindAsDuckDBKeepsIt(t *testing.T) {
	t.Parallel()
	_, tx := open(t)
	data := `{"label":"a","n":-9007199254740992,"r":1.5,"ok":true,"at":"2026-12-14T01:02:03.456789+01:00","amount":"-123456789.123456789","took":"1h1.0019s","tags":["a","b \"c\""],"doc":{"b": [1, 2.50, null]},"raw":"AAEC"}
{"label":"b","n":null,"r":null,"ok":null,"at":null,"amount":null,"took":null,"tags":null,"doc":null,"raw":null,"kind":"y"}
{"label":"c"}
{"label":"d","n":9007199254740992,"ok":false,"amount":0.5,"took":"-1.5ms","tags":[],"doc":"s","raw":""}
`
	n, err := load.Lines(t.Context(), tx, ddl.DuckDB, every(), []byte(data))
	if err != nil || n != 4 {
		t.Fatalf("Lines = %d, %v, want 4 rows", n, err)
	}
	const query = `SELECT concat_ws('|', id, label, coalesce(CAST(n AS VARCHAR), '-'), coalesce(CAST(r AS VARCHAR), '-'),
		coalesce(CAST(ok AS VARCHAR), '-'), coalesce(CAST(epoch_ms("at") AS VARCHAR), '-'), coalesce(CAST(amount AS VARCHAR), '-'),
		coalesce(CAST(epoch_ms(TIMESTAMP '1970-01-01' + took) AS VARCHAR), '-'), coalesce(to_json(tags)::VARCHAR, '-'),
		coalesce(CAST(doc AS VARCHAR), '-'), coalesce(hex(raw) || ' ' || octet_length(raw), '-'), kind)
		FROM rows ORDER BY id`
	want := []string{
		`1|a|-9007199254740992|1.5|true|1797206523456|-123456789.123456789|3601001|["a","b \"c\""]|{"b":[1,2.50,null]}|000102 3|x`,
		"2|b|-|-|-|-|-|-|-|-|-|y",
		"3|c|-|-|-|-|-|-|-|-|-|x",
		`4|d|9007199254740992|-|false|-|0.500000000|-1|[]|"s"| 0|x`,
	}
	rows, err := tx.QueryContext(t.Context(), query)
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
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestARowDuckDBRefusesFailsOnItsLine(t *testing.T) {
	t.Parallel()
	_, tx := open(t)
	n, err := load.Lines(t.Context(), tx, ddl.DuckDB, every(), []byte(`{"label":"a"}`+"\n"+`{"label":"a"}`+"\n"))
	var line *jsonl.LineError
	if n != 0 || !errors.As(err, &line) || line.Line != 2 {
		t.Fatalf("Lines = %d, %v, want 0 and the database's error on line 2", n, err)
	}
}
