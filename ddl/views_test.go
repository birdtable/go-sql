package ddl_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/birdtable/go-sql/ddl"
)

// What it costs when this fails: a comment's quote or backslash ends its
// literal early, or a database is given a comment it cannot keep.
func TestACommentIsALiteralOfItsDialect(t *testing.T) {
	t.Parallel()
	table := []ddl.Table{{
		Name:    "a",
		Comment: `it's a\b`,
		Columns: []ddl.Column{{Name: "order", Type: ddl.Integer, Comment: "x'); DROP TABLE a; --"}},
	}}
	for d, want := range map[ddl.Dialect][]string{
		ddl.DuckDB: {
			`COMMENT ON TABLE a IS 'it''s a\b';`,
			`COMMENT ON COLUMN a."order" IS 'x''); DROP TABLE a; --';`,
		},
		ddl.Postgres: {
			`COMMENT ON TABLE a IS E'it''s a\\b';`,
			`COMMENT ON COLUMN a."order" IS E'x''); DROP TABLE a; --';`,
		},
		ddl.SQLite: nil,
	} {
		statements, err := ddl.Render(d, table)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range statements {
			if strings.HasPrefix(s, "COMMENT") {
				got = append(got, s)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%T: the comments are %q, want %q", d, got, want)
		}
	}
}

// views are two views, the second reading the first, as a program declares
// them over the library.
func views() []ddl.View {
	return []ddl.View{
		{Name: "named", Query: `SELECT id, name FROM authors WHERE name <> ''`, Comment: "Authors with a name, 'as given'."},
		{Name: "order", Query: `SELECT count(*) AS n FROM named`},
	}
}

// What it costs when this fails: a view is made before the one it reads, is
// kept stale where it must be made again, or is given another text than its
// dialect reads.
func TestRenderViewsMakesEachViewAgainInOrder(t *testing.T) {
	t.Parallel()
	for d, want := range map[ddl.Dialect][]string{
		ddl.SQLite: {
			`DROP VIEW IF EXISTS named;`,
			`CREATE VIEW named AS SELECT id, name FROM authors WHERE name <> '';`,
			`DROP VIEW IF EXISTS "order";`,
			`CREATE VIEW "order" AS SELECT count(*) AS n FROM named;`,
		},
		ddl.DuckDB: {
			`CREATE OR REPLACE VIEW named AS SELECT id, name FROM authors WHERE name <> '';`,
			`COMMENT ON VIEW named IS 'Authors with a name, ''as given''.';`,
			`CREATE OR REPLACE VIEW "order" AS SELECT count(*) AS n FROM named;`,
		},
		ddl.Postgres: {
			`CREATE OR REPLACE VIEW named AS SELECT id, name FROM authors WHERE name <> '';`,
			`COMMENT ON VIEW named IS E'Authors with a name, ''as given''.';`,
			`CREATE OR REPLACE VIEW "order" AS SELECT count(*) AS n FROM named;`,
		},
	} {
		got, err := ddl.RenderViews(d, views())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%T: %q, want %q", d, got, want)
		}
	}
	helper, err := ddl.RenderViews(ddl.DuckDB, []ddl.View{{Name: "v", Query: `SELECT {json:doc:k} AS k FROM t`}})
	if err != nil || len(helper) != 1 || !strings.Contains(helper[0], `json_extract_string("doc", '$.k')`) {
		t.Errorf("a helper is not written for DuckDB: %q (%v)", helper, err)
	}
}

// What it costs when this fails: a view that cannot be made as declared is
// rendered, and the database makes another or stops halfway.
func TestRenderViewsRefusesWhatCannotBeMade(t *testing.T) {
	t.Parallel()
	for want, v := range map[string][]ddl.View{
		`"V" is not a name`:                       {{Name: "V", Query: "SELECT 1"}},
		"view v is named twice":                   {{Name: "v", Query: "SELECT 1"}, {Name: "v", Query: "SELECT 2"}},
		"view v: the query is empty":              {{Name: "v"}},
		"view v: the query ends with a semicolon": {{Name: "v", Query: "SELECT 1;"}},
		"view v: the query's last line holds --":  {{Name: "v", Query: "SELECT 1 -- why"}},
		"view v: the comment is not UTF-8":        {{Name: "v", Query: "SELECT 1", Comment: "a\x00"}},
		"view v: ddl:":                            {{Name: "v", Query: "SELECT {nope:x}"}},
	} {
		if got, err := ddl.RenderViews(ddl.DuckDB, v); err == nil || !strings.Contains(err.Error(), want) || got != nil {
			t.Errorf("want only an error saying %q, got %q and %v", want, got, err)
		}
	}
	if _, err := ddl.RenderViews(nil, views()); err == nil {
		t.Error("no dialect was taken")
	}
}

// What it costs when this fails: a check is run under another name than its
// table's, out of order, or for tables Render refuses.
func TestChecksAreNamedForTheirTable(t *testing.T) {
	t.Parallel()
	checks, err := ddl.Checks(library())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range checks {
		names = append(names, c.Name)
		if !strings.HasPrefix(c.Query, "SELECT") {
			t.Errorf("%s is %q", c.Name, c.Query)
		}
	}
	if want := []string{"authors.a_book_each", "loans.not_its_own", "loans.one_after_each"}; !slices.Equal(names, want) {
		t.Errorf("the checks are %q, want %q", names, want)
	}
	bad := library()
	bad[0].Checks = append(bad[0].Checks, ddl.Check{Name: "a_book_each", Query: "SELECT 1"})
	_, renderErr := ddl.Render(ddl.DuckDB, bad)
	if got, err := ddl.Checks(bad); err == nil || renderErr == nil || err.Error() != renderErr.Error() || got != nil {
		t.Errorf("Checks gave %q and %v where Render refused with %v", got, err, renderErr)
	}
}
