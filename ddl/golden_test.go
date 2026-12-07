package ddl_test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/birdtable/go-sql/ddl"
)

// What it costs when this fails: a database is given other statements than the
// ones a reviewer read.
func TestRenderWritesTheGoldens(t *testing.T) {
	t.Parallel()
	if err := ddl.CheckGoldens(os.DirFS("testdata"), library()); err != nil {
		t.Error(err)
		// The whole of each file as rendered now, to read against its golden.
		files, err := ddl.Goldens(library())
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range slices.Sorted(maps.Keys(files)) {
			golden, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil || string(golden) != files[name] {
				t.Logf("%s as rendered:\n%s", name, files[name])
			}
		}
	}
}

// What it costs when this fails: a changed or missing golden passes, and a
// change to a table is never read.
func TestCheckGoldensNamesWhatIsStaleOrMissing(t *testing.T) {
	t.Parallel()
	files, err := ddl.Goldens(library())
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	if err := ddl.CheckGoldens(fsys, library()); err != nil {
		t.Fatalf("the files Goldens gave: %v", err)
	}
	fsys["sqlite.sql"] = &fstest.MapFile{Data: []byte(strings.Replace(files["sqlite.sql"], "name TEXT", "name BLOB", 1))}
	delete(fsys, "duckdb.sql")
	err = ddl.CheckGoldens(fsys, library())
	if err == nil {
		t.Fatal("a stale file and a missing one passed")
	}
	for _, want := range []string{"sqlite.sql is stale: line 3", "golden duckdb.sql:"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v does not say %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "postgres.sql") {
		t.Errorf("%v names a file that is current", err)
	}
}

// What it costs when this fails: the goldens change from run to run with the
// order a program happens to list its tables in.
func TestRenderIsTheSameForTablesInAnyOrder(t *testing.T) {
	t.Parallel()
	back := library()
	slices.Reverse(back)
	for name, d := range map[string]ddl.Dialect{"SQLite": ddl.SQLite, "Postgres": ddl.Postgres, "DuckDB": ddl.DuckDB} {
		want, err := ddl.Render(d, library())
		if err != nil {
			t.Fatal(err)
		}
		got, err := ddl.Render(d, back)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: the tables reversed render otherwise", name)
		}
	}
}
