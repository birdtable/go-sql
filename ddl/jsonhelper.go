package ddl

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// SQLite reads a key of a JSON text column as json_extract(col, '$.k'),
// PostgreSQL as (col::jsonb)->>'k' and DuckDB as
// json_extract_string(col, '$.k'), and the three do not share their words
// for a time or a JSON object either. A view or a statement writes a helper
// in its text instead, and RenderJSON writes it as the dialect reads it.

// part is one name of a column argument, bare or already quoted.
const part = `(?:[A-Za-z_][A-Za-z0-9_]*|"[A-Za-z_][A-Za-z0-9_]*")`

// column is a column's name, alone or after its table's alias.
const column = `(?:` + part + `\.)?` + part

var (
	// keyHelper is one {name:col:key} in a statement's text.
	keyHelper = regexp.MustCompile(`^\{(json|jsonint|jsonbool):(` + column + `):([A-Za-z_][A-Za-z0-9_]*)\}$`)
	// columnHelper is one {name:col}.
	columnHelper = regexp.MustCompile(`^\{(ms|time):(` + column + `)\}$`)
	// objectHelper is one {jsonobject:col,col}.
	objectHelper = regexp.MustCompile(`^\{jsonobject:(` + column + `(?:,` + column + `)*)\}$`)
)

// RenderJSON is sql with each helper written as d, [SQLite], [Postgres] or
// [DuckDB], reads it, so the text is written once for all three.
//
// Three read a key of a JSON column:
//
//   - {json:col:key}, the key's value as text: a string as it is, a number
//     as its digits, an object or an array as its JSON. A boolean is
//     jsonbool's, since the databases do not write it the same way as text.
//   - {jsonint:col:key}, the key's value as an integer: an integer, or a
//     string of one.
//   - {jsonbool:col:key}, the key's boolean as 1 or 0, NULL for any other
//     value.
//
// A missing key, or a null, is NULL in each. A key is one level of the
// object.
//
// One builds a JSON object:
//
//   - {jsonobject:a,b}, the object whose keys are the columns' names and
//     whose values are theirs. Give it text, integers and reals: the
//     databases do not write a [Bool] or a [JSON] column the same way into
//     an object, so cast one yourself. PostgreSQL takes at most 50 columns.
//
// Two read a time:
//
//   - {ms:col}, a [Time] column as its Unix milliseconds, for arithmetic or
//     a comparison with a time held as an integer.
//   - {time:col}, a column that stores Unix milliseconds as an integer, read
//     as a time: a timestamp with a zone in PostgreSQL, one without a zone,
//     holding UTC, in DuckDB, and in SQLite, which has no such type, text
//     such as 2026-12-07T08:30:00.250Z. In DuckDB a [Time] column is a time
//     already and is read bare, so this is for an [Integer] column there.
//
// col is a column's name, alone or after its table's alias, as c.at. Each
// name in it and each key is a letter or _, then letters, digits and _. A
// helper quotes each name of col itself, so {ms:c.at} reads "c"."at", and in
// SQLite the same names in backticks, since SQLite may read a double-quoted
// name that is no column as a string, and a typo must stay an error. A name
// written quoted, as {ms:c."at"}, is the same name, quoted once. A quoted name
// keeps its case in PostgreSQL. The text outside a helper is left as it is. A
// brace that holds no helper, or is left open, is an error that says where; a
// brace in a string literal or a comment is left as it is.
func RenderJSON(d Dialect, sql string) (string, error) {
	switch d.(type) {
	case sqlite, postgres, duckdb:
	default:
		return "", fmt.Errorf("ddl: the dialect %T has no helpers", d)
	}
	var b strings.Builder
	for i := 0; i < len(sql); i++ {
		if end := skip(sql, i); end > i {
			b.WriteString(sql[i:end])
			i = end - 1
			continue
		}
		if sql[i] != '{' {
			b.WriteByte(sql[i])
			continue
		}
		end := strings.IndexByte(sql[i:], '}')
		if end < 0 {
			return "", fmt.Errorf("ddl: the brace at byte %d is never closed", i)
		}
		written, err := expand(d, sql[i:i+end+1])
		if err != nil {
			return "", fmt.Errorf("ddl: %s at byte %d %w", sql[i:i+end+1], i, err)
		}
		b.WriteString(written)
		i += end
	}
	return b.String(), nil
}

// expand is the one helper text holds, as d reads it.
func expand(d Dialect, text string) (string, error) {
	if m := keyHelper.FindStringSubmatch(text); m != nil {
		return readKey(d, m[1], qualified(d, m[2]), m[3]), nil
	}
	if m := columnHelper.FindStringSubmatch(text); m != nil {
		if m[1] == "ms" {
			return milliseconds(d, qualified(d, m[2])), nil
		}
		return moment(d, qualified(d, m[2])), nil
	}
	if m := objectHelper.FindStringSubmatch(text); m != nil {
		return object(d, strings.Split(m[1], ","))
	}
	return "", errors.New("is no helper: they are {json:col:key}, {jsonint:col:key}, {jsonbool:col:key}, {jsonobject:col,col}, {ms:col} and {time:col}")
}

// qualified is col, with its alias where it has one, each name quoted once: in
// backticks for SQLite, which reads them as a name alone, and in double quotes
// for the others.
func qualified(d Dialect, col string) string {
	quote := `"`
	if _, ok := d.(sqlite); ok {
		quote = "`"
	}
	names := strings.Split(col, ".")
	for i, n := range names {
		names[i] = quote + strings.Trim(n, `"`) + quote
	}
	return strings.Join(names, ".")
}

// object is the JSON object of columns, each under its name. A name given
// twice is refused, since one of its two values would be lost.
func object(d Dialect, columns []string) (string, error) {
	call := "json_object"
	if _, ok := d.(postgres); ok {
		call = "json_build_object"
	}
	seen := map[string]bool{}
	pairs := make([]string, len(columns))
	for i, col := range columns {
		key := strings.Trim(col[strings.IndexByte(col, '.')+1:], `"`)
		if seen[key] {
			return "", fmt.Errorf("names the key %s twice", key)
		}
		seen[key] = true
		pairs[i] = "'" + key + "', " + qualified(d, col)
	}
	return call + "(" + strings.Join(pairs, ", ") + ")", nil
}

// milliseconds is a Time column as its Unix milliseconds. SQLite and
// PostgreSQL store those; DuckDB stores a TIMESTAMPTZ.
func milliseconds(d Dialect, col string) string {
	if _, ok := d.(duckdb); ok {
		return "epoch_ms(" + col + ")"
	}
	return col
}

// moment is a column of Unix milliseconds as a time. DuckDB's epoch_ms
// takes the integer whole, with no division to round.
func moment(d Dialect, col string) string {
	switch d.(type) {
	case sqlite:
		return "strftime('%Y-%m-%dT%H:%M:%fZ', " + col + " / 1000.0, 'unixepoch')"
	case duckdb:
		return "epoch_ms(" + col + ")"
	}
	return "to_timestamp(" + col + " / 1000.0)"
}

// skip is the end of the string literal or the comment that starts at i in
// sql, or i where none does. One left open runs to the end.
func skip(sql string, i int) int {
	switch {
	case sql[i] == '\'':
		for j := i + 1; j < len(sql); j++ {
			if sql[j] == '\'' {
				if j+1 < len(sql) && sql[j+1] == '\'' {
					j++
					continue
				}
				return j + 1
			}
		}
		return len(sql)
	case strings.HasPrefix(sql[i:], "--"):
		if j := strings.IndexByte(sql[i:], '\n'); j >= 0 {
			return i + j
		}
		return len(sql)
	case strings.HasPrefix(sql[i:], "/*"):
		if j := strings.Index(sql[i+2:], "*/"); j >= 0 {
			return i + 2 + j + 2
		}
		return len(sql)
	}
	return i
}

// readKey is the helper name over a key of col as d reads it.
func readKey(d Dialect, name, col, key string) string {
	switch d.(type) {
	case sqlite:
		return sqliteJSON(name, col, key)
	case duckdb:
		return duckdbJSON(name, col, key)
	}
	return postgresJSON(name, col, key)
}

// sqliteJSON is a helper as SQLite reads it: json_extract, whose value is
// typed, cast to the helper's type; a boolean is told by json_type.
func sqliteJSON(name, col, key string) string {
	path := "'$." + key + "'"
	switch name {
	case "jsonint":
		return "CAST(json_extract(" + col + ", " + path + ") AS INTEGER)"
	case "jsonbool":
		return "(CASE json_type(" + col + ", " + path + ") WHEN 'true' THEN 1 WHEN 'false' THEN 0 END)"
	}
	return "CAST(json_extract(" + col + ", " + path + ") AS TEXT)"
}

// postgresJSON is a helper as PostgreSQL reads it: the text column cast to
// jsonb, ->> for the key's text, -> for its JSON value.
func postgresJSON(name, col, key string) string {
	doc := "(" + col + "::jsonb)"
	switch name {
	case "jsonint":
		return "CAST(" + doc + "->>'" + key + "' AS BIGINT)"
	case "jsonbool":
		return "(CASE " + doc + "->'" + key + "' WHEN 'true'::jsonb THEN 1 WHEN 'false'::jsonb THEN 0 END)"
	}
	return "(" + doc + "->>'" + key + "')"
}

// duckdbJSON is a helper as DuckDB reads it: json_extract_string for a
// key's text and json_extract for its JSON value.
func duckdbJSON(name, col, key string) string {
	path := "'$." + key + "'"
	switch name {
	case "jsonint":
		return "TRY_CAST(json_extract_string(" + col + ", " + path + ") AS BIGINT)"
	case "jsonbool":
		return "(CASE CAST(json_extract(" + col + ", " + path + ") AS VARCHAR) WHEN 'true' THEN 1 WHEN 'false' THEN 0 END)"
	}
	return "json_extract_string(" + col + ", " + path + ")"
}
