package ddl

import (
	"database/sql"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	_ "modernc.org/sqlite"
)

// What it costs when this fails: a table with a column named for a keyword
// cannot be made, or its CHECK is lost.
func TestSQLiteTakesEveryKeywordAsAName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "words.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, w := range slices.Sorted(maps.Keys(sqliteReserved)) {
		statements, err := Render(SQLite, []Table{{
			Name:       w,
			Columns:    []Column{{Name: w, Type: Integer, Check: w + " >= 0"}},
			PrimaryKey: []string{w},
			Indexes:    []Index{{Name: w + "_index", Columns: []string{w}}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range statements {
			if _, err := db.ExecContext(t.Context(), s); err != nil {
				t.Errorf("%s: %v", s, err)
			}
		}
		if _, err := db.ExecContext(t.Context(), `INSERT INTO "`+w+`" VALUES (-1)`); err == nil { //nolint:gosec // G202: w is a word of the package's own keyword list
			t.Errorf("%s: the CHECK let -1 in", w)
		}
	}
}

// What it costs when this fails: a CHECK's text, function or literal is taken
// for the column of the same name and the database is given another rule.
func TestACheckKeepsWhatIsNotAColumn(t *testing.T) {
	t.Parallel()
	table := Table{Columns: []Column{{Name: "x", Type: Blob}, {Name: "length", Type: Text}}}
	got := rewrite(table, `x <> x'00' AND length (x) > 0 AND length != 'x length'`, "octet_length",
		func(c Column) string { return "<" + c.Name + ">" })
	want := `<x> <> x'00' AND octet_length (<x>) > 0 AND <length> != 'x length'`
	if got != want {
		t.Errorf("rewrote to %s, want %s", got, want)
	}
}

// What it costs when this fails: PostgreSQL refuses a value SQLite takes, or
// takes one it refuses.
func TestAGlobBecomesTheRegexpItMeans(t *testing.T) {
	t.Parallel()
	for check, want := range map[string]string{
		`a GLOB 'x*'`:            `a ~ '^x.*$'`,
		`"order" NOT GLOB '?.?'`: `"order" !~ '^.\..$'`,
		`a glob '[^a-z.]*(1)'`:   `a ~ '^[^a-z.].*\(1\)$'`,
		`a = 'GLOB'`:             `a = 'GLOB'`,
	} {
		if got := regexps(check); got != want {
			t.Errorf("%s became %s, want %s", check, got, want)
		}
	}
}
