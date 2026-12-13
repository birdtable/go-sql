package ddl

import (
	"fmt"
	"slices"
	"strings"
)

// A Dialect writes one database's statements: [SQLite], [Postgres] or
// [DuckDB].
type Dialect interface {
	// name is a table's, column's or index's name, quoted where reserved.
	name(string) string
	// create is what makes t, but for its indexes.
	create(t Table, keys []ForeignKey) ([]string, error)
	// alter is what adds t's keys once every table is made.
	alter(t Table, keys []ForeignKey) []string
	// view is what makes v again over its rendered query.
	view(v View, query string) []string
}

// Render is the statements that make tables in d, one statement each: for
// every table by name, what makes it and then its indexes, and last the
// foreign keys d adds once every table is there.
func Render(d Dialect, tables []Table) ([]string, error) {
	if d == nil {
		return nil, fmt.Errorf("ddl: no dialect")
	}
	if err := validate(tables); err != nil {
		return nil, err
	}
	var out, last []string
	for _, t := range sorted(tables) {
		keys := written(t, tables)
		made, err := d.create(t, keys)
		if err != nil {
			return nil, err
		}
		out = append(out, made...)
		for _, ix := range t.Indexes {
			unique := ""
			if ix.Unique {
				unique = "UNIQUE "
			}
			out = append(out, "CREATE "+unique+"INDEX IF NOT EXISTS "+d.name(ix.Name)+" ON "+d.name(t.Name)+" ("+names(d, ix.Columns)+");")
		}
		last = append(last, d.alter(t, keys)...)
	}
	return append(out, last...), nil
}

// sorted is tables by name.
func sorted(tables []Table) []Table {
	out := slices.Clone(tables)
	slices.SortFunc(out, func(a, b Table) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// written are t's foreign keys whose referenced table is among tables.
func written(t Table, tables []Table) []ForeignKey {
	var out []ForeignKey
	for _, k := range t.ForeignKeys {
		if slices.ContainsFunc(tables, func(o Table) bool { return o.Name == k.Ref }) {
			out = append(out, k)
		}
	}
	return out
}

// checkFor is the CHECK d is given for c.
func checkFor(d Dialect, c Column) string {
	if check, ok := c.CheckIn[d]; ok {
		return check
	}
	return c.Check
}

// names are columns as d writes them in a list.
func names(d Dialect, columns []string) string {
	out := make([]string, len(columns))
	for i, c := range columns {
		out[i] = d.name(c)
	}
	return strings.Join(out, ", ")
}

// words is the set of the words of s.
func words(s string) map[string]bool {
	m := map[string]bool{}
	for w := range strings.FieldsSeq(s) {
		m[w] = true
	}
	return m
}

// quote is name, in double quotes where reserved holds it.
func quote(reserved map[string]bool, name string) string {
	if reserved[name] {
		return `"` + name + `"`
	}
	return name
}

// createTable is the CREATE TABLE of name over lines, with options after it.
func createTable(name string, lines []string, options string) string {
	return "CREATE TABLE IF NOT EXISTS " + name + " (\n  " + strings.Join(lines, ",\n  ") + "\n)" + options + ";"
}

// clause is a foreign key as a table constraint, checked at commit.
func clause(d Dialect, k ForeignKey) string {
	return "FOREIGN KEY (" + names(d, k.Columns) + ") REFERENCES " + d.name(k.Ref) +
		" (" + names(d, k.RefColumns) + ") DEFERRABLE INITIALLY DEFERRED"
}
