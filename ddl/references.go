package ddl

import "strings"

// A Reference is one foreign key as a query. Query counts the rows of the
// table whose key columns, none of them NULL, name no row of the table the
// key references.
type Reference struct {
	// Name is the key, as table(columns) -> table(columns).
	Name  string
	Query string
}

// References is every foreign key of tables whose two tables are both
// given, as a query each, by table name: what a database that holds no key
// runs to check its rows, each count 0 when every parent is there. A query
// reads the same in SQLite, PostgreSQL and DuckDB. It refuses the tables
// [Render] refuses, with the same error, and gives no query then.
func References(tables []Table) ([]Reference, error) {
	if err := validate(tables); err != nil {
		return nil, err
	}
	var out []Reference
	for _, t := range sorted(tables) {
		for _, k := range written(t, tables) {
			set, match := make([]string, len(k.Columns)), make([]string, len(k.Columns))
			for i, c := range k.Columns {
				set[i] = `c."` + c + `" IS NOT NULL`
				match[i] = `p."` + k.RefColumns[i] + `" = c."` + c + `"`
			}
			out = append(out, Reference{
				Name: t.Name + "(" + strings.Join(k.Columns, ", ") + ") -> " + k.Ref + "(" + strings.Join(k.RefColumns, ", ") + ")",
				Query: `SELECT count(*) FROM "` + t.Name + `" AS c WHERE ` + strings.Join(set, " AND ") +
					` AND NOT EXISTS (SELECT 1 FROM "` + k.Ref + `" AS p WHERE ` + strings.Join(match, " AND ") + `);`,
			})
		}
	}
	return out, nil
}
