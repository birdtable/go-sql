package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/birdtable/go-sql/ddl"
	"github.com/birdtable/go-sql/write"
)

// Table is the table that holds the versions a database has had, one row each.
const Table = "migrate_version"

// ErrNewer is a database at a version past the program's last step: a newer
// program changed it.
var ErrNewer = errors.New("migrate: the database is newer than the program")

// A Step is the change that takes a database to Version from the one before.
type Step struct {
	Version    int
	Statements []string // one statement each, run in order
}

// versions is [Table].
func versions() ddl.Table {
	return ddl.Table{
		Name:       Table,
		Columns:    []ddl.Column{{Name: "version", Type: ddl.Integer}},
		PrimaryKey: []string{"version"},
	}
}

// Run makes, in order, each of steps that w's database has not had. d is the
// database's dialect, which [Table] is made in.
//
// An error names the step it stopped at; the steps before it stay made. A ctx
// that ends stops Run, and the step then in hand may still commit.
func Run(ctx context.Context, w *write.Writer, d ddl.Dialect, steps []Step) error {
	for i, s := range steps {
		if s.Version != i+1 {
			return fmt.Errorf("migrate: step %d of the list has version %d, want %d", i+1, s.Version, i+1)
		}
	}
	create, err := ddl.Render(d, []ddl.Table{versions()})
	if err != nil {
		return err
	}
	var at int
	err = w.Do(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if err := exec(ctx, tx, create); err != nil {
			return err
		}
		at, err = version(ctx, tx)
		return err
	})
	if err != nil {
		return fmt.Errorf("migrate: reading the version: %w", err)
	}
	if at > len(steps) {
		return fmt.Errorf("%w: it is at version %d and the last step is %d", ErrNewer, at, len(steps))
	}
	for _, s := range steps[at:] {
		if err := w.Do(ctx, s.apply); err != nil {
			return fmt.Errorf("migrate: step %d: %w", s.Version, err)
		}
	}
	return nil
}

// apply makes s in tx, unless the database has had it since Run read its
// version, as when the writer runs a write again after its batch failed.
// Two programs that migrate one database at once are not tested: in SQLite
// the second may fail on a busy database rather than skip the step. The
// version is the table's primary key, so no step is recorded twice.
func (s Step) apply(ctx context.Context, tx *sql.Tx) error {
	at, err := version(ctx, tx)
	if err != nil || at >= s.Version {
		return err
	}
	if err := exec(ctx, tx, s.Statements); err != nil {
		return err
	}
	// The version is written as a literal: the databases do not share a
	// placeholder, and an int's digits are all it can hold.
	_, err = tx.ExecContext(ctx, "INSERT INTO "+Table+" (version) VALUES ("+strconv.Itoa(s.Version)+")") //nolint:gosec // G202: Table is a const and the version an int's digits from strconv
	return err
}

// version is the last version the database has had, 0 for none.
func version(ctx context.Context, tx *sql.Tx) (int, error) {
	var v int
	err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM "+Table).Scan(&v)
	return v, err
}

// exec runs statements in tx, in order.
func exec(ctx context.Context, tx *sql.Tx, statements []string) error {
	for _, s := range statements {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}
