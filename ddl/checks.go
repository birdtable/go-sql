package ddl

import (
	"errors"
	"fmt"
	"strings"
)

// A Check is one named check query: a rule a table's rows keep that no
// CHECK of one row can hold, such as one that reads another row or table.
// Query is the SELECT of the rows that break it, none when every row keeps
// it, with no closing semicolon.
type Check struct {
	// Name is the rule's name: a name as a table's is, once in its table.
	// [Checks] gives it as table.name.
	Name  string
	Query string
}

// Checks is every check of tables, as table.name and its query, by table
// name and then in the order each table gives them: what a program runs, as
// it runs [References], to find the rows that break a rule. Each query is
// as its table declares it, so it reads in the databases its author wrote it
// for. It refuses the tables [Render] refuses, with the same error, and
// gives no query then.
func Checks(tables []Table) ([]Check, error) {
	if err := validate(tables); err != nil {
		return nil, err
	}
	var out []Check
	for _, t := range sorted(tables) {
		for _, c := range t.Checks {
			out = append(out, Check{Name: t.Name + "." + c.Name, Query: c.Query})
		}
	}
	return out, nil
}

// validateChecks is what is wrong with t's checks.
func validateChecks(t Table) error {
	var errs []error
	seen := map[string]bool{}
	for _, c := range t.Checks {
		if !nameForm.MatchString(c.Name) || len(c.Name) > maxName || seen[c.Name] {
			errs = append(errs, fmt.Errorf("ddl: table %s: check %q is misnamed or named twice", t.Name, c.Name))
		}
		seen[c.Name] = true
		if err := queryForm(c.Query); err != nil {
			errs = append(errs, fmt.Errorf("ddl: table %s: check %s: %w", t.Name, c.Name, err))
		}
	}
	return errors.Join(errs...)
}

// queryForm is what is wrong with a check's or a view's query, nil when
// nothing is: it says something, it ends without a semicolon, which would
// close the statement it is written into, and its last line holds no line
// comment and it leaves no block comment open, either of which would hide
// the semicolon written after it.
func queryForm(query string) error {
	trimmed := strings.TrimSpace(query)
	last := trimmed[strings.LastIndexByte(trimmed, '\n')+1:]
	switch {
	case trimmed == "":
		return errors.New("the query is empty")
	case strings.HasSuffix(trimmed, ";"):
		return errors.New("the query ends with a semicolon")
	case strings.Contains(last, "--"):
		return errors.New("the query's last line holds --, a line comment that would hide the closing semicolon")
	case strings.LastIndex(trimmed, "/*") > strings.LastIndex(trimmed, "*/"):
		return errors.New("the query leaves a /* comment open, which would hide the closing semicolon")
	}
	return nil
}
