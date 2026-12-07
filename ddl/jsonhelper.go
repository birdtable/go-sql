package ddl

import (
	"fmt"
	"regexp"
	"strings"
)

// SQLite reads a key of a JSON text column as json_extract(col, '$.k') and
// PostgreSQL as (col::jsonb)->>'k'. A view or a statement that needs one
// writes a helper in its text instead, and RenderJSON writes it as the
// dialect reads it.

// helper is one {name:col:key} in a statement's text.
var helper = regexp.MustCompile(`^\{(json|jsonint|jsonbool):([A-Za-z_][A-Za-z0-9_]*):([A-Za-z_][A-Za-z0-9_]*)\}$`)

// RenderJSON is sql with each JSON helper written as d, [SQLite] or
// [Postgres], reads it, so the text is written once for both. There are
// three:
//
//   - {json:col:key}, the key's value as text: a string as it is, a number
//     as its digits, an object or an array as its JSON. A boolean is
//     jsonbool's, since the two databases write it differently as text.
//   - {jsonint:col:key}, the key's value as an integer: an integer, or a
//     string of one.
//   - {jsonbool:col:key}, the key's boolean as 1 or 0, NULL for any other
//     value.
//
// A missing key, or a null, is NULL in each. col and key are a letter or _,
// then letters, digits and _, and a key is one level of the object. A brace
// that holds none of the three, or is left open, is an error that says
// where; a brace in a string literal or a comment is left as it is.
func RenderJSON(d Dialect, sql string) (string, error) {
	var write func(name, col, key string) string
	switch d.(type) {
	case sqlite:
		write = sqliteJSON
	case postgres:
		write = postgresJSON
	default:
		return "", fmt.Errorf("ddl: the dialect %T has no JSON helpers", d)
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
		m := helper.FindStringSubmatch(sql[i : i+end+1])
		if m == nil {
			return "", fmt.Errorf("ddl: %s at byte %d is no JSON helper: they are {json:col:key}, {jsonint:col:key} and {jsonbool:col:key}", sql[i:i+end+1], i)
		}
		b.WriteString(write(m[1], d.name(m[2]), m[3]))
		i += end
	}
	return b.String(), nil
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
