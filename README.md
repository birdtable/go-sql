<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/mark/go-sql-banner-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/mark/go-sql-banner-light.svg">
    <img src="docs/mark/go-sql-banner-light.svg" width="264" alt="go-sql: a database drum with a teal lid, then a bird in flight, teal to indigo, and the name">
  </picture>
</p>

# go-sql

One writer for a `database/sql` database, with group commit, and tables declared once as Go data.

[![Latest Release](https://img.shields.io/github/v/release/birdtable/go-sql)](https://github.com/birdtable/go-sql/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/birdtable/go-sql.svg)](https://pkg.go.dev/github.com/birdtable/go-sql)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

Some databases take one writer at a time, and each commit waits for the disk. go-sql gives a program
one writer for its database: each write is a function of a transaction, and the writes that wait at
once share one commit. A write that fails fails alone, and the others land. `write` is for any
`database/sql` database. `ddl` is for DuckDB, or for one schema across SQLite, PostgreSQL and
DuckDB. For SQLite or PostgreSQL alone, Atlas is the better pick.

## Install

```sh
go get github.com/birdtable/go-sql
```

go-sql needs Go 1.27 or later, and a `database/sql` driver of your choosing: it imports none.

## Quick start

```go
// record writes one event. Every goroutine of a program shares the one Writer.
func record(ctx context.Context, w *write.Writer, name string) error {
	return w.Do(ctx, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO events (name) VALUES (?)`, name)
		return err
	})
}

// recordAll records names at once through one writer on db, a *sql.DB you opened with your driver.
// A program keeps its writer for as long as it writes, and closes it before it closes the database.
func recordAll(ctx context.Context, db *sql.DB, names []string) error {
	w := write.New(db, write.Options{})
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() { errs[i] = record(ctx, w, name) })
	}
	wg.Wait()
	return errors.Join(append(errs, w.Close())...)
}
```

`Do` returns once the write has committed, or with its error. The function may run more than once,
when another write of its batch failed, so whatever it does outside the transaction must be safe to
do again. It must not call `Do` or `Close` of the same writer, and must not commit or roll back the
transaction. A panic in it ends the program: no caller's `recover` reaches the writer's goroutine.

A `Commit` that returns an error is taken to have committed nothing. A database reached over a network
can commit and then lose the reply, and the retry then makes those writes twice: on such a database,
make each write safe to repeat.

## What `write` promises

- A transaction holds at most `Options.MaxBatch` writes (256 where you don't say).
- A failed batch is rolled back and each of its writes is retried alone, so a write fails alone and
  the others land.
- `Close` commits what is queued, and a later write is refused with `ErrClosed`. It does not close
  the database.
- One caller's context never cancels another's write. A caller that stops waiting does not take its
  write back: one already queued is committed with the rest.

## What's inside

- [`write`](https://pkg.go.dev/github.com/birdtable/go-sql/write): `New`, `Writer.Do`,
  `Writer.Close`, `Options`, `DefaultMaxBatch` and `ErrClosed`.
- [`ddl`](https://pkg.go.dev/github.com/birdtable/go-sql/ddl): `Table` and its parts, `Render` for
  `SQLite`, `Postgres` and `DuckDB`, `Goldens`, `CheckGoldens`, `References`, `RenderJSON`,
  `View` and `RenderViews`, and `Check` and `Checks`.
- [`migrate`](https://pkg.go.dev/github.com/birdtable/go-sql/migrate): `Run`, `Step`, `Table` and
  `ErrNewer`.
- [`query`](https://pkg.go.dev/github.com/birdtable/go-sql/query): `Open`, `Runner.Run`,
  `Runner.Close`, `OneSelect`, `Limits`, `Answer` and its errors. It answers one SELECT from a DuckDB
  file opened read only and locked down by DuckDB's own settings, under a time limit and a row cap.
  `OneSelect` makes Run's one-SELECT check alone, to vet a query before it is made. The program
  registers duckdb-go, which needs cgo; `query` imports no driver.
- [`load`](https://pkg.go.dev/github.com/birdtable/go-sql/load): `Lines`, `ErrUnknownColumn`,
  `ErrMissingColumn` and `ErrColumnType`.

```go
statements, err := ddl.Render(ddl.SQLite, []ddl.Table{{
	Name:       "events",
	Columns:    []ddl.Column{{Name: "id", Type: ddl.Integer, Identity: true}, {Name: "name", Type: ddl.Text}},
	PrimaryKey: []string{"id"},
}})
```

Each statement may run again on a database that has what it makes. A table already there is left as
it is: `ddl` does not migrate. `migrate` does, by the steps you write:

```go
// w is the database's write.Writer. Give Run every step each time the program starts.
err := migrate.Run(ctx, w, ddl.SQLite, []migrate.Step{
	{Version: 1, Statements: []string{`CREATE TABLE events (name TEXT)`}},
	{Version: 2, Statements: []string{`ALTER TABLE events ADD COLUMN at INTEGER`}},
})
```

`write` is built on the standard library's `database/sql`, and `ddl` on the standard library alone.
`load` reads JSON lines with [go-files](https://pkg.go.dev/github.com/birdtable/go-files/jsonl)'
`jsonl`, one of the two modules `go.mod` requires directly. The other,
[modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite), is the database the tests run against;
the library doesn't import it.

## Platforms

Linux, macOS and Windows, with nothing that differs between them. It's tested on Linux (amd64),
macOS (arm64) and Windows (amd64). On Linux (arm64), macOS (amd64) and Windows (arm64) it builds,
but isn't tested.

## Stability

v0: the API may change between minor versions. [`api/contract.txt`](api/contract.txt) lists what a
program may rely on, one promise a line, each held by a test.

## Contributing

Bug reports, feature requests and pull requests are welcome, through the
[issue forms](https://github.com/birdtable/go-sql/issues/new/choose) and pull requests. They are
read as time allows, and no answer time is promised. [CONTRIBUTING.md](CONTRIBUTING.md) says how to
run the tests.

## Security

Please don't report a vulnerability in a public issue. [SECURITY.md](SECURITY.md) says how to
report one privately, through GitHub's private vulnerability reporting.

## License

[Apache-2.0](LICENSE). See also [NOTICE](NOTICE).
