// Package migrate changes the tables of a database that already exists, one
// step per version, through the database's one [write.Writer].
//
// A program lists its steps, version 1 first and each one more than the last,
// and gives the whole list to [Run] every time it starts. Run makes the steps
// the database has not had, in order. It keeps the versions made in the table
// [Table], which it makes itself.
//
// It promises, in SQLite and DuckDB:
//
//   - A step's statements and its version are one write of the writer, so a
//     step that fails leaves the version where it was and the tables as they
//     were. No two steps share a write.
//   - A step the database has had is not made again.
//   - A database at a version past the last step is refused with [ErrNewer].
//   - Steps whose versions do not run 1, 2, 3 are refused before anything is
//     run.
//
// All of this rests on a database that rolls back a change to its tables with
// the rest of a transaction. PostgreSQL does too and is a dialect Run takes,
// but no test runs migrate in it. A step's statements are the caller's, written
// for its database: none may begin, commit or roll back a transaction. As any
// write of the writer, a step may run more than once before it commits.
//
// migrate works out no change from two sets of tables: a step says its own.
//
// DuckDB holds fewer forms of ALTER TABLE than SQLite or PostgreSQL. A step for
// it may add a column, with a default or without, NOT NULL with a default, or
// unique, and may add a primary key to a column that is there. It may not add a
// column that has a CHECK or is the primary key.
package migrate
