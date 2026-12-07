package ddl_test

import (
	"database/sql"
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/birdtable/go-sql/ddl"
	_ "modernc.org/sqlite"
)

// What it costs when this fails: a view reads one way on one database and
// another way on the next, or a typo in a helper reaches a database as SQL.
func TestRenderJSONWritesEachHelperForItsDialect(t *testing.T) {
	t.Parallel()
	view := `SELECT {json:native:tier}, {jsonint:b.native:hits}, {jsonbool:order:async}, {jsonobject:b.order,n}, ` +
		`{ms:b.at}, {time:made_ms} FROM b WHERE note = '{json:x:y}' -- {not:a:helper}`
	const tail = ` FROM b WHERE note = '{json:x:y}' -- {not:a:helper}`
	for d, want := range map[ddl.Dialect]string{
		ddl.SQLite: ticked(`SELECT CAST(json_extract("native", '$.tier') AS TEXT), CAST(json_extract("b"."native", '$.hits') AS INTEGER), ` +
			`(CASE json_type("order", '$.async') WHEN 'true' THEN 1 WHEN 'false' THEN 0 END), ` +
			`json_object('order', "b"."order", 'n', "n"), "b"."at", strftime('%Y-%m-%dT%H:%M:%fZ', "made_ms" / 1000.0, 'unixepoch')` + tail),
		ddl.Postgres: `SELECT (("native"::jsonb)->>'tier'), CAST(("b"."native"::jsonb)->>'hits' AS BIGINT), ` +
			`(CASE ("order"::jsonb)->'async' WHEN 'true'::jsonb THEN 1 WHEN 'false'::jsonb THEN 0 END), ` +
			`json_build_object('order', "b"."order", 'n', "n"), "b"."at", to_timestamp("made_ms" / 1000.0)` + tail,
		ddl.DuckDB: `SELECT json_extract_string("native", '$.tier'), TRY_CAST(json_extract_string("b"."native", '$.hits') AS BIGINT), ` +
			`(CASE CAST(json_extract("order", '$.async') AS VARCHAR) WHEN 'true' THEN 1 WHEN 'false' THEN 0 END), ` +
			`json_object('order', "b"."order", 'n', "n"), epoch_ms("b"."at"), epoch_ms("made_ms")` + tail,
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
		`SELECT {ms:a.b.c}`,
		`SELECT {jsonobject:}`,
		`SELECT {jsonobject:a, b}`,
		`SELECT {jsonobject:x.a,y.a}`,
	} {
		for _, d := range []ddl.Dialect{ddl.SQLite, ddl.Postgres, ddl.DuckDB} {
			if got, err := ddl.RenderJSON(d, bad); err == nil || !strings.HasPrefix(err.Error(), "ddl: ") {
				t.Errorf("%T rendered %q as %q (%v)", d, bad, got, err)
			}
		}
	}
	if _, err := ddl.RenderJSON(nil, view); err == nil {
		t.Error("no dialect rendered helpers")
	}
}

// What it costs when this fails: a view over a column named for a reserved
// word, as at, cannot be made, since its author cannot quote inside a helper.
func TestAHelperQuotesItsColumnOnce(t *testing.T) {
	t.Parallel()
	for _, d := range []ddl.Dialect{ddl.SQLite, ddl.Postgres, ddl.DuckDB} {
		for _, same := range [][]string{
			{`{ms:at}`, `{ms:"at"}`},
			{`{ms:c.at}`, `{ms:c."at"}`, `{ms:"c".at}`},
			{`{time:c.at}`, `{time:"c"."at"}`},
			{`{json:order:k}`, `{json:"order":k}`},
			{`{jsonobject:c.at}`, `{jsonobject:c."at"}`},
		} {
			want, err := ddl.RenderJSON(d, same[0])
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range same[1:] {
				if got, err := ddl.RenderJSON(d, text); err != nil || got != want {
					t.Errorf("%T: %s is %s (%v), and %s is %s", d, text, got, err, same[0], want)
				}
			}
			if strings.Contains(want, `""`) || strings.Contains(want, "``") {
				t.Errorf("%T: %s is quoted twice: %s", d, same[0], want)
			}
		}
		for text, quoted := range map[string]string{`{ms:c.at}`: `"c"."at"`, `{json:order:k}`: `"order"`} {
			if d == ddl.SQLite {
				quoted = ticked(quoted)
			}
			if got, err := ddl.RenderJSON(d, text); err != nil || !strings.Contains(got, quoted) {
				t.Errorf("%T: %s is %s (%v), with no %s", d, text, got, err, quoted)
			}
		}
		for _, bad := range []string{`{ms:a b}`, `{ms:"at}`, `{ms:at"}`, `{ms:""at""}`, `{ms:"a b"}`, `{time:at+1}`, `{json:lower(doc):k}`} {
			if got, err := ddl.RenderJSON(d, bad); err == nil || !strings.Contains(err.Error(), bad) {
				t.Errorf("%T rendered %q as %q (%v)", d, bad, got, err)
			}
		}
	}
	if got, err := ddl.RenderJSON(ddl.SQLite, `{ms:"at"}`); err != nil || got != "`at`" {
		t.Errorf("SQLite: an author's quoted name is %s (%v), want it in backticks", got, err)
	}
	// A name that is no column must stay an error, never become a string in a view.
	// The break that turns this red: double quotes for SQLite.
	db := made(t, "1")
	typo, err := ddl.RenderJSON(ddl.SQLite, `CREATE VIEW typo AS SELECT {ms:statred_at} AS m FROM books`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), typo)
	if err == nil {
		var m string
		err = db.QueryRowContext(t.Context(), `SELECT coalesce(max(m), '') FROM typo`).Scan(&m)
	}
	if err == nil || !strings.Contains(err.Error(), "statred_at") {
		t.Errorf("%s: a misspelled column is not refused (%v)", typo, err)
	}
}

// ticked is text with each double quote a backtick, as SQLite is given a
// helper's names.
func ticked(text string) string { return strings.ReplaceAll(text, `"`, "`") }

// read is the one row of query, its helpers written for SQLite, scanned into
// into.
func read(t *testing.T, db *sql.DB, query string, into ...any) {
	t.Helper()
	rendered, err := ddl.RenderJSON(ddl.SQLite, query)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), rendered).Scan(into...); err != nil {
		t.Fatalf("%s: %v", rendered, err)
	}
}

// What it costs when this fails: a helper's text is not what SQLite reads, or
// reads another value than the key holds.
func TestSQLiteReadsAKeyThroughEachHelper(t *testing.T) {
	t.Parallel()
	var name string
	var n, on int
	var gone sql.NullString
	read(t, made(t, "1"), `SELECT {json:doc:name}, {jsonint:doc:n}, {jsonbool:doc:on}, {json:doc:gone} `+
		`FROM (SELECT '{"name":"a","n":"7","on":false}' AS doc)`, &name, &n, &on, &gone)
	if name != "a" || n != 7 || on != 0 || gone.Valid {
		t.Errorf("read %q, %d, %d, %v: want a, 7, 0 and NULL", name, n, on, gone)
	}
}

// What it costs when this fails: a view's JSON column holds another object
// than the row it was built from.
func TestSQLiteBuildsAJSONObjectInAView(t *testing.T) {
	t.Parallel()
	db := made(t, "1")
	view, err := ddl.RenderJSON(ddl.SQLite, `CREATE VIEW doc AS SELECT {jsonobject:t.name,t.order,t.gone} AS o `+
		`FROM (SELECT 'a "b"' AS name, 7 AS "order", NULL AS gone) AS t`)
	if err != nil {
		t.Fatal(err)
	}
	run(t, db, view)
	var text string
	read(t, db, `SELECT o FROM doc`, &text)
	var got map[string]any
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	if want := map[string]any{"name": `a "b"`, "order": 7.0, "gone": nil}; !maps.Equal(got, want) {
		t.Errorf("read %v, want %v", got, want)
	}
}

// What it costs when this fails: a stored time is shown without its
// milliseconds, or wrong before 1970.
func TestSQLiteReadsStoredMillisecondsAsATime(t *testing.T) {
	t.Parallel()
	var after, before string
	var ms int64
	read(t, made(t, "1"), `SELECT {time:a}, {time:b}, {ms:a} FROM (SELECT 1234 AS a, -1 AS b)`, &after, &before, &ms)
	if after != "1970-01-01T00:00:01.234Z" || before != "1969-12-31T23:59:59.999Z" || ms != 1234 {
		t.Errorf("read %s, %s and %d", after, before, ms)
	}
}
