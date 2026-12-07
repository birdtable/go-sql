package ddl_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/birdtable/go-sql/ddl"
	_ "modernc.org/sqlite"
)

// What it costs when this fails: a view reads a key one way on SQLite and
// another on PostgreSQL, or a typo in a helper reaches a database as SQL.
func TestRenderJSONWritesEachHelperForItsDialect(t *testing.T) {
	t.Parallel()
	view := `SELECT {json:native:tier}, {jsonint:native:hits}, {jsonbool:order:async} ` +
		`FROM t WHERE note = '{json:x:y}' -- {not:a:helper}`
	for d, want := range map[ddl.Dialect]string{
		ddl.SQLite: `SELECT CAST(json_extract(native, '$.tier') AS TEXT), CAST(json_extract(native, '$.hits') AS INTEGER), ` +
			`(CASE json_type("order", '$.async') WHEN 'true' THEN 1 WHEN 'false' THEN 0 END) ` +
			`FROM t WHERE note = '{json:x:y}' -- {not:a:helper}`,
		ddl.Postgres: `SELECT ((native::jsonb)->>'tier'), CAST((native::jsonb)->>'hits' AS BIGINT), ` +
			`(CASE ("order"::jsonb)->'async' WHEN 'true'::jsonb THEN 1 WHEN 'false'::jsonb THEN 0 END) ` +
			`FROM t WHERE note = '{json:x:y}' -- {not:a:helper}`,
	} {
		if got, err := ddl.RenderJSON(d, view); err != nil || got != want {
			t.Errorf("%T:\n got %s (%v)\nwant %s", d, got, err, want)
		}
	}
	for _, bad := range []string{
		`SELECT {jsonfloat:native:speed}`,
		`SELECT {json:native}`,
		`SELECT {json:native:a.b}`,
		`SELECT {json:native:hits`,
		`SELECT {JSON:native:hits}`,
	} {
		for _, d := range []ddl.Dialect{ddl.SQLite, ddl.Postgres} {
			if got, err := ddl.RenderJSON(d, bad); err == nil || !strings.HasPrefix(err.Error(), "ddl: ") {
				t.Errorf("%T rendered %q as %q (%v)", d, bad, got, err)
			}
		}
	}
	for _, d := range []ddl.Dialect{ddl.DuckDB, nil} {
		if _, err := ddl.RenderJSON(d, view); err == nil {
			t.Errorf("%T rendered helpers it does not have", d)
		}
	}
}

// What it costs when this fails: a helper's text is not what SQLite reads, or
// reads another value than the key holds.
func TestSQLiteReadsAKeyThroughEachHelper(t *testing.T) {
	t.Parallel()
	db := made(t, "1")
	query, err := ddl.RenderJSON(ddl.SQLite, `SELECT {json:doc:name}, {jsonint:doc:n}, {jsonbool:doc:on}, {json:doc:gone} `+
		`FROM (SELECT '{"name":"a","n":"7","on":false}' AS doc)`)
	if err != nil {
		t.Fatal(err)
	}
	var name string
	var n, on int
	var gone sql.NullString
	if err := db.QueryRowContext(t.Context(), query).Scan(&name, &n, &on, &gone); err != nil {
		t.Fatal(err)
	}
	if name != "a" || n != 7 || on != 0 || gone.Valid {
		t.Errorf("read %q, %d, %d, %v: want a, 7, 0 and NULL", name, n, on, gone)
	}
}
