package ddl

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Type is a column's type, in words every dialect can map.
type Type string

// The column types.
const (
	Text    Type = "text"
	Integer Type = "integer"
	Real    Type = "real"
	Blob    Type = "blob"
	JSON    Type = "json"    // free-form, kept as it came
	Time    Type = "time"    // a moment, to the millisecond
	Bool    Type = "bool"    // true or false
	Decimal Type = "decimal" // an exact amount, to nine places
	List    Type = "text[]"  // a list of text values
	// Duration is a length of time, to the millisecond.
	Duration Type = "duration"
)

// A Column is one column of a table.
type Column struct {
	Name     string
	Type     Type
	Nullable bool
	// Default is the column's default as SQL text, nil for none. A Bool's
	// is "0" or "1".
	Default *string
	// Check is a CHECK constraint's expression, "" for none. A Bool has
	// none of its own: its type says what it holds.
	Check string
	// CheckIn is the CHECK one dialect is given in place of Check, for an
	// expression the databases do not share; "" gives that dialect none.
	// An entry for a dialect the table is never rendered in is never read.
	CheckIn map[Dialect]string
	// Identity says the database numbers the column: the table's whole
	// primary key, an Integer, with no Default.
	Identity bool
	// Comment is what the column holds, in words, "" for none. DuckDB and
	// PostgreSQL keep it, where a program reads it back as data; SQLite
	// keeps no comment.
	Comment string
}

// An Index is one index over a table's columns, in order.
type Index struct {
	Name    string
	Columns []string
	Unique  bool
}

// A ForeignKey says Columns of its table name the row of Ref whose
// RefColumns hold the same values. RefColumns are Ref's primary key or the
// columns of a unique index of it. A key with a NULL column names no row.
type ForeignKey struct {
	Columns    []string
	Ref        string
	RefColumns []string
}

// A Table is one table. Its names, and those of its columns and indexes,
// are lower-case letters, digits and _, not starting with a digit, and at
// most 63 bytes, which PostgreSQL keeps.
type Table struct {
	Name        string
	Columns     []Column
	PrimaryKey  []string
	Indexes     []Index
	ForeignKeys []ForeignKey
	// Comment is what the table holds, in words, "" for none, kept as a
	// column's Comment is.
	Comment string
	// Checks are the table's named check queries: see [Checks].
	Checks []Check
}

// maxName is the longest name PostgreSQL keeps whole.
const maxName = 63

// nameForm is what a name may be.
var nameForm = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// types are every column type.
var types = []Type{Text, Integer, Real, Blob, JSON, Time, Bool, Decimal, List, Duration} //nolint:gochecknoglobals // arch.ports.12: a fixed list, never written

// sequenceName is the sequence that numbers t's column c.
func sequenceName(t Table, c Column) string { return t.Name + "_" + c.Name + "_seq" }

// keyName is the name of t's foreign key k, as PostgreSQL would give it.
func keyName(t Table, k ForeignKey) string {
	return t.Name + "_" + strings.Join(k.Columns, "_") + "_fkey"
}

// validate is what is wrong with tables, nil when nothing is. Tables,
// indexes and sequences share one set of names, and a name taken twice is
// refused: IF NOT EXISTS would leave the second one out and say nothing.
func validate(tables []Table) error {
	var errs []error
	taken := map[string]bool{}
	take := func(name string) {
		switch {
		case !nameForm.MatchString(name) || len(name) > maxName:
			errs = append(errs, fmt.Errorf("ddl: %q is not a name: lower-case letters, digits and _, at most %d bytes", name, maxName))
		case taken[name]:
			errs = append(errs, fmt.Errorf("ddl: %s is named twice", name))
		}
		taken[name] = true
	}
	byName := map[string]Table{}
	for _, t := range tables {
		byName[t.Name] = t
	}
	for _, t := range tables {
		take(t.Name)
		if len(t.PrimaryKey) > 0 {
			take(t.Name + "_pkey") // PostgreSQL's name for the key's index
		}
		for _, c := range t.Columns {
			if c.Identity {
				take(sequenceName(t, c))
			}
		}
		for _, ix := range t.Indexes {
			take(ix.Name)
		}
		errs = append(errs, validateColumns(t), validateComments(t), validateKeys(t, byName), validateChecks(t))
	}
	return errors.Join(errs...)
}

// validateColumns is what is wrong with t's columns.
func validateColumns(t Table) error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("ddl: table "+t.Name+": "+format, args...))
	}
	if len(t.Columns) == 0 {
		fail("no columns")
	}
	seen := map[string]bool{}
	for _, c := range t.Columns {
		if !nameForm.MatchString(c.Name) || len(c.Name) > maxName || seen[c.Name] {
			fail("column %q is misnamed or named twice", c.Name)
		}
		seen[c.Name] = true
		if !slices.Contains(types, c.Type) {
			fail("column %s has type %q", c.Name, c.Type)
		}
		if c.Type == Bool && (c.Check != "" || len(c.CheckIn) > 0) {
			fail("column %s is a bool with a CHECK, which its type holds", c.Name)
		}
		if c.Type == Bool && c.Default != nil && *c.Default != "0" && *c.Default != "1" {
			fail("bool %s defaults to %s, not 0 or 1", c.Name, *c.Default)
		}
		if c.Identity && (c.Type != Integer || c.Nullable || c.Default != nil || !slices.Equal(t.PrimaryKey, []string{c.Name})) {
			fail("identity %s is not an integer that is the whole primary key, NOT NULL, with no default", c.Name)
		}
	}
	return errors.Join(errs...)
}

// validateKeys is what is wrong with t's primary key, indexes and foreign
// keys.
func validateKeys(t Table, byName map[string]Table) error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("ddl: table "+t.Name+": "+format, args...))
	}
	has := func(of Table, names []string) {
		for _, n := range names {
			if !slices.ContainsFunc(of.Columns, func(c Column) bool { return c.Name == n }) {
				fail("%s has no column %s", of.Name, n)
			}
		}
	}
	has(t, t.PrimaryKey)
	for _, ix := range t.Indexes {
		if len(ix.Columns) == 0 {
			fail("index %s covers no column", ix.Name)
		}
		has(t, ix.Columns)
	}
	named := map[string]bool{}
	for _, k := range t.ForeignKeys {
		name := keyName(t, k)
		if len(k.Columns) == 0 || len(k.Columns) != len(k.RefColumns) {
			fail("a foreign key to %s pairs %d columns with %d", k.Ref, len(k.Columns), len(k.RefColumns))
		}
		if len(name) > maxName || named[name] {
			fail("the foreign key %s is longer than %d bytes or given twice", name, maxName)
		}
		named[name] = true
		has(t, k.Columns)
		if ref, given := byName[k.Ref]; given && !unique(ref, k.RefColumns) {
			fail("a foreign key names %s(%s), which is neither its primary key nor a unique index", k.Ref, strings.Join(k.RefColumns, ", "))
		}
	}
	return errors.Join(errs...)
}

// unique is whether columns are t's primary key or a unique index of it,
// in any order.
func unique(t Table, columns []string) bool {
	same := func(other []string) bool {
		a, b := slices.Sorted(slices.Values(columns)), slices.Sorted(slices.Values(other))
		return slices.Equal(a, b)
	}
	return same(t.PrimaryKey) || slices.ContainsFunc(t.Indexes, func(ix Index) bool { return ix.Unique && same(ix.Columns) })
}
