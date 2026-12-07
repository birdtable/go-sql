package ddl_test

import "github.com/birdtable/go-sql/ddl"

// library is the schema the goldens under testdata show: every column type,
// an identity, a key of two columns, reserved names, and keys to another
// table, to a unique index and to the table itself.
func library() []ddl.Table {
	zero, one := "0", "1"
	return []ddl.Table{
		{
			Name: "authors",
			Columns: []ddl.Column{
				{Name: "id", Type: ddl.Integer, Identity: true},
				{Name: "name", Type: ddl.Text},
				{Name: "active", Type: ddl.Bool, Default: &one},
			},
			PrimaryKey: []string{"id"},
		},
		{
			Name: "books",
			Columns: []ddl.Column{
				{Name: "author_id", Type: ddl.Integer},
				{Name: "isbn", Type: ddl.Text, Check: "isbn GLOB '[0-9]*'"},
				{Name: "order", Type: ddl.Integer, Default: &zero, Check: "order >= 0"},
				{Name: "at", Type: ddl.Time, Check: "at >= 0", CheckIn: map[ddl.Dialect]string{ddl.DuckDB: "epoch_ms(at) >= 0"}},
				{Name: "reading", Type: ddl.Duration, Nullable: true, Check: "reading > 0", CheckIn: map[ddl.Dialect]string{ddl.DuckDB: "epoch_ms(reading) > 0"}},
				{Name: "cover", Type: ddl.Blob, Nullable: true, Check: "cover IS NULL OR length(cover) <= 8"},
				{Name: "price", Type: ddl.Decimal, Nullable: true},
				{Name: "weight", Type: ddl.Real, Nullable: true},
				{Name: "tags", Type: ddl.List, Nullable: true},
				{Name: "extra", Type: ddl.JSON, Nullable: true},
			},
			PrimaryKey: []string{"author_id", "isbn"},
			Indexes: []ddl.Index{
				{Name: "books_isbn", Columns: []string{"isbn"}, Unique: true},
				{Name: "books_order_at", Columns: []string{"order", "at"}},
			},
			ForeignKeys: []ddl.ForeignKey{{Columns: []string{"author_id"}, Ref: "authors", RefColumns: []string{"id"}}},
		},
		{
			Name: "loans",
			Columns: []ddl.Column{
				{Name: "id", Type: ddl.Text},
				{Name: "isbn", Type: ddl.Text},
				{Name: "previous", Type: ddl.Text, Nullable: true},
			},
			PrimaryKey: []string{"id"},
			ForeignKeys: []ddl.ForeignKey{
				{Columns: []string{"isbn"}, Ref: "books", RefColumns: []string{"isbn"}},
				{Columns: []string{"previous"}, Ref: "loans", RefColumns: []string{"id"}},
			},
		},
	}
}
