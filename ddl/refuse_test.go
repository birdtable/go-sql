package ddl_test

import (
	"strings"
	"testing"

	"github.com/birdtable/go-sql/ddl"
)

// What it costs when this fails: a definition that cannot be made as written is
// rendered, and IF NOT EXISTS or the database leaves part of it out.
func TestRenderRefusesWhatCannotBeMade(t *testing.T) {
	t.Parallel()
	two := "2"
	id := ddl.Column{Name: "id", Type: ddl.Integer}
	one := func(change func(*ddl.Table)) []ddl.Table {
		table := ddl.Table{Name: "a", Columns: []ddl.Column{id}, PrimaryKey: []string{"id"}}
		change(&table)
		return []ddl.Table{table}
	}
	column := func(c ddl.Column) []ddl.Table {
		return one(func(t *ddl.Table) { t.Columns = append(t.Columns, c) })
	}
	index := func(ix ddl.Index) []ddl.Table {
		return one(func(t *ddl.Table) { t.Indexes = []ddl.Index{ix} })
	}
	key := func(k ddl.ForeignKey) []ddl.Table {
		return one(func(t *ddl.Table) {
			t.Columns = append(t.Columns, ddl.Column{Name: "b", Type: ddl.Integer})
			t.ForeignKeys = []ddl.ForeignKey{k}
		})
	}
	for want, tables := range map[string][]ddl.Table{
		`"A" is not a name`:           one(func(t *ddl.Table) { t.Name = "A" }),
		"a is named twice":            index(ddl.Index{Name: "a", Columns: []string{"id"}}),
		"a_pkey is named twice":       index(ddl.Index{Name: "a_pkey", Columns: []string{"id"}}),
		"no columns":                  one(func(t *ddl.Table) { t.Columns, t.PrimaryKey = nil, nil }),
		`column "id" is misnamed`:     column(id),
		`has type "uuid"`:             column(ddl.Column{Name: "b", Type: "uuid"}),
		"a bool with a CHECK":         column(ddl.Column{Name: "b", Type: ddl.Bool, Check: "b = 1"}),
		"defaults to 2":               column(ddl.Column{Name: "b", Type: ddl.Bool, Default: &two}),
		"identity b":                  column(ddl.Column{Name: "b", Type: ddl.Integer, Identity: true}),
		"covers no column":            index(ddl.Index{Name: "i"}),
		"a has no column z":           index(ddl.Index{Name: "i", Columns: []string{"z"}}),
		"pairs 1 columns with 0":      key(ddl.ForeignKey{Columns: []string{"b"}, Ref: "a"}),
		"neither its primary key nor": key(ddl.ForeignKey{Columns: []string{"b"}, Ref: "a", RefColumns: []string{"b"}}),
		"the comment is not UTF-8":    one(func(t *ddl.Table) { t.Comment = "a\x00b" }),
		"b's comment is not UTF-8":    column(ddl.Column{Name: "b", Type: ddl.Integer, Comment: "\xff"}),
		`check "B" is misnamed`:       one(func(t *ddl.Table) { t.Checks = []ddl.Check{{Name: "B", Query: "SELECT 1"}} }),
		`check "c" is misnamed or named twice`: one(func(t *ddl.Table) {
			t.Checks = []ddl.Check{{Name: "c", Query: "SELECT 1"}, {Name: "c", Query: "SELECT 2"}}
		}),
		"check c: the query is empty":              one(func(t *ddl.Table) { t.Checks = []ddl.Check{{Name: "c", Query: " \n"}} }),
		"check c: the query ends with a semicolon": one(func(t *ddl.Table) { t.Checks = []ddl.Check{{Name: "c", Query: "SELECT 1; "}} }),
		"check c: the query's last line holds --": one(func(t *ddl.Table) {
			t.Checks = []ddl.Check{{Name: "c", Query: "SELECT 1\nFROM a -- why\n"}}
		}),
		"check c: the query leaves a /* comment open": one(func(t *ddl.Table) {
			t.Checks = []ddl.Check{{Name: "c", Query: "SELECT 1 /* */ FROM a /* why"}}
		}),
	} {
		if _, err := ddl.Render(ddl.SQLite, tables); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error saying %q, got %v", want, err)
		}
	}
	commented := one(func(t *ddl.Table) { t.Checks = []ddl.Check{{Name: "c", Query: "SELECT 1 -- why\nFROM a /* so */"}} })
	if _, err := ddl.Render(ddl.SQLite, commented); err != nil {
		t.Errorf("a check whose comments hide nothing was refused: %v", err)
	}
	if _, err := ddl.Render(nil, nil); err == nil {
		t.Error("no dialect was taken")
	}
	late := column(ddl.Column{Name: "b", Type: ddl.Time, Default: &two})
	if _, err := ddl.Render(ddl.DuckDB, late); err == nil || !strings.Contains(err.Error(), "DuckDB is not given") {
		t.Errorf("DuckDB took a time with a default: %v", err)
	}
	if _, err := ddl.Render(ddl.SQLite, late); err != nil {
		t.Errorf("SQLite refused a time with a default: %v", err)
	}
}

// What it costs when this fails: one table of a schema cannot be rendered
// without the tables its keys name, or is given a key to a table not there.
func TestAKeyToATableNotGivenIsLeftOut(t *testing.T) {
	t.Parallel()
	loans := library()[2:]
	for name, d := range map[string]ddl.Dialect{"SQLite": ddl.SQLite, "Postgres": ddl.Postgres} {
		statements, err := ddl.Render(d, loans)
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(statements, "\n")
		if strings.Contains(all, "REFERENCES books") || !strings.Contains(all, "REFERENCES loans") {
			t.Errorf("%s: want the key to loans alone:\n%s", name, all)
		}
	}
	if got, err := ddl.References(loans); err != nil || len(got) != 1 {
		t.Errorf("%d references and %v, want the one to loans", len(got), err)
	}
}

// What it costs when this fails: a key with more columns than it names in
// the other table panics, or a name that is no name is written into a query.
func TestReferencesRefusesWhatRenderRefuses(t *testing.T) {
	t.Parallel()
	table := func(name string, k ddl.ForeignKey) []ddl.Table {
		return []ddl.Table{{
			Name:        name,
			Columns:     []ddl.Column{{Name: "id", Type: ddl.Integer}, {Name: "b", Type: ddl.Integer}},
			PrimaryKey:  []string{"id", "b"},
			ForeignKeys: []ddl.ForeignKey{k},
		}}
	}
	for want, tables := range map[string][]ddl.Table{
		"pairs 2 columns with 1": table("a", ddl.ForeignKey{Columns: []string{"id", "b"}, Ref: "a", RefColumns: []string{"id"}}),
		`"a\" x" is not a name`:  table(`a" x`, ddl.ForeignKey{Columns: []string{"id", "b"}, Ref: `a" x`, RefColumns: []string{"id", "b"}}),
	} {
		got, err := ddl.References(tables)
		if err == nil || !strings.Contains(err.Error(), want) || got != nil {
			t.Errorf("want no query and an error saying %q, got %d queries and %v", want, len(got), err)
		}
	}
}

// What it costs when this fails: an expression written for one database is
// given to another, which refuses the table.
func TestCheckInReplacesTheCheckForItsDialectAlone(t *testing.T) {
	t.Parallel()
	tables := []ddl.Table{{Name: "a", Columns: []ddl.Column{{
		Name: "n", Type: ddl.Integer, Check: "n > 0",
		CheckIn: map[ddl.Dialect]string{ddl.DuckDB: "n > 1", ddl.Postgres: ""},
	}}}}
	for d, want := range map[ddl.Dialect]string{ddl.SQLite: "CHECK (n > 0)", ddl.DuckDB: "CHECK (n > 1)", ddl.Postgres: ""} {
		statements, err := ddl.Render(d, tables)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Join(statements, "\n")
		if (want == "" && strings.Contains(got, "CHECK")) || !strings.Contains(got, want) {
			t.Errorf("%T: want %q:\n%s", d, want, got)
		}
	}
}
