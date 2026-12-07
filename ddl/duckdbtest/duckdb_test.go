package duckdbtest

import (
	"database/sql"
	"encoding/json"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/duckdb/duckdb-go/v2"

	"github.com/birdtable/go-sql/ddl"
)

// open is a new DuckDB in memory.
func open(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

// What it costs when this fails: DuckDB cannot make the tables, or cannot be
// started a second time on them.
func TestDuckDBRunsTheGoldenTwice(t *testing.T) {
	t.Parallel()
	db := open(t)
	golden, err := os.ReadFile("../testdata/duckdb.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := db.ExecContext(t.Context(), string(golden)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO authors (name) VALUES ('a'), ('b')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT max(id) FROM authors`).Scan(&n); err != nil || n != 2 {
		t.Errorf("the last author is %d (%v), want 2", n, err)
	}
	const book = `INSERT INTO books (author_id, isbn, "at", reading, cover) VALUES (1, ?, to_timestamp(?), to_seconds(?), ?)`
	if _, err := db.ExecContext(t.Context(), book, "1", 0, 1, []byte{0}); err != nil {
		t.Fatal(err)
	}
	for why, args := range map[string][]any{
		"a time before 1970": {"2", -1, 1, []byte{0}},
		"no length of time":  {"3", 0, 0, []byte{0}},
		"a cover of 9 bytes": {"4", 0, 1, make([]byte, 9)},
	} {
		if _, err := db.ExecContext(t.Context(), book, args...); err == nil {
			t.Errorf("stored %s", why)
		}
	}
	references, err := os.ReadFile("../testdata/references.sql")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(references)) {
		if !strings.HasPrefix(line, "SELECT") {
			continue
		}
		if err := db.QueryRowContext(t.Context(), line).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s counts %d (%v), want 0", line, n, err)
		}
	}
}

// What it costs when this fails: a table with a column named for one of
// DuckDB's own words cannot be made. The words are the running DuckDB's.
func TestDuckDBTakesEveryKeywordAsAName(t *testing.T) {
	t.Parallel()
	db := open(t)
	rows, err := db.QueryContext(t.Context(), `SELECT lower(keyword_name) FROM duckdb_keywords()`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Error(err)
		}
	}()
	var words []string
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err != nil {
			t.Fatal(err)
		}
		words = append(words, w)
	}
	if err := rows.Err(); err != nil || len(words) == 0 {
		t.Fatalf("%d keywords (%v)", len(words), err)
	}
	for _, w := range words {
		statements, err := ddl.Render(ddl.DuckDB, []ddl.Table{{
			Name:       w,
			Columns:    []ddl.Column{{Name: w, Type: ddl.Integer, Check: w + " >= 0"}},
			PrimaryKey: []string{w},
		}})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range statements {
			if _, err := db.ExecContext(t.Context(), s); err != nil {
				t.Errorf("%s: %v", s, err)
			}
		}
	}
}

// query is query with its helpers written for DuckDB.
func query(t *testing.T, text string) string {
	t.Helper()
	rendered, err := ddl.RenderJSON(ddl.DuckDB, text)
	if err != nil {
		t.Fatal(err)
	}
	return rendered
}

// What it costs when this fails: a helper's text is not what DuckDB reads, or
// reads another value than the key holds.
func TestDuckDBReadsAKeyThroughEachHelper(t *testing.T) {
	t.Parallel()
	var name string
	var n, on int
	var gone sql.NullString
	q := query(t, `SELECT {json:doc:name}, {jsonint:doc:n}, {jsonbool:doc:on}, {json:doc:gone} `+
		`FROM (SELECT '{"name":"a","n":"7","on":false}' AS doc)`)
	if err := open(t).QueryRowContext(t.Context(), q).Scan(&name, &n, &on, &gone); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	if name != "a" || n != 7 || on != 0 || gone.Valid {
		t.Errorf("read %q, %d, %d, %v: want a, 7, 0 and NULL", name, n, on, gone)
	}
}

// What it costs when this fails: a view's JSON column holds another object
// than the row it was built from.
func TestDuckDBBuildsAJSONObjectInAView(t *testing.T) {
	t.Parallel()
	db := open(t)
	view := query(t, `CREATE VIEW doc AS SELECT {jsonobject:t.name,t.order,t.gone} AS o `+
		`FROM (SELECT 'a "b"' AS name, 7 AS "order", NULL AS gone) AS t`)
	if _, err := db.ExecContext(t.Context(), view); err != nil {
		t.Fatalf("%s: %v", view, err)
	}
	var text string
	if err := db.QueryRowContext(t.Context(), `SELECT CAST(o AS VARCHAR) FROM doc`).Scan(&text); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	if want := map[string]any{"name": `a "b"`, "order": 7.0, "gone": nil}; !maps.Equal(got, want) {
		t.Errorf("read %v, want %v", got, want)
	}
}

// What it costs when this fails: a stored time is shown without its
// milliseconds, or wrong before 1970, or a Time column's milliseconds are
// not the ones stored.
func TestDuckDBReadsStoredMillisecondsAsATime(t *testing.T) {
	t.Parallel()
	var after, before time.Time
	var ms int64
	q := query(t, `SELECT {time:a}, {time:b}, {ms:c} `+
		`FROM (SELECT 1234::BIGINT AS a, -1::BIGINT AS b, TIMESTAMPTZ '1970-01-01 00:00:01.234+00' AS c)`)
	if err := open(t).QueryRowContext(t.Context(), q).Scan(&after, &before, &ms); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	if after.UnixMilli() != 1234 || before.UnixMilli() != -1 || ms != 1234 {
		t.Errorf("read %v, %v and %d", after, before, ms)
	}
}
