package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"math/big"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var (
	// ErrName is a database path the runner does not open: one that could
	// carry settings of its own into the driver's DSN or name a database
	// that is not a local file.
	ErrName = errors.New("query: the database path is not a plain file name")
	// ErrLimits is a Limits with a field of zero or less, where Bytes and
	// OpenTimeout may be zero.
	ErrLimits = errors.New("query: every limit must be more than zero")
	// ErrNotOneSelect is a query that DuckDB does not parse as exactly one
	// SELECT statement, one that holds, at any depth, a query of a kind that
	// does more than read (an INSERT, UPDATE, DELETE or COPY in a WITH), or
	// one that calls a function refused by name.
	ErrNotOneSelect = errors.New("query: the query is not exactly one SELECT")
	// ErrTooManyRows is a query whose answer has more rows than Limits.Rows.
	ErrTooManyRows = errors.New("query: the answer has more rows than the cap")
	// ErrTooManyBytes is a query whose answer has more bytes than
	// Limits.Bytes, as the runner counts them.
	ErrTooManyBytes = errors.New("query: the answer has more bytes than the cap")
	// ErrLockdown is a database whose settings did not read back as the
	// runner set them.
	ErrLockdown = errors.New("query: the database's settings are not locked down")
	// ErrClosed is a query handed to a Runner or a Checker after its Close.
	ErrClosed = errors.New("query: the runner is closed")
)

// DefaultBytes is Limits.Bytes where it is zero: 64 MiB.
const DefaultBytes = 64 << 20

// Limits bound what one query may take, and, with OpenTimeout, what Open may.
// Each field but Bytes and OpenTimeout must be more than zero.
type Limits struct {
	// Rows is the most rows an answer holds. A query with more is refused.
	Rows int
	// Bytes is the most bytes an answer holds, counted as each row is
	// scanned: 8 for every value, NULL and an empty text included, and the
	// length of each text, blob, JSON or big integer value, a list's, a
	// map's or a struct's counted value by value. A
	// query with more is refused at the row that passes it. Zero is
	// DefaultBytes, and less than zero is refused.
	Bytes int64
	// Timeout is the longest a query runs, its rows read included. With
	// OpenTimeout zero it also bounds Open's check of the file's definitions.
	Timeout time.Duration
	// OpenTimeout is the longest the whole of Open takes, in place of Timeout:
	// the driver's open, the lockdown and the check of the file's
	// definitions, together. Zero is no time of its own: the check runs under
	// Timeout, and the rest under Open's context alone. Less than zero is
	// refused. Open says what this time can't cut short.
	OpenTimeout time.Duration
	// Memory is DuckDB's memory_limit, in bytes.
	Memory int64
	// Threads is DuckDB's threads.
	Threads int
}

// An Answer is the rows of one query, each value as database/sql scans it
// into an any.
type Answer struct {
	Columns []string
	Rows    [][]any
}

// A Runner answers one SELECT at a time from a DuckDB database opened read
// only and locked down. It is safe for use by many goroutines, which it
// takes one at a time.
type Runner struct {
	db     *sql.DB
	conn   *sql.Conn
	limits Limits
	mu     sync.Mutex
	closed bool
	// inMemory is a Checker's Runner, on an in-memory database, which
	// DuckDB holds read-write: checkLockdown reads back all but access_mode.
	inMemory bool
}

// driverName is the database/sql name the program registers DuckDB's driver
// under: duckdb-go registers itself as it.
const driverName = "duckdb"

// openSettings are the settings DuckDB holds while it opens the file, before
// any SET: read only, and no extension loaded, installed or unsigned, so the
// file's own first bytes cannot bring one in.
const openSettings = "access_mode=READ_ONLY&" + parseSettings

// parseSettings are openSettings except read only, which DuckDB refuses for an
// in-memory database: the settings of the database a Checker parses in.
const parseSettings = "autoload_known_extensions=false&autoinstall_known_extensions=false" +
	"&allow_unsigned_extensions=false&enable_external_access=false"

// parseLimits are the limits of the database a Checker parses in. Rows and
// Bytes go unused: nothing of the query is run.
func parseLimits() Limits {
	return Limits{Rows: 1, Bytes: DefaultBytes, Timeout: 10 * time.Second, Memory: 64 << 20, Threads: 1}
}

// A setting is one line of the lockdown: the SET that makes it, and the
// value duckdb_settings() reads back for name, or "" for a setting DuckDB
// reads back empty whatever it holds.
type setting struct{ name, set, want string }

// lockdown is the settings Open makes, in the order it makes them, after the
// database is opened read only. The memory and thread limits follow them,
// and lock_configuration is always last. disabled_filesystems reads back
// empty, so its refusal is held by a test of what it refuses, not by
// checkLockdown.
func lockdown() []setting {
	return []setting{
		{"enable_external_access", "SET enable_external_access = false", "false"},
		{"disabled_filesystems", "SET disabled_filesystems = 'LocalFileSystem'", ""},
		{"autoload_known_extensions", "SET autoload_known_extensions = false", "false"},
		{"autoinstall_known_extensions", "SET autoinstall_known_extensions = false", "false"},
		{"allow_community_extensions", "SET allow_community_extensions = false", "false"},
	}
}

// Open opens the DuckDB database file at path read only, through the driver
// the program has registered as "duckdb", and locks it down: no file,
// network or extension is reached, and no setting changes after Open. A
// path that does not exist is refused, and no file is made.
//
// The path is refused with ErrName where it holds a byte the driver's DSN
// or DuckDB reads as more than a name: '?', '#', '%', a quote, a backquote,
// ';', a control character, invalid UTF-8, or a ':' other than a drive
// letter's. That last keeps out ":memory:" and every "scheme:" DuckDB would
// load an extension for when it opens the database. A path that starts with
// two separators, of either slash, is refused too: on Windows it names a
// network share or a device.
//
// Open ends when ctx does, and with Limits.OpenTimeout set it is refused with
// context.DeadlineExceeded past that time, and gives no Runner. Neither cuts a
// driver call short that does not look at its context. duckdb-go opens the
// file in such a call: its OpenConnector, which sql.Open calls, takes no
// context, and its Connect does not look at the one it is given while it
// connects. An Open held there returns only when the driver does. With
// OpenTimeout set it then looks at the time, and is an error where the time
// ran out, the database closed.
func Open(ctx context.Context, path string, limits Limits) (*Runner, error) {
	if limits.Rows <= 0 || limits.Timeout <= 0 || limits.Memory <= 0 || limits.Threads <= 0 || limits.Bytes < 0 || limits.OpenTimeout < 0 {
		return nil, ErrLimits
	}
	if limits.Bytes == 0 {
		limits.Bytes = DefaultBytes
	}
	if err := checkName(path); err != nil {
		return nil, err
	}
	// The opening's time starts before sql.Open, where the driver opens the file.
	if limits.OpenTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limits.OpenTimeout)
		defer cancel()
	}
	db, err := sql.Open(driverName, path+"?"+openSettings)
	if err != nil {
		return nil, fmt.Errorf("query: open %q: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	r := &Runner{db: db, limits: limits}
	if err := r.opening(ctx, r.lockDown, r.checkDefinitions); err != nil {
		return nil, errors.Join(err, r.Close())
	}
	return r, nil
}

// opening runs the steps of an Open under ctx. With OpenTimeout set, a step
// that fails once ctx is over gives ctx's error too, and steps that all passed
// are still an error once ctx is over, since a driver call need not look at it.
func (r *Runner) opening(ctx context.Context, steps ...func(context.Context) error) error {
	timed := r.limits.OpenTimeout > 0
	for _, step := range steps {
		if err := step(ctx); err != nil {
			if timed && ctx.Err() != nil && !errors.Is(err, ctx.Err()) {
				return errors.Join(err, ctx.Err())
			}
			return err
		}
	}
	if timed && ctx.Err() != nil {
		return fmt.Errorf("query: open: %w", ctx.Err())
	}
	return nil
}

// checkDefinitions refuses, with ErrNotOneSelect, a file whose own views,
// macros or generated columns hold a query of a kind that does more than
// read, or call a function the runner refuses by name: the file is as
// untrusted as a query, and a SELECT of a view runs the view's query, as one
// of a generated column runs its expression. A view is stored as its CREATE
// statement, so each text after an AS in it that parses is walked, the
// view's query among them, and a definition none of whose texts parses is
// refused. The check runs under Limits.Timeout, or, with Limits.OpenTimeout
// set, under what ctx has left of that.
func (r *Runner) checkDefinitions(ctx context.Context) error {
	if r.limits.OpenTimeout == 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.limits.Timeout)
		defer cancel()
	}
	defs, err := r.definitions(ctx)
	if err != nil {
		return fmt.Errorf("query: read the file's views and macros: %w", err)
	}
	parsed := false
	for batch := range batches(defs) {
		outs, err := r.parse(ctx, batch)
		if err != nil {
			return fmt.Errorf("query: parse a stored definition: %w", errors.Join(err, ctx.Err()))
		}
		for i, t := range batch {
			ok, err := checkText(outs[i])
			if err != nil {
				return err
			}
			parsed = parsed || ok
			if t.last && !parsed {
				return fmt.Errorf("%w: a view or macro of the file does not parse", ErrNotOneSelect)
			}
			parsed = parsed && !t.last
		}
	}
	return nil
}

// definitions is the text of every view, macro and generated column the
// file holds.
func (r *Runner) definitions(ctx context.Context) (defs []string, err error) {
	rows, err := r.conn.QueryContext(ctx, `SELECT sql FROM duckdb_views() WHERE NOT internal
		UNION ALL SELECT macro_definition FROM duckdb_functions()
		WHERE NOT internal AND function_type IN ('macro', 'table_macro')
		UNION ALL SELECT generation_expression FROM duckdb_columns()
		WHERE NOT internal AND is_generated`)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var def sql.NullString
		if err := rows.Scan(&def); err != nil {
			return nil, err
		}
		defs = append(defs, def.String)
	}
	return defs, rows.Err()
}

// A text is one that checkDefinitions walks if DuckDB parses it. last says
// it is the last of its definition's.
type text struct {
	sql  string
	last bool
}

// texts is every text of each definition in turn: the definition, it as a
// SELECT's expression, and what follows each AS in it.
func texts(defs []string) iter.Seq[text] {
	return func(yield func(text) bool) {
		for _, def := range defs {
			if !yield(text{sql: def}) {
				return
			}
			next, at := "SELECT "+def, 0
			for at >= 0 {
				sql := next
				if at = afterAS(def, at); at >= 0 {
					next = def[at:]
				}
				if !yield(text{sql: sql, last: at < 0}) {
					return
				}
			}
		}
	}
}

// afterAS is where the first AS of def at from or later ends, or -1. An AS
// is found in def's own bytes, in ASCII, inside a word too, so a letter
// whose upper case is of another length moves no cut.
func afterAS(def string, from int) int {
	for i := from; i+1 < len(def); i++ {
		if def[i]|0x20 == 'a' && def[i+1]|0x20 == 's' {
			return i + 2
		}
	}
	return -1
}

// batchTexts and batchBytes bound the texts of one query of parse. The
// texts of one definition add up to the square of its length, and DuckDB's
// parse of a text is some 160 times its size, so a file's texts all at once
// could pass any memory limit.
const (
	batchTexts = 64
	batchBytes = 16 << 10
)

// batches is texts in order, as many at a time as the two bounds let one
// query hold, each batch made as it is asked for. A text longer than
// batchBytes is a batch alone. One that is not UTF-8, which the driver does
// not bind, starts a batch, so the texts before it are answered first.
func batches(defs []string) iter.Seq[[]text] {
	return func(yield func([]text) bool) {
		var batch []text
		n := 0
		for t := range texts(defs) {
			if len(batch) == batchTexts || len(batch) > 0 && (n+len(t.sql) > batchBytes || !utf8.ValidString(t.sql)) {
				if !yield(batch) {
					return
				}
				batch, n = nil, 0
			}
			batch = append(batch, t)
			n += len(t.sql)
		}
		if len(batch) > 0 {
			yield(batch)
		}
	}
}

// parse is json_serialize_sql's answer to each text of batch, asked in one
// query. A text goes in with its place in batch and its answer comes back
// with it, so the order of the rows says nothing; a place with no answer,
// or with two, is an error. A text alone goes in a query of its own form,
// since VALUES would take a long one half as long again.
func (r *Runner) parse(ctx context.Context, batch []text) (outs []string, err error) {
	if len(batch) == 1 {
		var out string
		err := r.conn.QueryRowContext(ctx, `SELECT json_serialize_sql(?)::VARCHAR`, batch[0].sql).Scan(&out)
		return []string{out}, err
	}
	args := make([]any, 0, 2*len(batch))
	for i, t := range batch {
		args = append(args, i, t.sql)
	}
	values := "(?::INTEGER, ?::VARCHAR)" + strings.Repeat(", (?::INTEGER, ?::VARCHAR)", len(batch)-1)
	rows, err := r.conn.QueryContext(ctx, `SELECT k, json_serialize_sql(t)::VARCHAR FROM (VALUES `+values+`) AS v(k, t)`, args...) //nolint:gosec // G202: values is a const placeholder, repeated; every text is bound
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	answers := make(map[int]string, len(batch))
	for rows.Next() {
		var k int
		var out string
		if err := rows.Scan(&k, &out); err != nil {
			return nil, err
		}
		if _, ok := answers[k]; ok || k < 0 || k >= len(batch) {
			return nil, fmt.Errorf("DuckDB's answer for text %d of %d is a second one, or no text's", k, len(batch))
		}
		answers[k] = out
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range batch {
		out, ok := answers[i]
		if !ok {
			return nil, fmt.Errorf("DuckDB gave no answer for text %d of %d", i, len(batch))
		}
		outs = append(outs, out)
	}
	return outs, nil
}

// checkText is whether out, json_serialize_sql's answer to one text, is a
// parse that holds a statement, and ErrNotOneSelect where the runner refuses
// what that parse holds.
func checkText(out string) (parsed bool, err error) {
	var p struct {
		Error      *bool `json:"error"`
		Statements []any `json:"statements"`
	}
	if json.Unmarshal([]byte(out), &p) != nil || p.Error == nil || *p.Error || len(p.Statements) == 0 {
		return false, nil
	}
	for _, s := range p.Statements {
		if why := refusal(s); why != "" {
			return true, fmt.Errorf("%w: the file's view or macro %s", ErrNotOneSelect, why)
		}
	}
	return true, nil
}

// lockDown takes the Runner's one connection and makes the lockdown
// settings on it, then reads them back.
func (r *Runner) lockDown(ctx context.Context) error {
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("query: open: %w", err)
	}
	r.conn = conn
	settings := lockdown()
	sets := make([]string, 0, len(settings)+3)
	for _, s := range settings {
		sets = append(sets, s.set)
	}
	sets = append(sets,
		"SET memory_limit = '"+strconv.FormatInt(r.limits.Memory, 10)+"B'",
		"SET threads = "+strconv.Itoa(r.limits.Threads),
		"SET lock_configuration = true",
	)
	for _, s := range sets {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("query: %s: %w", s, err)
		}
	}
	return r.checkLockdown(ctx)
}

// checkLockdown reads back each setting the runner relies on, as DuckDB
// holds it, and refuses with ErrLockdown one that is not as set.
func (r *Runner) checkLockdown(ctx context.Context) error {
	want := map[string]string{
		"allow_unsigned_extensions": "false",
		"lock_configuration":        "true",
		"threads":                   strconv.Itoa(r.limits.Threads),
	}
	if !r.inMemory {
		want["access_mode"] = "read_only"
	}
	for _, s := range lockdown() {
		if s.want != "" {
			want[s.name] = strings.ToLower(s.want)
		}
	}
	rows, err := r.conn.QueryContext(ctx, `SELECT name, value FROM duckdb_settings()`)
	if err != nil {
		return fmt.Errorf("query: read the settings: %w", err)
	}
	defer rows.Close() //nolint:errcheck // go.errors.1: rows.Err below reports what reading them met
	got := make(map[string]string, len(want))
	for rows.Next() {
		var name string
		var value sql.NullString
		if err := rows.Scan(&name, &value); err != nil {
			return fmt.Errorf("query: read the settings: %w", err)
		}
		if _, ok := want[name]; ok {
			got[name] = strings.ToLower(value.String)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("query: read the settings: %w", err)
	}
	for name, v := range want {
		if got[name] != v {
			return fmt.Errorf("%w: %s is %q, want %q", ErrLockdown, name, got[name], v)
		}
	}
	return nil
}

// Run answers query, which must be exactly one SELECT, with args as its
// bound values: nothing of args is ever written into the query's text. The
// query is refused with ErrNotOneSelect before it runs when DuckDB does not
// parse it as one SELECT, when it holds, at any depth, a query of a kind that
// does more than read, as an INSERT, UPDATE, DELETE or COPY in a WITH does,
// or when it calls, at any depth, a function that runs a function or SQL
// given as a string, takes SQL as text (query, json_serialize_sql), writes to
// a database (nextval, checkpoint) or makes tables in it, changes a setting,
// a registry or the log, or reads the metrics of running queries. It is
// refused with context.DeadlineExceeded when it runs past Limits.Timeout, and
// with ErrTooManyRows or ErrTooManyBytes when its answer passes Limits.Rows
// or Limits.Bytes.
//
// DuckDB makes the whole answer, under Limits.Memory, before Run reads a
// row: memory_limit bounds the engine, and Rows and Bytes bound only the
// copy Run makes in Go. An answer too big for DuckDB fails with DuckDB's
// memory error or the time limit, not with ErrTooManyRows.
func (r *Runner) Run(ctx context.Context, query string, args ...any) (Answer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return Answer{}, ErrClosed
	}
	ctx, cancel := context.WithTimeout(ctx, r.limits.Timeout)
	defer cancel()
	if err := r.oneSelect(ctx, query); err != nil {
		return Answer{}, err
	}
	rows, err := r.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return Answer{}, fmt.Errorf("query: %w", errors.Join(err, ctx.Err()))
	}
	defer rows.Close() //nolint:errcheck // go.errors.1: rows.Err below reports what reading them met
	cols, err := rows.Columns()
	if err != nil {
		return Answer{}, fmt.Errorf("query: %w", err)
	}
	a := Answer{Columns: cols}
	var n int64
	for rows.Next() {
		if len(a.Rows) == r.limits.Rows {
			return Answer{}, ErrTooManyRows
		}
		row := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range row {
			ptrs[i] = &row[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return Answer{}, fmt.Errorf("query: %w", err)
		}
		for _, v := range row {
			n += size(v)
		}
		if n > r.limits.Bytes {
			return Answer{}, ErrTooManyBytes
		}
		a.Rows = append(a.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return Answer{}, fmt.Errorf("query: %w", errors.Join(err, ctx.Err()))
	}
	if err := ctx.Err(); err != nil {
		return Answer{}, fmt.Errorf("query: %w", err)
	}
	return a, nil
}

// size is the bytes Limits.Bytes counts for v, one value as database/sql
// scans it into an any. Every value counts 8, NULL and an empty text
// included, and to that a text or a blob adds its length, a list, an array
// or a map each of its elements or entries, a struct (a UNION, a DECIMAL)
// each of its fields, a pointer what it points to, and a big integer its
// bytes. A time is 8.
func size(v any) int64 { return sizeOf(reflect.ValueOf(v)) }

// word is what size counts for a value of fixed size, and at least for any.
const word = 8

func sizeOf(rv reflect.Value) int64 {
	if !rv.IsValid() {
		return word
	}
	if rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return word
		}
		return sizeOf(rv.Elem())
	}
	if n, ok := sizeOfKnown(rv); ok {
		return n
	}
	n := int64(word)
	switch rv.Kind() {
	case reflect.String:
		n += int64(rv.Len())
	case reflect.Slice, reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return n + int64(rv.Len())
		}
		for i := range rv.Len() {
			n += sizeOf(rv.Index(i))
		}
	case reflect.Map:
		for it := rv.MapRange(); it.Next(); {
			n += sizeOf(it.Key()) + sizeOf(it.Value())
		}
	case reflect.Struct:
		for _, f := range rv.Fields() {
			n += sizeOf(f)
		}
	case reflect.Pointer:
		if !rv.IsNil() {
			n += sizeOf(rv.Elem())
		}
	default: // every other kind is of fixed size
	}
	return n
}

// sizeOfKnown counts a time as 8 and a big integer by its bytes.
func sizeOfKnown(rv reflect.Value) (int64, bool) {
	switch rv.Type() {
	case reflect.TypeFor[time.Time]():
		return word, true
	case reflect.TypeFor[*big.Int]():
		if rv.IsNil() {
			return word, true
		}
		if !rv.CanInterface() {
			return 0, false
		}
		if b, ok := reflect.TypeAssert[*big.Int](rv); ok {
			return word + int64(len(b.Bytes())), true
		}
	}
	return 0, false
}

// OneSelect answers nil where DuckDB parses query as exactly one SELECT that
// holds, at any depth, no query of a kind that does more than read and calls
// no function refused by name, and otherwise the error [Runner.Run] refuses
// it with, ErrNotOneSelect wrapped the same way. It is the check Run makes
// before it runs a query, and runs nothing of query itself.
//
// The parse needs a DuckDB, so each call opens a [Checker]'s in-memory
// database, as [NewChecker] says, and closes it before it returns. A program
// that vets many queries opens one Checker and asks it. The whole call is
// refused with context.DeadlineExceeded past 10 s, or sooner where ctx says
// so.
//
// To vet a view's definition, pass its SELECT. To vet a scalar macro's
// body, an expression, pass "SELECT (" + body + ")": a body that closes the
// parenthesis to add a statement is refused as more than one statement.
func OneSelect(ctx context.Context, query string) error {
	ctx, cancel := context.WithTimeout(ctx, parseLimits().Timeout)
	defer cancel()
	c, err := NewChecker(ctx)
	if err != nil {
		return err
	}
	err = c.OneSelect(ctx, query)
	if errClose := c.Close(); errClose != nil {
		return errors.Join(err, errClose)
	}
	return err
}

// oneSelect asks DuckDB's own parser, through json_serialize_sql with the
// query as a bound value, whether query is one SELECT: it serializes only
// SELECT statements, and every statement of the text.
func (r *Runner) oneSelect(ctx context.Context, query string) error {
	var out string
	if err := r.conn.QueryRowContext(ctx, `SELECT json_serialize_sql(?)::VARCHAR`, query).Scan(&out); err != nil {
		return fmt.Errorf("query: parse: %w", errors.Join(err, ctx.Err()))
	}
	return parsedOneSelect(out)
}

// parsedOneSelect reads json_serialize_sql's answer: one statement, no error
// and nothing in it that the runner refuses, or ErrNotOneSelect.
func parsedOneSelect(out string) error {
	var parsed struct {
		Error      *bool `json:"error"`
		Statements []any `json:"statements"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		return fmt.Errorf("%w: the parse is not JSON: %w", ErrNotOneSelect, err)
	}
	if parsed.Error == nil || *parsed.Error {
		return ErrNotOneSelect
	}
	if len(parsed.Statements) != 1 {
		return fmt.Errorf("%w: it holds %d statements", ErrNotOneSelect, len(parsed.Statements))
	}
	if why := refusal(parsed.Statements[0]); why != "" {
		return fmt.Errorf("%w: it %s", ErrNotOneSelect, why)
	}
	return nil
}

// refusal is why the runner refuses statement, one of json_serialize_sql's,
// or "" where it takes it: every query in it is of a kind that onlyReads
// names, and it calls no function refused by name.
func refusal(statement any) string {
	s, isObject := statement.(map[string]any)
	if _, ok := s["node"]; !isObject || !ok {
		return "holds a statement that is no query"
	}
	return refusedIn(s, false)
}

// refusedIn walks a part of a parse, every subquery, WITH and argument of
// it, for a query of a kind that onlyReads does not name and a call of a
// function that refused does. isQuery is that a query must stand here: under
// the key node or query_node. An object with a cte_map is one too, wherever
// it stands, since DuckDB writes that key for every kind of query and for
// nothing else. What the query's own text spells, a name, an alias or a
// constant, is only ever a value in a parse, never a key.
func refusedIn(part any, isQuery bool) string {
	object, isObject := part.(map[string]any)
	list, isList := part.([]any)
	if _, ok := object["cte_map"]; ok || isQuery {
		if kind, ok := object["type"].(string); !ok || !onlyReads(kind) {
			return fmt.Sprintf("holds a query of the kind %q, and the runner takes only kinds that read", kind)
		}
	}
	if name, ok := object["function_name"].(string); ok && refused(strings.ToLower(name)) {
		return "calls " + name + ", which the runner refuses by name"
	}
	if !isObject && !isList {
		return ""
	}
	for key, child := range object {
		if why := refusedIn(child, key == "node" || key == "query_node"); why != "" {
			return why
		}
	}
	for _, child := range list {
		if why := refusedIn(child, false); why != "" {
			return why
		}
	}
	return ""
}

// onlyReads is whether kind, the type DuckDB gives a query in a parse, is one
// that reads and does nothing else: a SELECT (VALUES, FROM, PIVOT and
// DESCRIBE among them), a UNION, EXCEPT or INTERSECT, and a recursive WITH.
// Every other kind is refused, one that a later DuckDB adds included.
func onlyReads(kind string) bool {
	switch kind {
	case "SELECT_NODE", "SET_OPERATION_NODE", "RECURSIVE_CTE_NODE":
		return true
	}
	return false
}

// refused is whether a SELECT may not call the function name, by one measure:
// it is refused if it runs a function or SQL given as a string, takes SQL as
// text, writes to a database or makes tables in it, or changes a setting or a
// registry, whether or not a setting of DuckDB's would stop it too. The log
// counts as a setting and a checkpoint as a write. duckdb_live_query_metrics
// is refused beside them: it reads the metrics of queries that run. A function
// that reads files is not refused, since the lockdown keeps files out.
// Nor is one that computes an aggregate named in its arguments, as
// list_aggregate does.
func refused(name string) bool {
	switch name {
	case "query", "query_table", "json_execute_serialized_sql", "json_serialize_sql",
		"json_serialize_plan", "duckdb_format_sql", "sql_tokenize", "sql_auto_complete",
		"enable_logging", "disable_logging", "truncate_duckdb_logs", "write_log",
		"checkpoint", "force_checkpoint", "enable_checkpoint_on_shutdown",
		"disable_checkpoint_on_shutdown", "duckdb_live_query_metrics",
		"create_external_resource", "destroy_external_resource", "register_external_resource",
		"deregister_external_resource", "register_external_resource_type",
		"duckdb_external_resources", "check_peg_parser", "dbgen", "dsdgen", "enable_profiling",
		"disable_profiling", "add_grammar_extension", "remove_grammar_extension", "nextval", "setval":
		return true
	}
	return false
}

// Close closes the database. A Run after it is refused with ErrClosed.
func (r *Runner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	var errConn error
	if r.conn != nil {
		errConn = r.conn.Close()
	}
	return errors.Join(errConn, r.db.Close())
}

// checkName refuses with ErrName a path that is more than a plain file name
// to the driver's DSN or to DuckDB.
func checkName(path string) error {
	if path == "" || !utf8.ValidString(path) {
		return ErrName
	}
	if len(path) >= 2 && isSeparator(path[0]) && isSeparator(path[1]) {
		return fmt.Errorf("%w: it starts with two separators, a share's or a device's", ErrName)
	}
	for i, c := range path {
		switch {
		case c < 0x20 || c == 0x7f:
			return fmt.Errorf("%w: it holds a control character", ErrName)
		case strings.ContainsRune("?#%'\"`;", c):
			return fmt.Errorf("%w: it holds %q", ErrName, c)
		case c == ':' && (i != 1 || !isLetter(path[0])):
			return fmt.Errorf("%w: it holds a ':' that is no drive letter's", ErrName)
		}
	}
	return nil
}

func isLetter(b byte) bool { return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' }

func isSeparator(b byte) bool { return b == '/' || b == '\\' }
