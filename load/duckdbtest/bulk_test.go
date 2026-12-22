package duckdbtest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/birdtable/go-files/jsonl"
	"github.com/duckdb/duckdb-go/v2"

	"github.com/birdtable/go-sql/ddl"
	"github.com/birdtable/go-sql/load"
)

// kept is every row of the table rows in tx, by id.
func kept(t *testing.T, tx *sql.Tx) string {
	t.Helper()
	var all sql.NullString
	if err := tx.QueryRowContext(t.Context(), `SELECT string_agg(CAST(r AS VARCHAR), chr(10) ORDER BY r.id) FROM rows AS r`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	return all.String
}

func TestBulkMakesTheRowsLinesMakesInDuckDB(t *testing.T) {
	t.Parallel()
	full := `{"label":"l%d","n":-9007199254740992,"r":1.5,"ok":true,"at":"2026-12-14T01:02:03.456789+01:00","amount":"-123456789.123456789","took":"1h1.0019s","tags":["a","b \"c\""],"doc":{"b": [1, 2.50, null]},"raw":"AAEC"}` + "\n"
	null := `{"label":"l%d","n":null,"r":null,"ok":null,"at":null,"amount":null,"took":null,"tags":null,"doc":null,"raw":null}` + "\n"
	var mixed strings.Builder
	for i := range 250 {
		form := null
		if i%3 == 1 {
			form = full
		}
		fmt.Fprintf(&mixed, form, i)
	}
	_, one := open(t)
	_, many := open(t)
	n, err := load.Lines(t.Context(), one, ddl.DuckDB, every(), []byte(mixed.String()))
	got, bulkErr := load.Bulk(t.Context(), many, ddl.DuckDB, every(), []byte(mixed.String()))
	if err != nil || bulkErr != nil || n != 250 || got != n {
		t.Fatalf("Bulk = %d, %v, and Lines = %d, %v, want 250 rows of each", got, bulkErr, n, err)
	}
	if got, want := kept(t, many), kept(t, one); got != want || got == "" {
		t.Errorf("rows by Bulk:\n%.2000s\nby Lines:\n%.2000s", got, want)
	}
}

// DuckDB takes DEFAULT among the values of an INSERT of several rows, beside
// a parameter in the same column of another row.
func TestBulkGivesAColumnLeftOutWhatLinesDoesInDuckDB(t *testing.T) {
	t.Parallel()
	seven := "7"
	table := every()
	table.Columns = append(table.Columns, ddl.Column{Name: "score", Type: ddl.Integer, Nullable: true, Default: &seven})
	members := []string{
		`"n":5`, `"r":1.5`, `"ok":true`, `"at":"2026-12-14T01:02:03.456Z"`, `"amount":"1.5"`, `"took":"1s"`,
		`"tags":["a"]`, `"doc":{"b":[1,null]}`, `"raw":"AAEC"`, `"kind":"y"`, `"score":null`,
	}
	var data strings.Builder
	for i := range 250 {
		at := i % (len(members) + 1) // the one left out, or every one
		fmt.Fprintf(&data, `{"label":"l%d"`, i)
		for m, member := range members {
			if at < len(members) && m != at {
				data.WriteString("," + member)
			}
		}
		data.WriteString("}\n")
	}
	var made []string
	for _, l := range loaders() {
		_, tx := holding(t, table)
		if n, err := l.load(t.Context(), tx, ddl.DuckDB, table, []byte(data.String())); err != nil || n != 250 {
			t.Fatalf("%s = %d, %v, want 250 rows", l.name, n, err)
		}
		var defaults, nulls int
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FILTER (score = 7 OR kind = 'x'), count(*) FILTER (score IS NULL) FROM rows`).Scan(&defaults, &nulls); err != nil || defaults == 0 || nulls == 0 {
			t.Fatalf("%s: %d rows of a Default and %d of a null score, %v, want some of each", l.name, defaults, nulls, err)
		}
		made = append(made, kept(t, tx))
	}
	if made[0] != made[1] {
		t.Errorf("rows by Bulk:\n%.3000s\nby Lines:\n%.3000s", made[1], made[0])
	}
}

func TestBulkNamesTheRowsDuckDBRefusesAndLinesTheLine(t *testing.T) {
	t.Parallel()
	for name, at := range map[string]int{"the first row of a statement": 101, "a middle row": 150, "the last row": 200} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, tx := open(t)
			var data strings.Builder
			for i := 1; i <= 250; i++ {
				label := i
				if i == at {
					label = 1
				}
				fmt.Fprintf(&data, `{"label":"l%d"}`+"\n", label)
			}
			n, err := load.Bulk(t.Context(), tx, ddl.DuckDB, every(), []byte(data.String()))
			var refused *load.ChunkError
			if n != 0 || !errors.As(err, &refused) || refused.First != 101 || refused.Last != 200 {
				t.Fatalf("Bulk = %d, %v, want 0 and a *ChunkError of lines 101 to 200", n, err)
			}
			var driverErr *duckdb.Error
			if !errors.As(err, &driverErr) || driverErr.Type != duckdb.ErrorTypeConstraint {
				t.Errorf("Bulk = %v (%T), want DuckDB's *duckdb.Error of a constraint", err, refused.Err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			tx, err = db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			_, err = load.Lines(t.Context(), tx, ddl.DuckDB, every(), []byte(data.String()))
			var line *jsonl.LineError
			if !errors.As(err, &line) || line.Line != at {
				t.Errorf("Lines after the rollback = %v, want a *jsonl.LineError on line %d", err, at)
			}
		})
	}
}

// TestTimes logs what BenchmarkLoad measures, so CI's go test -v has the
// times of one row a statement and of many from one run. It judges none.
//
//nolint:paralleltest // serial: it times each load, so nothing runs beside it
func TestTimes(t *testing.T) {
	for _, f := range files() {
		for _, l := range loaders() {
			r := testing.Benchmark(func(b *testing.B) {
				b.Helper()
				times(b, l.load, f)
			})
			if r.N == 0 {
				t.Errorf("%s of %d rows failed", l.name, f.rows)
			}
			ms := float64(r.NsPerOp()) / 1e6
			t.Logf("%s, %d rows, columns %s: %.0f ms a load, %.3f ms a row, over %d loads", l.name, f.rows, f.columns(), ms, ms/float64(f.rows), r.N)
		}
	}
}

func BenchmarkLoad(b *testing.B) {
	for _, f := range files() {
		for _, l := range loaders() {
			b.Run(fmt.Sprintf("%s/%s/%d", l.name, f.columns(), f.rows), func(b *testing.B) { times(b, l.load, f) })
		}
	}
}

type loader struct {
	name string
	load func(context.Context, *sql.Tx, ddl.Dialect, ddl.Table, []byte) (int, error)
}

// file is generated lines to load. Where run is not 0, the columns the lines
// name change after every run of them.
type file struct{ rows, run int }

func (f file) columns() string {
	if f.run == 0 {
		return "same"
	}
	return "mixed"
}

// files are one generated file a caller loads, as it grew, then another
// whose columns change some 675 times, and as many rows with no change.
func files() []file { return []file{{2226, 0}, {4643, 0}, {8905, 0}, {9449, 14}, {9449, 0}} }

func loaders() []loader { return []loader{{"Lines", load.Lines}, {"Bulk", load.Bulk}} }

// times loads the lines of f into an empty table each round, in a transaction
// it rolls back.
func times(b *testing.B, with func(context.Context, *sql.Tx, ddl.Dialect, ddl.Table, []byte) (int, error), f file) {
	b.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	stmts, err := ddl.Render(ddl.DuckDB, []ddl.Table{every()})
	if err != nil {
		b.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(b.Context(), s); err != nil {
			b.Fatal(err)
		}
	}
	var data strings.Builder
	members := []string{`,"r":1.5`, `,"ok":true`, `,"tags":["a","b"]`, `,"doc":{"k":[1,2,3]}`}
	for i := range f.rows {
		fmt.Fprintf(&data, `{"label":"the generated row %d","n":%d`, i, i)
		for m, member := range members {
			if f.run == 0 || i/f.run%len(members) != m {
				data.WriteString(member)
			}
		}
		data.WriteString("}\n")
	}
	for b.Loop() {
		tx, err := db.BeginTx(b.Context(), nil)
		if err != nil {
			b.Fatal(err)
		}
		n, err := with(b.Context(), tx, ddl.DuckDB, every(), []byte(data.String()))
		if err != nil || n != f.rows {
			b.Fatalf("loaded %d, %v, want %d rows", n, err, f.rows)
		}
		if err := tx.Rollback(); err != nil {
			b.Fatal(err)
		}
	}
}
