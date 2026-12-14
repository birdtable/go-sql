package ddl

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// commentForm is whether s may be a comment: UTF-8 text with no NUL, which
// no database keeps in a string.
func commentForm(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

// validateComments is what is wrong with t's comment and its columns'.
func validateComments(t Table) error {
	var errs []error
	if !commentForm(t.Comment) {
		errs = append(errs, fmt.Errorf("ddl: table %s: the comment is not UTF-8 text without a NUL", t.Name))
	}
	for _, c := range t.Columns {
		if !commentForm(c.Comment) {
			errs = append(errs, fmt.Errorf("ddl: table %s: column %s's comment is not UTF-8 text without a NUL", t.Name, c.Name))
		}
	}
	return errors.Join(errs...)
}

// comments are the COMMENT ON statements of t's comment and its columns',
// each text written as literal writes it, none for an empty comment.
func comments(d Dialect, t Table, literal func(string) string) []string {
	var out []string
	if t.Comment != "" {
		out = append(out, "COMMENT ON TABLE "+d.name(t.Name)+" IS "+literal(t.Comment)+";")
	}
	for _, c := range t.Columns {
		if c.Comment != "" {
			out = append(out, "COMMENT ON COLUMN "+d.name(t.Name)+"."+d.name(c.Name)+" IS "+literal(c.Comment)+";")
		}
	}
	return out
}

// plainLiteral is s as a string literal that reads no escape, each ' doubled:
// DuckDB's.
func plainLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// escapeLiteral is s as PostgreSQL's escape string, E and then the quoted
// text, each \ and ' escaped, which
// reads the same whatever standard_conforming_strings is.
func escapeLiteral(s string) string {
	return "E'" + strings.NewReplacer(`\`, `\\`, "'", "''").Replace(s) + "'"
}
