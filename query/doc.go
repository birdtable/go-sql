// Package query answers one SELECT at a time from a DuckDB database file,
// opened read only and locked down, under a time limit and a row cap. It is
// for a program that runs a query it did not write. The package imports no
// driver: the program registers DuckDB's, duckdb-go, under its own name,
// "duckdb", with a blank import.
//
// DuckDB's own settings do the lockdown. [Open] opens the file with
// access_mode READ_ONLY, extension autoload, autoinstall and unsigned
// extensions off, temp_directory empty and enable_external_access off already
// in force, so the file's first bytes load nothing and no query spills to
// disk, then sets, in this order, enable_external_access off, LocalFileSystem disabled, extension autoload, autoinstall and
// community extensions off, memory_limit and threads from [Limits], and
// lock_configuration on last. It reads them back as DuckDB holds them and
// refuses the database where one is not as set, all but two:
// disabled_filesystems, which DuckDB reads back empty whatever it holds, and
// memory_limit, whose SET fails Open if DuckDB refuses it and which the lock
// holds after. The package adds only what DuckDB has no setting for: a
// one-statement check, a refusal of a statement that holds, at any depth, a
// query of a kind that does more than read (an INSERT, UPDATE, DELETE or
// COPY in a WITH), a refusal by name of the functions that take SQL as text,
// log or checkpoint, the time limit and the row and byte caps. The file is
// as untrusted as a query: Open refuses one whose own views, macros or
// generated columns hold such a query or call a refused function, and the
// lockdown holds as the second line under both. The check reads what a DuckDB wrote; against a
// file made by hand, the lockdown is the line.
//
// [OneSelect] makes the one-statement check and the two refusals alone, as
// Run makes them, for a program that vets a query, a view's SELECT or a
// scalar macro's body before it makes one. It parses in an in-memory
// database of its own, locked down as Open locks a file but for read only.
//
// It promises, where duckdb-go builds (Linux, macOS and Windows on amd64,
// Linux and macOS on arm64):
//
//   - Each of these is refused and changes nothing: a write, one
//     inside a WITH included, a file read, a network read, an extension
//     load, a settings change after Open, a second statement, a query past
//     Limits.Rows and one past Limits.Timeout.
//   - A path that could carry settings into the driver's DSN, or name what
//     is not a local file, is refused with ErrName before anything opens.
//   - The values of a query go in only as bound values: [Runner.Run] never
//     writes one into the query's text.
//
// The network read is shown refused for the duckdb-go build the tests pin,
// which has no httpfs: DuckDB takes the URL for a local path and the
// disabled LocalFileSystem refuses it. A DuckDB with httpfs built in relies
// on enable_external_access alone.
//
// DuckDB makes the whole answer under Limits.Memory before a row is read:
// memory_limit bounds the engine, and Limits.Rows and Limits.Bytes bound
// the copy that reaches Go. A query that needs more memory has no place to
// spill to, and ends in DuckDB's own out-of-memory error.
//
// DuckDB keeps one database per file in a process, so a program holds one
// Runner a file. A second Open of a file while a Runner on it lives fails,
// since the first locked its configuration. A file the program already has
// open with other settings, to write to it for one, is refused by DuckDB at
// Open. A handle of the program's own on the file with the Runner's settings
// is the same database, and is locked down with it.
package query
