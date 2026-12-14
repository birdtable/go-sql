package ddl_test

import (
	"os"
	"strings"
	"testing"

	"github.com/birdtable/go-sql/ddl"
)

// postgresViews is a script of views written with each helper, and the checks
// of what they read. The databases job runs its PostgreSQL rendering in a real
// server, where a failed ASSERT is an error.
const postgresViews = `CREATE TEMP VIEW made_object AS SELECT {jsonobject:t.name,t.order,t.gone} AS o
  FROM (SELECT 'a "b"'::text AS name, 7 AS "order", NULL::text AS gone) AS t;
CREATE TEMP VIEW made_times AS SELECT {time:t.a} AS later, {time:t.b} AS earlier, {ms:t.a} AS ms
  FROM (SELECT 1234::bigint AS a, -1::bigint AS b) AS t;
CREATE TEMP VIEW made_keys AS SELECT {json:doc:name} AS name, {jsonint:doc:n} AS n, {jsonbool:doc:on} AS flag, {json:doc:gone} AS gone
  FROM (SELECT '{"name":"a","n":"7","on":false}'::text AS doc) AS t;
DO $$ BEGIN
  ASSERT (SELECT o::jsonb = '{"name": "a \"b\"", "order": 7, "gone": null}'::jsonb FROM made_object), 'the object';
  ASSERT (SELECT later = TIMESTAMPTZ '1970-01-01 00:00:01.234+00' FROM made_times), 'milliseconds';
  ASSERT (SELECT earlier = TIMESTAMPTZ '1969-12-31 23:59:59.999+00' FROM made_times), 'before 1970';
  ASSERT (SELECT ms = 1234 FROM made_times), 'a time as its milliseconds';
  ASSERT (SELECT name = 'a' AND n = 7 AND flag = 0 AND gone IS NULL FROM made_keys), 'the keys';
END $$;
`

// postgresComments checks that PostgreSQL gives back each comment as it was
// declared, a backslash and quotes included, the tables' from postgres.sql
// and the view's from RenderViews above it.
const postgresComments = `DO $$ BEGIN
  ASSERT (SELECT obj_description('authors'::regclass, 'pg_class') = E'Who writes the books: one row a person, "a\\b" and ''c'' kept as written.'), 'the table comment';
  ASSERT (SELECT col_description('authors'::regclass, attnum) = 'The name on the cover.' FROM pg_attribute WHERE attrelid = 'authors'::regclass AND attname = 'name'), 'the column comment';
  ASSERT (SELECT obj_description('named'::regclass, 'pg_class') = 'Authors with a name, ''as given''.'), 'the view comment';
  ASSERT (SELECT n = (SELECT count(*) FROM authors WHERE name <> '') FROM "order"), 'the view of a view';
END $$;
`

// What it costs when this fails: PostgreSQL is checked against other text than
// RenderJSON and RenderViews write, so a helper or a view it cannot read
// passes. RenderViews' statements are written twice, so the server makes each
// view again over the one it made.
func TestThePostgresViewRowsAreWhatRenderJSONWrites(t *testing.T) {
	t.Parallel()
	want, err := ddl.RenderJSON(ddl.Postgres, postgresViews)
	if err != nil {
		t.Fatal(err)
	}
	made, err := ddl.RenderViews(ddl.Postgres, views())
	if err != nil {
		t.Fatal(err)
	}
	again := strings.Join(made, "\n") + "\n"
	want += again + again + postgresComments
	got, err := os.ReadFile("testdata/postgres_views.sql")
	if err != nil || string(got) != want {
		t.Errorf("testdata/postgres_views.sql is not what is rendered (%v):\n%s", err, want)
	}
}
