package load_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/birdtable/go-files/jsonl"

	"github.com/birdtable/go-sql/ddl"
	"github.com/birdtable/go-sql/load"
)

// loaders is Lines and Bulk by name.
func loaders() map[string]func(context.Context, *sql.Tx, ddl.Dialect, ddl.Table, []byte) (int, error) {
	return map[string]func(context.Context, *sql.Tx, ddl.Dialect, ddl.Table, []byte) (int, error){"Lines": load.Lines, "Bulk": load.Bulk}
}

// What it costs when this fails: a program that reads which column or member
// a line was refused for has a name cut short, escaped, guessed or missing,
// or the error's text changes for one that prints it.
func TestARefusedRowNamesItsColumnItsMemberAndItsLine(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", 63) + "\"nd the rest of a name past 64 characters"
	for name, c := range map[string]struct {
		line string
		kind error
		want load.RowError // without its Err
		text string
	}{
		"a member that names no column": {
			`{"label":"a","nope":"secret"}`, load.ErrUnknownColumn, load.RowError{Member: "nope", Line: 7},
			`line 7: member "nope" names no column of the table`,
		},
		"a member's name over 64 characters": {
			`{"label":"a","` + strings.ReplaceAll(long, `"`, `\"`) + `":"secret"}`, load.ErrUnknownColumn, load.RowError{Member: long, Line: 7},
			`line 7: member "` + strings.Repeat("é", 63) + `\"" names no column of the table`,
		},
		"a member's name JSON escapes": {
			`{"label":"a","say \"hi\"\n\\":"secret"}`, load.ErrUnknownColumn, load.RowError{Member: "say \"hi\"\n\\", Line: 7},
			`line 7: member "say \"hi\"\n\\" names no column of the table`,
		},
		"a required column left out": {
			`{"kind":"secret"}`, load.ErrMissingColumn, load.RowError{Column: "label", Line: 7},
			`line 7: column label needs a value and the line has none`,
		},
		"a value that does not fit": {
			`{"label":"a","ok":"secret"}`, load.ErrColumnType, load.RowError{Column: "ok", Member: "ok", Line: 7},
			`line 7: column ok: a ` + string(ddl.Bool) + ` column takes true or false: the value does not fit the column`,
		},
		"an Identity column named": {
			`{"label":"a","id":5}`, load.ErrColumnType, load.RowError{Column: "id", Member: "id", Line: 7},
			`line 7: column id is an Identity, which the database numbers: the value does not fit the column`,
		},
	} {
		for loader, f := range loaders() {
			_, tx := sqlite(t, every())
			_, err := f(t.Context(), tx, ddl.SQLite, every(), labels(9, map[int]string{7: c.line}))
			row, ok := errors.AsType[*load.RowError](err)
			if !ok {
				t.Errorf("%s, %s = %v, want a *RowError in it", name, loader, err)
				continue
			}
			if got := (load.RowError{Column: row.Column, Member: row.Member, Line: row.Line}); got != c.want {
				t.Errorf("%s, %s: column %q, member %q, line %d, want %q, %q, %d", name, loader,
					got.Column, got.Member, got.Line, c.want.Column, c.want.Member, c.want.Line)
			}
			if line, ok := errors.AsType[*jsonl.LineError](err); !ok || line.Line != 7 {
				t.Errorf("%s, %s = %v, want a *jsonl.LineError on line 7 too", name, loader, err)
			}
			for _, kind := range []error{load.ErrUnknownColumn, load.ErrMissingColumn, load.ErrColumnType} {
				if errors.Is(err, kind) != errors.Is(c.kind, kind) {
					t.Errorf("%s, %s = %v, want %v and no other kind", name, loader, err, c.kind)
				}
			}
			if err.Error() != c.text {
				t.Errorf("%s, %s says %s, want %s", name, loader, err, c.text)
			}
		}
	}
}

// What it costs when this fails: a program takes a refusal of the database's,
// or of jsonl's, for one of a column or member this package can name.
func TestOnlyThisPackagesOwnRefusalIsARowError(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{
		"a row the database refuses": `{"label":"l1"}`,
		"a line jsonl refuses":       `{"label":"a","label":"b"}`,
	} {
		for loader, f := range loaders() {
			_, tx := sqlite(t, every())
			_, err := f(t.Context(), tx, ddl.SQLite, every(), labels(9, map[int]string{7: line}))
			if err == nil {
				t.Errorf("%s, %s took it", name, loader)
			}
			if row, ok := errors.AsType[*load.RowError](err); ok {
				t.Errorf("%s, %s = %v, which holds a *RowError of column %q, member %q", name, loader, err, row.Column, row.Member)
			}
		}
	}
}
