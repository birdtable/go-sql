package ddl

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
)

// Goldens is the files that show tables as each database gets them, by
// name: sqlite.sql, postgres.sql and duckdb.sql, the statements of
// [Render], references.sql, each of [References] under its name, and, where
// a table has a check, checks.sql, each of [Checks] under its name. Write
// them beside the definitions and a change to a table is a diff in review.
func Goldens(tables []Table) (map[string]string, error) {
	out := map[string]string{}
	for name, d := range map[string]Dialect{"sqlite.sql": SQLite, "postgres.sql": Postgres, "duckdb.sql": DuckDB} {
		statements, err := Render(d, tables)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = strings.Join(statements, "\n") + "\n"
	}
	references, err := References(tables)
	if err != nil {
		return nil, fmt.Errorf("references.sql: %w", err)
	}
	var b strings.Builder
	for _, r := range references {
		b.WriteString("-- " + r.Name + "\n" + r.Query + "\n")
	}
	out["references.sql"] = b.String()
	checks, err := Checks(tables)
	if err != nil {
		return nil, fmt.Errorf("checks.sql: %w", err)
	}
	if len(checks) > 0 {
		var c strings.Builder
		for _, check := range checks {
			c.WriteString("-- " + check.Name + "\n" + check.Query + ";\n")
		}
		out["checks.sql"] = c.String()
	}
	return out, nil
}

// CheckGoldens compares [Goldens] of tables with the files at the root of
// fsys and writes nothing: nil when each is the same bytes, or an error
// naming each file that is missing or stale, with the first line where it
// parts from what is rendered.
func CheckGoldens(fsys fs.FS, tables []Table) error {
	files, err := Goldens(tables)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(files)) {
		got, err := fs.ReadFile(fsys, name)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("ddl: golden %s: %w", name, err))
		case files[name] != string(got):
			errs = append(errs, fmt.Errorf("ddl: golden %s is stale: %s", name, firstDiff(files[name], string(got))))
		}
	}
	return errors.Join(errs...)
}

// firstDiff is the first line where rendered and golden part, or how many
// lines each has when one is the other's start.
func firstDiff(rendered, golden string) string {
	r, g := strings.Split(rendered, "\n"), strings.Split(golden, "\n")
	for i := 0; i < len(r) && i < len(g); i++ {
		if r[i] != g[i] {
			return fmt.Sprintf("line %d: rendered %q, golden %q", i+1, r[i], g[i])
		}
	}
	return fmt.Sprintf("the rendered file is %d lines and the golden %d", len(r), len(g))
}
