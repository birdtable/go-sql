package duckdbtest

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-sql/ddl"
	"github.com/birdtable/go-sql/load"
)

const (
	formRows   = 5000
	formChunk  = 100 // the rows of one INSERT, as Bulk sends them
	formRounds = 3
)

// The queries that read every row back as text, as each kind of column is stored.
const (
	asStored   = `SELECT string_agg(concat_ws('|', label, note, coalesce(a, 'NULL'), coalesce(b, 'NULL')), chr(10) ORDER BY label) FROM rows`
	jsonStored = `SELECT string_agg(concat_ws('|', label, note, coalesce(CAST(a AS VARCHAR), 'NULL'), coalesce(CAST(b AS VARCHAR), 'NULL')), chr(10) ORDER BY label) FROM rows`
	listStored = `SELECT string_agg(concat_ws('|', label, note, coalesce(CAST(to_json(a) AS VARCHAR), 'NULL'), coalesce(CAST(to_json(b) AS VARCHAR), 'NULL')), chr(10) ORDER BY label) FROM rows`
)

// form is one way to load a set's rows: load.Bulk where mark is empty, and
// otherwise a statement of 100 rows written here.
type form struct {
	name string
	mark string // what a value of the columns a and b is in the statement
	cast string // where not empty, VALUES holds plain marks and each column is cast once
	each bool   // a list is given as a []string
}

// set is one choice of the columns a and b, the values they take in turn, as
// JSON, and the forms measured on them.
type set struct {
	name   string
	kind   ddl.Type
	values []string
	query  string // reads every row back as it was stored
	forms  []form
}

func sets() []set {
	const (
		asJSON = "CAST(? AS JSON)"
		asList = "CAST(CAST(? AS JSON) AS VARCHAR[])"
	)
	bulk := form{name: "Bulk"}
	jsonForms := []form{
		bulk, {name: "A", mark: asJSON}, {name: "B", mark: "?"},
		{name: "D", mark: "?", cast: "CAST(%s AS JSON)"},
	}
	return []set{
		{
			name: "text", kind: ddl.Text, query: asStored,
			values: []string{`"a < b & \"c\""`, `""`, `"the generated text"`, `null`},
			forms:  []form{bulk, {name: "A", mark: "?"}},
		},
		{
			name: "json", kind: ddl.JSON, query: jsonStored,
			values: []string{`{"k":"<a&\"b\">","n":[1,2.50,null]}`, `[]`, `"<x> & \"y\""`, `null`},
			forms:  jsonForms,
		},
		{name: "null json", kind: ddl.JSON, query: jsonStored, values: []string{`null`}, forms: jsonForms},
		{
			name: "lists", kind: ddl.List, query: listStored,
			values: []string{`["<a>","b & \"c\""]`, `[]`, `["d","e"]`, `null`},
			forms: []form{
				bulk, {name: "A", mark: asList},
				{name: "C", mark: "CAST(? AS VARCHAR[])", each: true},
				{name: "D", mark: "?", cast: "CAST(CAST(%s AS JSON) AS VARCHAR[])"},
			},
		},
	}
}

func (s set) table() ddl.Table {
	return ddl.Table{
		Name:       "rows",
		PrimaryKey: []string{"label"},
		Columns: []ddl.Column{
			{Name: "label", Type: ddl.Text},
			{Name: "note", Type: ddl.Text},
			{Name: "a", Type: s.kind, Nullable: true},
			{Name: "b", Type: s.kind, Nullable: true},
		},
	}
}

// lines is the set's rows as the JSON lines Bulk takes.
func (s set) lines() []byte {
	var data strings.Builder
	for i := range formRows {
		fmt.Fprintf(&data, `{"label":"r%06d","note":"the generated row","a":%s,"b":%s}`+"\n",
			i, s.values[i%len(s.values)], s.values[(i+1)%len(s.values)])
	}
	return []byte(data.String())
}

// args is the set's rows as the arguments of f's statements, one row after
// another.
func (s set) args(t *testing.T, f form) []any {
	t.Helper()
	of := make([]any, len(s.values))
	for i, raw := range s.values {
		var err error
		switch {
		case raw == "null":
		case s.kind == ddl.Text:
			var text string
			err = json.Unmarshal([]byte(raw), &text)
			of[i] = text
		case f.each:
			var items []string
			err = json.Unmarshal([]byte(raw), &items)
			of[i] = items
		default:
			of[i] = raw
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	args := make([]any, 0, 4*formRows)
	for i := range formRows {
		args = append(args, fmt.Sprintf("r%06d", i), "the generated row", of[i%len(of)], of[(i+1)%len(of)])
	}
	return args
}

// statement is f's INSERT of 100 rows.
func (f form) statement() string {
	a, b := f.mark, f.mark
	row := "(?, ?, " + a + ", " + b + ")"
	values := "VALUES " + strings.Repeat(row+", ", formChunk-1) + row
	const into = "INSERT INTO rows (label, note, a, b) "
	if f.cast == "" {
		return into + values
	}
	return into + "SELECT label, note, " + fmt.Sprintf(f.cast, "a") + ", " + fmt.Sprintf(f.cast, "b") +
		" FROM (" + values + ") AS v(label, note, a, b)"
}

// loadForm puts the rows in tx by f.
func loadForm(t *testing.T, tx *sql.Tx, s set, f form, lines []byte, args []any) error {
	t.Helper()
	if f.mark == "" {
		_, err := load.Bulk(t.Context(), tx, ddl.DuckDB, s.table(), lines)
		return err
	}
	stmt, err := tx.PrepareContext(t.Context(), f.statement())
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for chunk := range slices.Chunk(args, 4*formChunk) {
		if _, err := stmt.ExecContext(t.Context(), chunk...); err != nil {
			return err
		}
	}
	return nil
}

// round loads once into the empty table of db, in a transaction it rolls
// back, and answers how long the load took and, where read is true, every row
// as it was stored.
func round(t *testing.T, db *sql.DB, s set, f form, lines []byte, args []any, read bool) (time.Duration, string, error) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	start := time.Now()
	if err := loadForm(t, tx, s, f, lines, args); err != nil {
		return 0, "", err
	}
	took := time.Since(start)
	if !read {
		return took, "", nil
	}
	var stored string
	err = tx.QueryRowContext(t.Context(), s.query).Scan(&stored)
	return took, stored, err
}

// measure times each form of s, a round of each in turn, logs the median of
// each, and holds that each stores what A stores.
func measure(t *testing.T, s set) {
	t.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	stmts, err := ddl.Render(ddl.DuckDB, []ddl.Table{s.table()})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range stmts {
		if _, err := db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	lines := s.lines()
	times := map[string][]time.Duration{}
	stored := map[string]string{}
	failed := map[string]error{}
	for n := range formRounds {
		for _, f := range s.forms {
			if failed[f.name] != nil {
				continue
			}
			var args []any
			if f.mark != "" {
				args = s.args(t, f)
			}
			took, rows, err := round(t, db, s, f, lines, args, n == formRounds-1)
			if err != nil {
				failed[f.name] = err
				continue
			}
			times[f.name] = append(times[f.name], took)
			stored[f.name] = rows
		}
	}
	report(t, s, times, stored, failed)
}

func report(t *testing.T, s set, times map[string][]time.Duration, stored map[string]string, failed map[string]error) {
	t.Helper()
	median := func(name string) time.Duration {
		sorted := slices.Sorted(slices.Values(times[name]))
		return sorted[len(sorted)/2]
	}
	if failed["A"] != nil || stored["A"] == "" {
		t.Fatalf("%s: A stored no rows to compare with: %.500v", s.name, failed["A"])
	}
	for _, f := range s.forms {
		if err := failed[f.name]; err != nil {
			t.Errorf("%s, %s is out: %.500v", s.name, f.name, err)
			continue
		}
		same := "stores what A stores"
		if stored[f.name] != stored["A"] {
			same = "is out, it stores something else"
			t.Errorf("%s, %s stores:\n%.600s\nand A:\n%.600s", s.name, f.name, stored[f.name], stored["A"])
		}
		m := median(f.name)
		t.Logf("%s, %s: median %d ms of %v, %.2f times as fast as A, %s",
			s.name, f.name, m.Milliseconds(), times[f.name], float64(median("A"))/float64(m), same)
	}
}

// TestFormTimes logs how long 5,000 rows take in each form of the INSERT, for
// columns of text, JSON, null JSON and lists, and holds that every form stores
// the same rows. It judges no time.
//
//nolint:paralleltest // serial: it times each load, so nothing runs beside it
func TestFormTimes(t *testing.T) {
	start := time.Now()
	for _, s := range sets() {
		measure(t, s)
	}
	t.Logf("%d rows, %d rounds a form, %v in all", formRows, formRounds, time.Since(start))
}
