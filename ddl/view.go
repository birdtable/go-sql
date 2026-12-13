package ddl

import (
	"errors"
	"fmt"
)

// A View is one view declared as data: a query the database keeps under a
// name. Its name is a name as a table's is; one a table has already is the
// database's error.
type View struct {
	Name string
	// Query is the view's SELECT, with no closing semicolon. Its helpers
	// are written as [RenderJSON] writes them, so it is written once for
	// every dialect.
	Query string
	// Comment is what the view shows, in words, "" for none. DuckDB and
	// PostgreSQL keep it; SQLite keeps no comment.
	Comment string
}

// RenderViews is the statements that make views in d, in the order given,
// since a view may read one before it: run them after [Render]'s. A view
// holds no rows, so each is made again from its definition every time they
// run: SQLite drops it and makes it, and DuckDB and PostgreSQL replace it.
// PostgreSQL refuses to replace a view with one that drops or changes its
// columns; a step of package migrate drops it first.
func RenderViews(d Dialect, views []View) ([]string, error) {
	if d == nil {
		return nil, errors.New("ddl: no dialect")
	}
	var errs []error
	taken := map[string]bool{}
	for _, v := range views {
		switch {
		case !nameForm.MatchString(v.Name) || len(v.Name) > maxName:
			errs = append(errs, fmt.Errorf("ddl: %q is not a name: lower-case letters, digits and _, at most %d bytes", v.Name, maxName))
		case taken[v.Name]:
			errs = append(errs, fmt.Errorf("ddl: view %s is named twice", v.Name))
		}
		taken[v.Name] = true
		if err := queryForm(v.Query); err != nil {
			errs = append(errs, fmt.Errorf("ddl: view %s: %w", v.Name, err))
		}
		if !commentForm(v.Comment) {
			errs = append(errs, fmt.Errorf("ddl: view %s: the comment is not UTF-8 text without a NUL", v.Name))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	var out []string
	for _, v := range views {
		query, err := RenderJSON(d, v.Query)
		if err != nil {
			return nil, fmt.Errorf("ddl: view %s: %w", v.Name, err)
		}
		out = append(out, d.view(v, query)...)
	}
	return out, nil
}

// replaceView is CREATE OR REPLACE VIEW of v over query, and its comment
// written as literal writes it: DuckDB's and PostgreSQL's.
func replaceView(d Dialect, v View, query string, literal func(string) string) []string {
	out := []string{"CREATE OR REPLACE VIEW " + d.name(v.Name) + " AS " + query + ";"}
	if v.Comment != "" {
		out = append(out, "COMMENT ON VIEW "+d.name(v.Name)+" IS "+literal(v.Comment)+";")
	}
	return out
}
