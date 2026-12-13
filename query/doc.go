// Package query answers one SELECT at a time from a DuckDB database file,
// opened read only and locked down, under a time limit and a row cap. It is
// for a program that runs a query it did not write. The package imports no
// driver: the program registers DuckDB's, duckdb-go, under its own name,
// "duckdb", with a blank import.
//
// DuckDB's own settings do the lockdown. [Open] opens the file with
// access_mode READ_ONLY, then sets, in this order, enable_external_access
// off, LocalFileSystem disabled, extension autoload, autoinstall and
// community extensions off, memory_limit and threads from [Limits], and
// lock_configuration on last. It reads them back as DuckDB holds them and
// refuses the database where one is not as set, all but two:
// disabled_filesystems, which DuckDB reads back empty whatever it holds, and
// memory_limit, whose SET fails Open if DuckDB refuses it and which the lock
// holds after. The package adds only what DuckDB has no setting for: a
// one-statement check, the time limit and the row cap.
//
// It promises, where duckdb-go builds (Linux, macOS and Windows on amd64,
// Linux and macOS on arm64):
//
//   - Each of these is refused and changes nothing: a write, a file read, a
//     network read, an extension load, a settings change after Open, a
//     second statement, a query past Limits.Rows and one past
//     Limits.Timeout.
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
// Nothing bounds the bytes of an answer: Limits.Rows bounds its rows and
// Limits.Memory DuckDB's own memory, but a row's values are copied into the
// program's memory whole. A program that runs a query it did not write
// bounds the memory of the process it runs in.
//
// DuckDB keeps one database per file in a process. A file the program
// already has open with other settings, to write to it for one, is refused
// by DuckDB at Open.
package query
