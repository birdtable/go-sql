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
// Line is the line's, 1-based, and whose Err is jsonl's error, this
// package's, a *[RowError], or the database's error for that line's row.
// Nothing is inserted after it, and the caller rolls the transaction back, so
// nothing of the call is kept.
//
// errors.As finds the RowError in the *jsonl.LineError, and its fields are
// the column, the member and the line, so a program takes no text apart. A
// line jsonl refuses holds none: the type to look for there is jsonl's own,
// MemberError in the versions of go-files that have it. A row the database
// refuses holds none either, as only the driver's error says which
// constraint refused it.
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
// Lines sends one row a statement. It holds one prepared INSERT open in the
// transaction at a time, for the set of columns the last line named, and
// prepares a new one when a line names another set, so the data cannot
// choose how many stay open. A statement closed stays on the transaction's
// list until it commits or rolls back, as database/sql keeps it: a few
// hundred bytes for each change of the set of columns, which the data's size
// bounds and the end of the transaction frees.
//
// # Bulk
//
// [Bulk] takes what Lines takes and makes the same rows, in line order, with
// fewer statements. It sends consecutive lines in one INSERT, up to 100 of
// them, and fewer where the columns are so many that 100 rows would pass the
// dialect's parameter limit. The lines need not name the same columns: where
// one leaves out a column that another names, its row has DEFAULT there if
// the column has a Default, and NULL if not. SQLite takes no DEFAULT there,
// so in SQLite a line that names other columns with a Default than the line
// before it starts a new INSERT.
//
// Bulk too holds one prepared INSERT open at a time. It prepares a new one
// for another number of rows, for a column no line before has named, and
// where other rows take a Default.
//
// A line Lines refuses before the database sees it is the same
// *jsonl.LineError from Bulk. The lines waiting before it are sent first, so
// a refusal of theirs is the one answered. Rows the database refuses are a
// *[ChunkError], which holds the first and last line of the INSERT and the
// driver's error, and not which of its lines was refused: DuckDB takes
// nothing more in a transaction after a refusal and has no savepoint, so the
// line cannot be looked for there.
//
// To name the line, roll the transaction back and load the same data with
// Lines in a new one, after whatever the first transaction did before the
// load. Its *jsonl.LineError has the line. Roll that one back too, whatever
// Lines answers. If it answers no error, as it can where another program
// changed the database in between, the *ChunkError stands and nothing is
// kept. The example of Bulk does this.
//
// The tests run both functions in SQLite and DuckDB. PostgreSQL's statements
// are checked as text, and no test runs them.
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

// chunk is the most rows Bulk sends in one INSERT. In DuckDB 100 loaded
// faster than 10, 500 or 1,000.
const chunk = 100

// RowError is this package's own refusal of a line, from Lines and Bulk
// alike, and names what it was refused for. A name that is not known is
// empty. Member is the file's own text and Column a name of the ddl.Table's,
// each whole and unescaped, for whoever prints them to judge. No value of the
// line is in any field.
type RowError struct {
	// Column is the column that has no value, for ErrMissingColumn, or that
	// the value does not fit, for ErrColumnType. It is empty for
	// ErrUnknownColumn.
	Column string
	// Member is the name of the member that names no column, for
	// ErrUnknownColumn, or whose value does not fit, for ErrColumnType. It is
	// empty for ErrMissingColumn.
	Member string
	// Line is the line, 1-based.
	Line int
	// Err wraps ErrUnknownColumn, ErrMissingColumn or ErrColumnType.
	Err error
}

// Error is Err's text, which cuts the name of a member that names no column
// to its first 64 characters. It leaves out the line, which the
// *jsonl.LineError around it says.
func (e *RowError) Error() string { return e.Err.Error() }

// Unwrap is Err.
func (e *RowError) Unwrap() error { return e.Err }

// ChunkError is the database's refusal of the rows Bulk sent in one INSERT,
// those of the lines First to Last, 1-based, which are one line where the
// INSERT had one row. Err is the driver's error, which may quote the lines'
// values.
type ChunkError struct {
	First, Last int
	Err         error
}

// Error names the lines, then says what the driver said.
func (e *ChunkError) Error() string {
	if e.First == e.Last {
		return fmt.Sprintf("line %d: %v", e.First, e.Err)
	}
	return fmt.Sprintf("one of lines %d to %d: %v", e.First, e.Last, e.Err)
}

// Unwrap is the driver's error.
func (e *ChunkError) Unwrap() error { return e.Err }

// Lines inserts each JSON line of data as one row of t, in tx, and answers
// the number of rows inserted. A table ddl.Render refuses is refused, with
// its error.
func Lines(ctx context.Context, tx *sql.Tx, d ddl.Dialect, t ddl.Table, data []byte) (int, error) {
	return insert(ctx, data, inserter{d: d, t: t, tx: tx, most: 1, refused: func(first, _ int, err error) error {
		return &jsonl.LineError{Line: first, Err: err}
	}})
}

// Bulk inserts each JSON line of data as one row of t, in tx, as Lines does
// but up to 100 rows a statement, and answers the number of rows inserted.
// Rows the database refuses are a *ChunkError, which names a range of lines:
// to name the line, roll tx back and call Lines in a new transaction.
func Bulk(ctx context.Context, tx *sql.Tx, d ddl.Dialect, t ddl.Table, data []byte) (int, error) {
	return insert(ctx, data, inserter{d: d, t: t, tx: tx, most: chunk, fill: true, refused: func(first, last int, err error) error {
		return &ChunkError{First: first, Last: last, Err: err}
	}})
}

// insert runs ins over data, for a dialect and a table that are known good.
func insert(ctx context.Context, data []byte, ins inserter) (int, error) {
	d, t := ins.d, ins.t
	if d != ddl.SQLite && d != ddl.Postgres && d != ddl.DuckDB {
		return 0, errors.New("load: the dialect is none of ddl.SQLite, ddl.Postgres and ddl.DuckDB")
	}
	if _, err := ddl.Render(d, []ddl.Table{t}); err != nil {
		return 0, fmt.Errorf("load: %w", err)
	}
	ins.named = map[string]bool{}
	n, err := ins.lines(ctx, data)
	closed := ins.close()
	switch {
	case err != nil:
		return 0, err // as it is, so a *jsonl.LineError or a *ChunkError is one
	case closed != nil:
		return 0, closed
	}
	return n, nil
}

// inserter sends up to most rows an INSERT. The rows waiting are args, of
// the lines up to last, all of the columns cols, whose names make key. It
// holds one prepared INSERT, stmt, for the columns, number of rows and places
// of DEFAULT that make held, and no other, so lines naming many sets open no
// more than one in the caller's transaction, which on PostgreSQL holds it on
// the server.
type inserter struct {
	d       ddl.Dialect
	t       ddl.Table
	tx      *sql.Tx
	most    int
	fill    bool                                   // a row names the columns its line leaves out too, where the dialect can
	refused func(first, last int, err error) error // the error of the lines the database refused

	key  string
	cols []ddl.Column
	args []any
	rows int
	last int

	named map[string]bool // the columns some line so far has named

	held string
	stmt *sql.Stmt
}

// lines inserts each line of data, stopping at the first that fails. The
// rows waiting before a line that is bad are sent before it is answered,
// since the database may refuse one of them.
func (ins *inserter) lines(ctx context.Context, data []byte) (int, error) {
	r := jsonl.NewReader(bytes.NewReader(data))
	for n := 0; ; n++ {
		var line map[string]jsontext.Value
		err := r.Next(&line)
		var cols []ddl.Column
		var args []any
		if err == nil {
			if cols, args, err = ins.row(r.Line(), line); err != nil {
				err = &jsonl.LineError{Line: r.Line(), Err: err}
			}
		}
		if err != nil {
			if sent := ins.send(ctx); sent != nil {
				return 0, sent
			}
			if errors.Is(err, io.EOF) {
				return n, nil
			}
			return 0, err
		}
		if err := ins.add(ctx, r.Line(), cols, args); err != nil {
			return 0, err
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

// byDefault is the argument of a column whose Default a row takes. The
// statement has DEFAULT there, and the driver is not given it.
type byDefault struct{}

// row is line, the n-th, as the columns it names, in the table's order, and
// the argument of each, or a *RowError. With fill it has the columns the line
// leaves out too, so rows of different columns go in one statement: nil for a
// Nullable column, which is the NULL it takes when left out, and byDefault
// for one with a Default. An Identity column stays out, and in SQLite, which
// takes no DEFAULT among values, so does one with a Default.
func (ins *inserter) row(n int, line map[string]jsontext.Value) ([]ddl.Column, []any, error) {
	names := make([]string, 0, len(line))
	for name := range line {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if !slices.ContainsFunc(ins.t.Columns, func(c ddl.Column) bool { return c.Name == name }) {
			return nil, nil, &RowError{Member: name, Line: n, Err: fmt.Errorf("member %.64q %w", name, ErrUnknownColumn)}
		}
	}
	var cols []ddl.Column
	var args []any
	for _, c := range ins.t.Columns {
		raw, ok := line[c.Name]
		if !ok {
			if !c.Nullable && c.Default == nil && !c.Identity {
				return nil, nil, &RowError{Column: c.Name, Line: n, Err: fmt.Errorf("column %s %w", c.Name, ErrMissingColumn)}
			}
			switch {
			case !ins.fill || c.Identity || c.Default != nil && ins.d == ddl.SQLite:
			case c.Default != nil:
				cols, args = append(cols, c), append(args, byDefault{})
			default:
				cols, args = append(cols, c), append(args, nil)
			}
			continue
		}
		if c.Identity {
			err := fmt.Errorf("column %s is an Identity, which the database numbers: %w", c.Name, ErrColumnType)
			return nil, nil, &RowError{Column: c.Name, Member: c.Name, Line: n, Err: err}
		}
		v, err := value(ins.d, c, raw)
		if err != nil {
			return nil, nil, &RowError{Column: c.Name, Member: c.Name, Line: n, Err: fmt.Errorf("column %s: %w", c.Name, err)}
		}
		ins.named[c.Name] = true
		cols = append(cols, c)
		args = append(args, v)
	}
	return cols, args, nil
}

// add puts the row of line n, args for cols, behind the rows waiting. It
// sends those first where they are of other columns, and all of them once
// they are as many as one INSERT takes.
func (ins *inserter) add(ctx context.Context, n int, cols []ddl.Column, args []any) error {
	var names strings.Builder
	for _, c := range cols {
		names.WriteString(c.Name + " ")
	}
	if key := names.String(); key != ins.key {
		if err := ins.send(ctx); err != nil {
			return err
		}
		ins.key = key
	}
	ins.cols, ins.args, ins.rows, ins.last = cols, append(ins.args, args...), ins.rows+1, n
	if ins.rows < perInsert(ins.d, ins.most, len(cols)) {
		return nil
	}
	return ins.send(ctx)
}

// send inserts the rows waiting, if there are any.
func (ins *inserter) send(ctx context.Context) error {
	if ins.rows == 0 {
		return nil
	}
	if err := ins.exec(ctx); err != nil {
		return ins.refused(ins.last-ins.rows+1, ins.last, err)
	}
	clear(ins.args) // so the values sent are not held
	ins.args, ins.rows = ins.args[:0], 0
	return nil
}

// exec runs the INSERT of the rows waiting: the statement held when it is
// for their columns, their number and the same places of DEFAULT, or else
// one prepared now, after the one held is closed.
func (ins *inserter) exec(ctx context.Context) error {
	cols, values := ins.used()
	key := []byte(strconv.Itoa(ins.rows) + " ")
	for _, c := range cols {
		key = append(key, c.Name+" "...)
	}
	args := make([]any, 0, len(values))
	for i, arg := range values {
		if arg == (byDefault{}) {
			key = append(strconv.AppendInt(key, int64(i), 10), ' ')
			continue
		}
		args = append(args, arg)
	}
	if held := string(key); ins.stmt == nil || ins.held != held {
		if err := ins.close(); err != nil {
			return err
		}
		stmt, err := ins.tx.PrepareContext(ctx, statement(ins.d, ins.t.Name, cols, values))
		if err != nil {
			return err
		}
		ins.held, ins.stmt = held, stmt
	}
	_, err := ins.stmt.ExecContext(ctx, args...)
	return err
}

// used is the columns of the rows waiting and their args, without the
// columns no line so far has named, which take the same value when the INSERT
// does not name them. A column stays once a line has named it, so the columns
// grow and the statement does not change back and forth. It keeps one column
// at least.
func (ins *inserter) used() ([]ddl.Column, []any) {
	var keep []int
	for i, c := range ins.cols {
		if ins.named[c.Name] {
			keep = append(keep, i)
		}
	}
	if len(keep) == len(ins.cols) {
		return ins.cols, ins.args
	}
	if len(keep) == 0 {
		keep = []int{0}
	}
	cols := make([]ddl.Column, len(keep))
	args := make([]any, 0, ins.rows*len(keep))
	for i, at := range keep {
		cols[i] = ins.cols[at]
	}
	for row := 0; row < len(ins.args); row += len(ins.cols) {
		for _, at := range keep {
			args = append(args, ins.args[row+at])
		}
	}
	return cols, args
}

// perInsert is how many rows of cols columns one INSERT takes in d: most,
// or as many as d's parameter limit holds where that is fewer, and one row
// of no column, since DEFAULT VALUES makes one.
func perInsert(d ddl.Dialect, most, cols int) int {
	if cols == 0 {
		return 1
	}
	limit := 65535 // PostgreSQL's. DuckDB took 100,000.
	if d == ddl.SQLite {
		limit = 32766
	}
	return max(1, min(most, limit/cols))
}

// statement is the INSERT of args, rows of cols one after another, into
// table, with a placeholder for each value, cast where DuckDB has the type
// and database/sql does not, and DEFAULT for each byDefault.
func statement(d ddl.Dialect, table string, cols []ddl.Column, args []any) string {
	if len(cols) == 0 {
		return `INSERT INTO "` + table + `" DEFAULT VALUES`
	}
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = `"` + c.Name + `"`
	}
	tuples := make([]string, len(args)/len(cols))
	n := 0
	for row := range tuples {
		marks := make([]string, len(cols))
		for i, c := range cols {
			if args[row*len(cols)+i] == (byDefault{}) {
				marks[i] = "DEFAULT"
				continue
			}
			n++
			switch d {
			case ddl.Postgres:
				marks[i] = "$" + strconv.Itoa(n)
			case ddl.DuckDB:
				marks[i] = duckCast(c.Type)
			default:
				marks[i] = "?"
			}
		}
		tuples[row] = "(" + strings.Join(marks, ", ") + ")"
	}
	return `INSERT INTO "` + table + `" (` + strings.Join(names, ", ") + ") VALUES " + strings.Join(tuples, ", ")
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
