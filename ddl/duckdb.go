package ddl

import "fmt"

// DuckDB writes DuckDB's statements, in its own types. An identity is drawn
// from a sequence of its own, made just before its table. It writes no
// foreign key: see [References].
var DuckDB Dialect = duckdb{} //nolint:gochecknoglobals // arch.ports.12: a dialect a caller names, of an empty type

type duckdb struct{}

var duckTypes = map[Type]string{ //nolint:gochecknoglobals // arch.ports.12: a fixed table, never written
	Text: "VARCHAR", JSON: "JSON", List: "VARCHAR[]",
	Integer: "BIGINT", Time: "TIMESTAMPTZ", Duration: "INTERVAL", Bool: "BOOLEAN",
	Real: "DOUBLE", Decimal: "DECIMAL(18, 9)", Blob: "BLOB",
}

// duckReserved are the words DuckDB reserves or keeps for a type or a
// function (duckdb_keywords(), the categories reserved and type_function).
//
//nolint:gochecknoglobals // arch.ports.12: a fixed set of words, never written
var duckReserved = words(`all analyse analyze and any array as asc asymmetric both case cast check
	collate column constraint create default deferrable desc describe distinct do else end except
	false fetch for foreign from group having in initially intersect into lambda lateral leading
	limit not null offset on only or order pivot pivot_longer pivot_wider placing primary qualify
	references returning select show some summarize symmetric table then to trailing true union
	unique unpivot using variadic when where window with
	anti asof at authorization binary by collation columns concurrently cross freeze full generated
	glob ilike inner is isnull join left like map natural notnull outer overlaps positional right
	semi similar struct tablesample try_cast tuple unpack verbose`)

func (duckdb) name(n string) string { return quote(duckReserved, n) }

// duckDefault is c's default as DuckDB reads it. A time, a length of time,
// a list or an amount with a default is refused, since none is written for
// DuckDB as it is for the others.
func duckDefault(t Table, c Column) (string, error) {
	switch {
	case c.Default == nil:
		return "", nil
	case c.Type == Bool:
		return map[string]string{"0": "false", "1": "true"}[*c.Default], nil
	case c.Type == Time || c.Type == Duration || c.Type == List || c.Type == Decimal:
		return "", fmt.Errorf("ddl: table %s: column %s, a %s, has a default, which DuckDB is not given", t.Name, c.Name, c.Type)
	}
	return *c.Default, nil
}

func (d duckdb) create(t Table, _ []ForeignKey) ([]string, error) {
	var out, lines []string
	for _, c := range t.Columns {
		def, err := duckDefault(t, c)
		if err != nil {
			return nil, err
		}
		if c.Identity {
			seq := sequenceName(t, c)
			out = append(out, "CREATE SEQUENCE IF NOT EXISTS "+seq+";")
			def = "nextval('" + seq + "')"
		}
		line := d.name(c.Name) + " " + duckTypes[c.Type]
		if def != "" {
			line += " DEFAULT " + def
		}
		if !c.Nullable {
			line += " NOT NULL"
		}
		if check := checkFor(d, c); check != "" {
			line += " CHECK (" + rewrite(t, check, "octet_length", func(c Column) string { return d.name(c.Name) }) + ")"
		}
		lines = append(lines, line)
	}
	if len(t.PrimaryKey) > 0 {
		lines = append(lines, "PRIMARY KEY ("+names(d, t.PrimaryKey)+")")
	}
	out = append(out, createTable(d.name(t.Name), lines, ""))
	return append(out, comments(d, t, plainLiteral)...), nil
}

// view replaces v, and gives it its comment.
func (d duckdb) view(v View, query string) []string { return replaceView(d, v, query, plainLiteral) }

// alter is nothing: DuckDB is given no foreign key.
func (duckdb) alter(Table, []ForeignKey) []string { return nil }
