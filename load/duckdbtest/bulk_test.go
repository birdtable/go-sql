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
	for _, rows := range sizes() {
		for _, l := range loaders() {
			r := testing.Benchmark(func(b *testing.B) {
				b.Helper()
				times(b, l.load, rows)
			})
			if r.N == 0 {
				t.Errorf("%s of %d rows failed", l.name, rows)
			}
			ms := float64(r.NsPerOp()) / 1e6
			t.Logf("%s, %d rows: %.0f ms a load, %.3f ms a row, over %d loads", l.name, rows, ms, ms/float64(rows), r.N)
		}
	}
}

func BenchmarkLoad(b *testing.B) {
	for _, rows := range sizes() {
		for _, l := range loaders() {
			b.Run(fmt.Sprintf("%s/%d", l.name, rows), func(b *testing.B) { times(b, l.load, rows) })
		}
	}
}

type loader struct {
	name string
	load func(context.Context, *sql.Tx, ddl.Dialect, ddl.Table, []byte) (int, error)
}

// sizes are the rows of one generated file a caller loads, as it grew.
func sizes() []int { return []int{2226, 4643, 8905} }

func loaders() []loader { return []loader{{"Lines", load.Lines}, {"Bulk", load.Bulk}} }

// times loads rows generated lines into an empty table each round, in a
// transaction it rolls back.
func times(b *testing.B, with func(context.Context, *sql.Tx, ddl.Dialect, ddl.Table, []byte) (int, error), rows int) {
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
	for i := range rows {
		fmt.Fprintf(&data, `{"label":"the generated row %d","n":%d,"r":1.5,"ok":true,"tags":["a","b"],"doc":{"k":[1,2,3]}}`+"\n", i, i)
	}
	for b.Loop() {
		tx, err := db.BeginTx(b.Context(), nil)
		if err != nil {
			b.Fatal(err)
		}
		n, err := with(b.Context(), tx, ddl.DuckDB, every(), []byte(data.String()))
		if err != nil || n != rows {
			b.Fatalf("loaded %d, %v, want %d rows", n, err, rows)
		}
		if err := tx.Rollback(); err != nil {
			b.Fatal(err)
		}
	}
}
