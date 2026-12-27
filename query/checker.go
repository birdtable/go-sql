package query

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// A Checker makes the check of [OneSelect] for many queries, in one in-memory
// database it opens once. It judges each query alone: nothing of a query is
// run, so none changes what the Checker answers for the next. It is safe for
// use by many goroutines, which it takes one at a time.
type Checker struct{ r *Runner }

// NewChecker opens the in-memory database a Checker parses in, through the
// driver the program registers as "duckdb". It touches no file. The database
// takes [Open]'s lockdown except read only, which DuckDB refuses for an
// in-memory database: extension autoload, autoinstall and unsigned
// extensions off and enable_external_access off as it opens, then the same
// settings as Open in the same order, read back the same way. Its limits are
// 1 thread and 64 MiB of memory. NewChecker is refused with
// context.DeadlineExceeded past 10 s, or sooner where ctx says so; ctx bounds
// the opening alone, not the Checker's life. The caller closes it.
func NewChecker(ctx context.Context) (*Checker, error) {
	db, err := sql.Open(driverName, ":memory:?"+parseSettings)
	if err != nil {
		return nil, fmt.Errorf("query: open a database to parse in: %w", err)
	}
	db.SetMaxOpenConns(1)
	r := &Runner{db: db, limits: parseLimits(), inMemory: true}
	ctx, cancel := context.WithTimeout(ctx, r.limits.Timeout)
	defer cancel()
	if err := r.lockDown(ctx); err != nil {
		return nil, errors.Join(err, r.Close())
	}
	return &Checker{r: r}, nil
}

// OneSelect answers for query as the package's [OneSelect] does, with the
// same errors. Each query has 10 s of its own, from when the Checker takes
// it, or less where ctx says so, and is refused with
// context.DeadlineExceeded past them. After Close it answers ErrClosed.
func (c *Checker) OneSelect(ctx context.Context, query string) error {
	c.r.mu.Lock()
	defer c.r.mu.Unlock()
	if c.r.closed {
		return ErrClosed
	}
	ctx, cancel := context.WithTimeout(ctx, c.r.limits.Timeout)
	defer cancel()
	return c.r.oneSelect(ctx, query)
}

// Close closes the Checker's database. A query after it is refused with
// ErrClosed, and a second Close does nothing.
func (c *Checker) Close() error { return c.r.Close() }
