package ddl

// SQLite writes SQLite's statements. Every table is STRICT, so a value of
// another type is refused, and WITHOUT ROWID where its primary key is more
// than one column. An identity is the rowid. A table's foreign keys are
// lines of its CREATE TABLE.
var SQLite Dialect = sqlite{} //nolint:gochecknoglobals // arch.ports.12: a dialect a caller names, of an empty type

type sqlite struct{}

var sqliteTypes = map[Type]string{ //nolint:gochecknoglobals // arch.ports.12: a fixed table, never written
	Text: "TEXT", JSON: "TEXT", List: "TEXT",
	Integer: "INTEGER", Time: "INTEGER", Duration: "INTEGER", Bool: "INTEGER",
	Real: "REAL", Decimal: "REAL", Blob: "BLOB",
}

// sqliteReserved are SQLite's keywords (sqlite.org/lang_keywords.html).
// SQLite takes some of them bare; each is quoted all the same.
//
//nolint:gochecknoglobals // arch.ports.12: a fixed set of words, never written
var sqliteReserved = words(`abort action add after all alter always analyze and as asc attach
	autoincrement before begin between by cascade case cast check collate column commit conflict
	constraint create cross current current_date current_time current_timestamp database default
	deferrable deferred delete desc detach distinct do drop each else end escape except exclude
	exclusive exists explain fail filter first following for foreign from full generated glob group
	groups having if ignore immediate in index indexed initially inner insert instead intersect into
	is isnull join key last left like limit match materialized natural no not nothing notnull null
	nulls of offset on or order others outer over partition plan pragma preceding primary query raise
	range recursive references regexp reindex release rename replace restrict returning right
	rollback row rows savepoint select set table temp temporary then ties to transaction trigger
	unbounded union unique update using vacuum values view virtual when where window with without`)

func (sqlite) name(n string) string { return quote(sqliteReserved, n) }

func (d sqlite) create(t Table, keys []ForeignKey) ([]string, error) {
	var lines []string
	for _, c := range t.Columns {
		line := d.name(c.Name) + " " + sqliteTypes[c.Type]
		if !c.Nullable {
			line += " NOT NULL"
		}
		if c.Default != nil {
			line += " DEFAULT " + *c.Default
		}
		check := rewrite(t, checkFor(d, c), "", func(c Column) string { return d.name(c.Name) })
		if c.Type == Bool {
			check = d.name(c.Name) + " IN (0, 1)"
		}
		if check != "" {
			line += " CHECK (" + check + ")"
		}
		lines = append(lines, line)
	}
	if len(t.PrimaryKey) > 0 {
		lines = append(lines, "PRIMARY KEY ("+names(d, t.PrimaryKey)+")")
	}
	for _, k := range keys {
		lines = append(lines, clause(d, k))
	}
	options := " STRICT"
	if len(t.PrimaryKey) > 1 {
		options += ", WITHOUT ROWID"
	}
	return []string{createTable(d.name(t.Name), lines, options)}, nil
}

// view drops v and makes it: SQLite cannot replace a view. It keeps no
// comment.
func (d sqlite) view(v View, query string) []string {
	return []string{"DROP VIEW IF EXISTS " + d.name(v.Name) + ";", "CREATE VIEW " + d.name(v.Name) + " AS " + query + ";"}
}

// alter is nothing: SQLite cannot add a key to a table it has made.
func (sqlite) alter(Table, []ForeignKey) []string { return nil }
