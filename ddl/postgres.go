package ddl

import (
	"regexp"
	"strings"
)

// Postgres writes PostgreSQL's statements. JSON and a list are TEXT, never
// JSONB, as in SQLite. An identity is GENERATED ALWAYS AS IDENTITY, so a row
// may not name its own number. Foreign keys are added after every table is
// made, each in a block that adds it only where it is missing.
var Postgres Dialect = postgres{} //nolint:gochecknoglobals // arch.ports.12: a dialect a caller names, of an empty type

type postgres struct{}

var postgresTypes = map[Type]string{ //nolint:gochecknoglobals // arch.ports.12: a fixed table, never written
	Text: "TEXT", JSON: "TEXT", List: "TEXT",
	Integer: "BIGINT", Time: "BIGINT", Duration: "BIGINT", Bool: "BIGINT",
	Real: "DOUBLE PRECISION", Decimal: "DOUBLE PRECISION", Blob: "BYTEA",
}

// postgresReserved are the words PostgreSQL reserves, those that may be a
// function or a type among them (its SQL Key Words appendix).
//
//nolint:gochecknoglobals // arch.ports.12: a fixed set of words, never written
var postgresReserved = words(`all analyse analyze and any array as asc asymmetric authorization binary
	both case cast check collate collation column concurrently constraint create cross
	current_catalog current_date current_role current_schema current_time current_timestamp
	current_user default deferrable desc distinct do else end except false fetch for foreign freeze
	from full grant group having ilike in initially inner intersect into is isnull join lateral
	leading left like limit localtime localtimestamp natural not notnull null offset on only or order
	outer overlaps placing primary references returning right select session_user similar some
	symmetric system_user table tablesample then to trailing true union unique user using variadic
	verbose when where window with`)

func (postgres) name(n string) string { return quote(postgresReserved, n) }

func (d postgres) create(t Table, _ []ForeignKey) ([]string, error) {
	var lines []string
	for _, c := range t.Columns {
		line := d.name(c.Name) + " " + postgresTypes[c.Type]
		if c.Identity {
			line += " GENERATED ALWAYS AS IDENTITY"
		}
		if !c.Nullable {
			line += " NOT NULL"
		}
		if c.Default != nil {
			line += " DEFAULT " + *c.Default
		}
		check := regexps(rewrite(t, checkFor(d, c), "", func(c Column) string { return d.name(c.Name) }))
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
	return append([]string{createTable(d.name(t.Name), lines, "")}, comments(d, t, escapeLiteral)...), nil
}

// alter adds each key under PostgreSQL's own name for it, where the table
// has no constraint of that name: ADD CONSTRAINT has no IF NOT EXISTS.
func (d postgres) alter(t Table, keys []ForeignKey) []string {
	var out []string
	for _, k := range keys {
		name := keyName(t, k)
		out = append(out, "DO $$ BEGIN\n"+
			"  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = '"+name+"' AND conrelid = '"+d.name(t.Name)+"'::regclass) THEN\n"+
			"    ALTER TABLE "+d.name(t.Name)+" ADD CONSTRAINT "+name+" "+clause(d, k)+";\n"+
			"  END IF;\n"+
			"END $$;")
	}
	return out
}

// view replaces v, and gives it its comment.
func (d postgres) view(v View, query string) []string { return replaceView(d, v, query, escapeLiteral) }

// glob is a CHECK's "column [NOT] GLOB 'pattern'".
var glob = regexp.MustCompile(`("[a-z0-9_]+"|\b[A-Za-z_][A-Za-z0-9_]*)(\s+(?i:NOT))?\s+(?i:GLOB)\s+'((?:[^']|'')*)'`)

// regexps is check with each GLOB the anchored, case-sensitive regular
// expression it means.
func regexps(check string) string {
	return glob.ReplaceAllStringFunc(check, func(m string) string {
		parts := glob.FindStringSubmatch(m)
		match := " ~ "
		if parts[2] != "" {
			match = " !~ "
		}
		return parts[1] + match + "'^" + globRegex(parts[3]) + "$'"
	})
}

// globRegex is a GLOB pattern as a regular expression: * any run, ? any one
// character, a [...] set as it is, and every other character itself.
func globRegex(pattern string) string {
	var b strings.Builder
	inSet := false
	for _, r := range pattern {
		switch {
		case inSet:
			b.WriteRune(r)
			inSet = r != ']'
		case r == '[':
			b.WriteRune(r)
			inSet = true
		case r == '*':
			b.WriteString(".*")
		case r == '?':
			b.WriteString(".")
		case strings.ContainsRune(`.^$+(){}|\`, r):
			b.WriteRune('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
