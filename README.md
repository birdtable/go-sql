<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/mark/go-sql-banner-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/mark/go-sql-banner-light.svg">
    <img src="docs/mark/go-sql-banner-light.svg" width="264" alt="go-sql">
  </picture>
</p>

# go-sql

One writer with group commit for your `database/sql` database, tables declared once as Go data, and safe DuckDB queries for SQL you didn't write.

[![Latest Release](https://img.shields.io/github/v/release/birdtable/go-sql)](https://github.com/birdtable/go-sql/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/birdtable/go-sql.svg)](https://pkg.go.dev/github.com/birdtable/go-sql)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

## Features

- `write` gives your program one writer for its database. Writes that wait at once share one commit, so you pay for the disk once, and a write that fails fails alone while the others land.
- `ddl` turns tables declared as Go data into the statements that make them in SQLite, PostgreSQL and DuckDB, comments and views included, and every statement is safe to run again.
- `migrate` moves a database forward one numbered step at a time. Each step lands with its version or not at all, and a database newer than your program is turned away.
- `query` runs one SELECT you didn't write against a DuckDB file, read only and locked down by DuckDB's own settings, under a time limit and caps on rows and bytes. `OneSelect` vets a query the same way before you keep it, and a `Checker` vets many.
- `load` inserts JSON lines as rows of a `ddl` table, in a transaction you own, and tells you which line was bad. `Bulk` loads the same lines faster, up to 100 rows a statement.
- No driver comes with it: you open the database with the one you choose.

## Install

```sh
go get github.com/birdtable/go-sql@latest
```

You need Go 1.27.4 or later, and a `database/sql` driver of your own. Import only the packages you use, such as `github.com/birdtable/go-sql/write`.

## Quick start

Three goroutines write at once through one writer, and every row lands:

```go
func Example() {
	dir, err := os.MkdirTemp("", "myprogram")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	db, err := sql.Open("sqlite", filepath.Join(dir, "events.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE events (name TEXT)`); err != nil {
		log.Fatal(err)
	}

	w := write.New(db, write.Options{}) // one writer for the database, shared by every goroutine
	var wg sync.WaitGroup
	for _, name := range []string{"start", "save", "stop"} {
		wg.Go(func() {
			err := w.Do(ctx, func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO events (name) VALUES (?)`, name)
				return err
			})
			if err != nil {
				log.Print(err)
			}
		})
	}
	wg.Wait() // each Do has returned, so its row has committed
	if err := w.Close(); err != nil {
		log.Fatal(err)
	}

	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM events`).Scan(&n); err != nil {
		log.Fatal(err)
	}
	fmt.Println(n, "events")
	// Output: 3 events
}
```

`go test` runs this and checks what it prints. It opens SQLite with `modernc.org/sqlite`; any `database/sql` driver works the same way.

`Do` returns once the write has committed, or with its error. The function you pass may run more than once, when another write in its batch failed, so anything it does outside the transaction must be safe to repeat. It mustn't call `Do` or `Close` on the same writer.

## Packages

| Package | What it does |
|---|---|
| [`write`](https://pkg.go.dev/github.com/birdtable/go-sql/write) | One writer for a database, over `database/sql`. The writes waiting at once go in one transaction, up to `Options.MaxBatch`; a failed batch is retried write by write. `Close` commits what's queued. |
| [`ddl`](https://pkg.go.dev/github.com/birdtable/go-sql/ddl) | Tables declared as Go data, rendered for SQLite, PostgreSQL and DuckDB: columns, keys, indexes, CHECKs, comments, views, and named queries for the rows that break a rule. A table that's already there is left as it is. Standard library only. |
| [`migrate`](https://pkg.go.dev/github.com/birdtable/go-sql/migrate) | Changes the tables of a database that exists, one `Step` per version, each step and its version in one write of the writer. It runs the steps you write and works out none itself. |
| [`query`](https://pkg.go.dev/github.com/birdtable/go-sql/query) | Answers one SELECT at a time from a DuckDB file opened read only and locked down, under `Limits` of time, rows, bytes, memory and threads, with `OpenTimeout` for a time of its own for opening. `OneSelect` makes the same one-SELECT check alone, and a `Checker` makes it for many queries. Your program registers [duckdb-go](https://github.com/duckdb/duckdb-go); `query` imports no driver. |
| [`load`](https://pkg.go.dev/github.com/birdtable/go-sql/load) | Inserts JSON lines, given as bytes, as rows of a `ddl` table, in a transaction you own. A bad line fails the call, and its error names the line, and in a `RowError` the column and the member. `Bulk` sends up to 100 rows a statement: when the database refuses one, its error names the range of lines, and `Lines` in a new transaction finds the line. |

`load` reads JSON lines with [go-files](https://pkg.go.dev/github.com/birdtable/go-files/jsonl)' `jsonl`. [`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite) is the database the tests run against, and no package imports it. Those are the two modules `go.mod` requires directly.

## Platforms

go-sql runs on Linux, macOS and Windows, the same on each. CI tests it on Linux (amd64), macOS (arm64) and Windows (amd64); on Linux (arm64), macOS (amd64) and Windows (arm64) it's built, not tested.

- **`query`** needs duckdb-go, which needs cgo and builds on Linux, macOS and Windows on amd64, and on Linux and macOS on arm64. CI tests `query` against DuckDB on Linux, macOS and Windows.
- **`migrate`** is tested in SQLite and DuckDB. It takes PostgreSQL too, but no test runs it there.

## Compared with

- **`database/sql` with `SetMaxOpenConns(1)`**: the simplest single writer for SQLite. Pick it when writes are few and each can wait for its own commit.
- [**Atlas**](https://atlasgo.io): declarative schemas and planned migrations for SQLite, PostgreSQL, MySQL and more. Pick it for SQLite or PostgreSQL alone; `ddl` is for DuckDB, or one schema across all three.
- [**goose**](https://github.com/pressly/goose): migrations as SQL or Go files, with down steps and a CLI. Pick it when you want migration files you run by hand. `migrate` takes steps as Go data and goes forward only.
- **duckdb-go on its own**: when the queries are your own, open DuckDB and set what you need. `query` is for SQL that comes from someone else.

## Status

go-sql is v0, so the API may still change between minor versions. Every change is listed in the [CHANGELOG](CHANGELOG.md) and on the [releases page](https://github.com/birdtable/go-sql/releases). [`api/contract.txt`](api/contract.txt) lists what a program may rely on, one promise a line, each held by a test.

A `Commit` that returns an error is taken to have committed nothing. Over a network a database can commit and lose the reply, so there make each write safe to repeat.

## Docs

- [API reference](https://pkg.go.dev/github.com/birdtable/go-sql)
- [Contributing](CONTRIBUTING.md)
- [Reporting a security problem](SECURITY.md): please don't open a public issue. Use GitHub's private vulnerability reporting.

## License

[Apache-2.0](LICENSE). See also [NOTICE](NOTICE).
