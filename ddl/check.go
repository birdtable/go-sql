package ddl

import (
	"regexp"
	"strings"
)

// lexeme cuts a CHECK into its string literals, quoted names, words,
// numbers, runs of space and single other characters.
var lexeme = regexp.MustCompile(`'(?:[^']|'')*'|"[^"]*"|[A-Za-z_][A-Za-z0-9_]*|[0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?|\s+|.`)

// rewrite is check with each bare word that names a column of t given to
// column, and everything else as written. A word before ( is a function and
// a word against a literal is its prefix (x'00'): neither is a column.
// Where length is not "", it is the function a blob's length(...) becomes.
func rewrite(t Table, check, length string, column func(Column) string) string {
	byName := map[string]Column{}
	for _, c := range t.Columns {
		byName[c.Name] = c
	}
	tokens := lexeme.FindAllString(check, -1)
	// next is the index of the first token after i that is not space.
	next := func(i int) int {
		for i++; i < len(tokens) && strings.TrimSpace(tokens[i]) == ""; i++ {
		}
		return i
	}
	at := func(i int) string {
		if i < len(tokens) {
			return tokens[i]
		}
		return ""
	}
	var b strings.Builder
	for i, w := range tokens {
		open := next(i)
		c, named := byName[w]
		switch {
		case length != "" && strings.EqualFold(w, "length") && at(open) == "(" && byName[at(next(open))].Type == Blob:
			b.WriteString(length)
		case named && at(open) != "(" && !strings.HasPrefix(at(i+1), "'"):
			b.WriteString(column(c))
		default:
			b.WriteString(w)
		}
	}
	return b.String()
}
