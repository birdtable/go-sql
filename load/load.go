// Package load inserts JSON lines as rows of a table declared with ddl, in a
// transaction the caller owns, through database/sql. It imports ddl, go-files'
// jsonl and the standard library, and no database driver.
//
// # Lines
//
// [Lines] reads data with jsonl's reader: one JSON object a line, a duplicate
// member name, a blank line and a line past jsonl's longest refused. Each
// member names a column of the table, and each column that is not Nullable,
// has no Default and is not an Identity is named. A column the line leaves
// out takes its Default, or NULL, or its next number. An Identity column is
// numbered by the database alone, so a line that names one is refused.
//
// A bad line fails the whole call: Lines answers a *jsonl.LineError whose
// Line is the line's, 1-based, and whose Err is jsonl's sentinel, one of
// this package's wrapped with the column's name, or the database's error
// for that line's row. Nothing is inserted after it, and the caller rolls
// the transaction back, so nothing of the call is kept.
//
// This package's own refusals, ErrUnknownColumn, ErrMissingColumn and
// ErrColumnType, hold no value of the line, and each names its column. A
// member that names no column is named in its error, quoted and cut to its
// first 64 characters, since the name is what says which member is wrong.
// The others may quote the line. jsonl's pass on the JSON decoder's error,
// which may name a member and its path, and so part of a json column's
// value. The database's refusal is passed on as the driver gives it, since
// a caller needs its constraint and column, and it may quote the line's
// values: PostgreSQL's does. Where a line's values or member names are
// secret, its errors are not to be logged.
//
// Lines holds one prepared INSERT open in the transaction at a time, for
// the set of columns the last line named, and prepares a new one when a
// line names another set, so the data cannot choose how many stay open. A
// statement closed stays on the transaction's list until it commits or
// rolls back, as database/sql keeps it: a few hundred bytes for each change
// of the set of columns, which the data's size bounds and the end of the
// transaction frees.
//
// # Kinds
//
// Each column's ddl.Type takes one JSON kind, and a Nullable column also
// takes null, which is NULL. null in a column that is not Nullable is
// refused, a json column's among them.
//
//   - text: a string.
//   - integer: a number written with no fraction and no exponent, from
//     -2^53 to 2^53.
//   - real: a number a float64 holds.
//   - bool: true or false.
//   - time: an RFC 3339 string. Digits past the millisecond are dropped, as
//     the column keeps milliseconds.
//   - decimal: a string or a number, written with at most nine digits before
//     the point and nine after it, the most DECIMAL(18, 9) holds, and no
//     exponent.
//   - duration: a string time.ParseDuration takes. Past the millisecond is
//     dropped, toward zero.
//   - text[]: an array of strings.
//   - json: any value, kept as the bytes jsonl gives it: no white space
//     outside its strings, each string in its shortest form and each number
//     as written.
//   - blob: a string in standard base64, with its padding.
//
// Each is stored as ddl makes the column in the dialect: in SQLite and
// PostgreSQL a time as Unix milliseconds, a length of time as milliseconds,
// a truth as 0 or 1, an amount as a real and a list as JSON text.
package load

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/birdtable/go-files/jsonl"

	"github.com/birdtable/go-sql/ddl"
)

var (
	// ErrUnknownColumn is a member that names no column of the table.
	ErrUnknownColumn = errors.New("names no column of the table")
	// ErrMissingColumn is a column the line leaves out that is not
	// Nullable, has no Default and is not an Identity.
	ErrMissingColumn = errors.New("needs a value and the line has none")
	// ErrColumnType is a value whose JSON kind does not fit its column's
	// ddl.Type, or that names an Identity column.
	ErrColumnType = errors.New("the value does not fit the column")
)

var (
	wholeForm  = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)
	amountForm = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,8})(\.[0-9]{1,9})?$`)
)

// most is 2^53, past which a float64 skips integers.
const most = 1 << 53

// Lines inserts each JSON line of data as one row of t, in tx, and answers
// the number of rows inserted. A table ddl.Render refuses is refused, with
// its error.
func Lines(ctx context.Context, tx *sql.Tx, d ddl.Dialect, t ddl.Table, data []byte) (int, error) {
	if d != ddl.SQLite && d != ddl.Postgres && d != ddl.DuckDB {
		return 0, errors.New("load: the dialect is none of ddl.SQLite, ddl.Postgres and ddl.DuckDB")
	}
	if _, err := ddl.Render(d, []ddl.Table{t}); err != nil {
		return 0, fmt.Errorf("load: %w", err)
	}
	ins := inserter{d: d, t: t, tx: tx}
	n, err := ins.lines(ctx, data)
	closed := ins.close()
	switch {
	case err != nil:
		return 0, err // the line's error as it is, so a *jsonl.LineError is one
	case closed != nil:
		return 0, closed
	}
	return n, nil
}

// inserter holds one prepared INSERT, stmt, for the set of columns whose
// names make key, and no other, so lines naming many sets open no more
// than one in the caller's transaction, which on PostgreSQL holds it on
// the server.
type inserter struct {
	d    ddl.Dialect
	t    ddl.Table
	tx   *sql.Tx
	key  string
	stmt *sql.Stmt
}

// lines inserts each line of data, stopping at the first that fails.
func (ins *inserter) lines(ctx context.Context, data []byte) (int, error) {
	r := jsonl.NewReader(bytes.NewReader(data))
	for n := 0; ; n++ {
		var line map[string]jsontext.Value
		err := r.Next(&line)
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return 0, err
		}
		if err := ins.insert(ctx, line); err != nil {
			return 0, &jsonl.LineError{Line: r.Line(), Err: err}
		}
	}
}

// close closes the statement held, if there is one.
func (ins *inserter) close() error {
	if ins.stmt == nil {
		return nil
	}
	err := ins.stmt.Close()
	ins.stmt = nil
	return err
}

// insert makes line one row of the table.
func (ins *inserter) insert(ctx context.Context, line map[string]jsontext.Value) error {
	names := make([]string, 0, len(line))
	for name := range line {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if !slices.ContainsFunc(ins.t.Columns, func(c ddl.Column) bool { return c.Name == name }) {
			return fmt.Errorf("member %.64q %w", name, ErrUnknownColumn)
		}
	}
	var key strings.Builder
	var cols []ddl.Column
	var args []any
	for _, c := range ins.t.Columns {
		raw, ok := line[c.Name]
		if !ok {
			if !c.Nullable && c.Default == nil && !c.Identity {
				return fmt.Errorf("column %s %w", c.Name, ErrMissingColumn)
			}
			continue
		}
		if c.Identity {
			return fmt.Errorf("column %s is an Identity, which the database numbers: %w", c.Name, ErrColumnType)
		}
		v, err := value(ins.d, c, raw)
		if err != nil {
			return fmt.Errorf("column %s: %w", c.Name, err)
		}
		key.WriteString(c.Name + " ")
		cols = append(cols, c)
		args = append(args, v)
	}
	return ins.exec(ctx, key.String(), cols, args)
}

// exec runs the INSERT into cols, whose names make key, with args: the
// statement held when it is key's, or else one prepared now, after the one
// held is closed.
func (ins *inserter) exec(ctx context.Context, key string, cols []ddl.Column, args []any) error {
	if ins.stmt == nil || ins.key != key {
		if err := ins.close(); err != nil {
			return err
		}
		stmt, err := ins.tx.PrepareContext(ctx, statement(ins.d, ins.t.Name, cols))
		if err != nil {
			return err
		}
		ins.key, ins.stmt = key, stmt
	}
	_, err := ins.stmt.ExecContext(ctx, args...)
	return err
}

// statement is the INSERT of one row of table into cols, with a placeholder
// for each, cast where DuckDB has the type and database/sql does not.
func statement(d ddl.Dialect, table string, cols []ddl.Column) string {
	if len(cols) == 0 {
		return `INSERT INTO "` + table + `" DEFAULT VALUES`
	}
	names := make([]string, len(cols))
	marks := make([]string, len(cols))
	for i, c := range cols {
		names[i] = `"` + c.Name + `"`
		marks[i] = "?"
		if d == ddl.Postgres {
			marks[i] = "$" + strconv.Itoa(i+1)
		}
		if d == ddl.DuckDB {
			marks[i] = duckCast(c.Type)
		}
	}
	return `INSERT INTO "` + table + `" (` + strings.Join(names, ", ") + ") VALUES (" + strings.Join(marks, ", ") + ")"
}

func duckCast(t ddl.Type) string {
	switch t {
	case ddl.Time:
		return "CAST(? AS TIMESTAMPTZ)"
	case ddl.Duration:
		return "to_milliseconds(CAST(? AS BIGINT))"
	case ddl.Decimal:
		return "CAST(? AS DECIMAL(18, 9))"
	case ddl.List:
		return "CAST(CAST(? AS JSON) AS VARCHAR[])"
	case ddl.JSON:
		return "CAST(? AS JSON)"
	case ddl.Text, ddl.Integer, ddl.Real, ddl.Bool, ddl.Blob:
	}
	return "?"
}

// value is raw as the argument c takes in d, or ErrColumnType wrapped with
// what c takes. It never says what raw holds.
func value(d ddl.Dialect, c ddl.Column, raw jsontext.Value) (any, error) {
	if raw.Kind() == 'n' {
		if c.Nullable {
			return nil, nil
		}
		return nil, fmt.Errorf("null in a column that is not Nullable: %w", ErrColumnType)
	}
	if v, ok := kinds[c.Type](raw, d == ddl.DuckDB); ok {
		return v, nil
	}
	return nil, fmt.Errorf("a %s column takes %s: %w", c.Type, takes[c.Type], ErrColumnType)
}

// kinds turns a value of each type into its argument, for DuckDB where duck
// is true, answering false for a value the type does not take.
var kinds = map[ddl.Type]func(raw jsontext.Value, duck bool) (any, bool){ //nolint:gochecknoglobals // arch.ports.12: a fixed table, never written
	ddl.Text:     text,
	ddl.Integer:  integer,
	ddl.Real:     float,
	ddl.Bool:     truth,
	ddl.Time:     moment,
	ddl.Decimal:  amount,
	ddl.Duration: length,
	ddl.List:     list,
	ddl.JSON:     func(raw jsontext.Value, _ bool) (any, bool) { return string(raw), true },
	ddl.Blob:     blob,
}

// str is raw's string, if raw is one.
func str(raw jsontext.Value) (string, bool) {
	var s string
	return s, raw.Kind() == '"' && json.Unmarshal(raw, &s) == nil
}

func text(raw jsontext.Value, _ bool) (any, bool) { return str(raw) }

func integer(raw jsontext.Value, _ bool) (any, bool) {
	if raw.Kind() != '0' || !wholeForm.Match(raw) {
		return nil, false
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	return n, err == nil && n >= -most && n <= most
}

func float(raw jsontext.Value, _ bool) (any, bool) {
	if raw.Kind() != '0' {
		return nil, false
	}
	f, err := strconv.ParseFloat(string(raw), 64)
	return f, err == nil
}

func truth(raw jsontext.Value, duck bool) (any, bool) {
	kind := raw.Kind()
	switch {
	case kind != 't' && kind != 'f':
		return nil, false
	case duck:
		return kind == 't', true
	case kind == 't':
		return int64(1), true
	}
	return int64(0), true
}

func moment(raw jsontext.Value, duck bool) (any, bool) {
	s, ok := str(raw)
	at, err := time.Parse(time.RFC3339Nano, s)
	if !ok || err != nil {
		return nil, false
	}
	at = at.Truncate(time.Millisecond)
	if duck {
		return at.UTC().Format("2006-01-02T15:04:05.000Z"), true
	}
	return at.UnixMilli(), true
}

func amount(raw jsontext.Value, duck bool) (any, bool) {
	s, ok := str(raw)
	if raw.Kind() == '0' {
		s, ok = string(raw), true
	}
	if !ok || !amountForm.MatchString(s) {
		return nil, false
	}
	if duck {
		return s, true
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

func length(raw jsontext.Value, _ bool) (any, bool) {
	s, ok := str(raw)
	dur, err := time.ParseDuration(s)
	return dur.Milliseconds(), ok && err == nil
}

// list is an array of strings as JSON text, refusing any other element,
// null among them.
func list(raw jsontext.Value, _ bool) (any, bool) {
	var items []jsontext.Value
	if raw.Kind() != '[' || json.Unmarshal(raw, &items) != nil {
		return nil, false
	}
	out := make([]string, len(items))
	for i, item := range items {
		s, ok := str(item)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	b, err := json.Marshal(out)
	return string(b), err == nil
}

func blob(raw jsontext.Value, _ bool) (any, bool) {
	s, ok := str(raw)
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	return append([]byte{}, b...), ok && err == nil
}

// takes says what each type takes, for the error that refuses a value.
var takes = map[ddl.Type]string{ //nolint:gochecknoglobals // arch.ports.12: a fixed table, never written
	ddl.Text:     "a string",
	ddl.Integer:  "a number with no fraction or exponent, from -2^53 to 2^53",
	ddl.Real:     "a number a float64 holds",
	ddl.Bool:     "true or false",
	ddl.Time:     "an RFC 3339 string",
	ddl.Decimal:  "a string or number of at most nine digits before the point and nine after",
	ddl.Duration: "a Go duration string",
	ddl.List:     "an array of strings",
	ddl.JSON:     "any value",
	ddl.Blob:     "a standard base64 string",
}
