// Package ddl renders tables declared as Go data into the statements that
// create them in SQLite, PostgreSQL and DuckDB, so a table is written once
// and every database makes it from the same definition.
//
// [Render] gives one statement per string. Every CREATE carries IF NOT
// EXISTS, sequences and indexes among them, and PostgreSQL's foreign keys
// are added only where they are missing, so the statements may run again on
// a database that has them. A table that is already there is kept as it is:
// a column added to its definition is not added to it.
//
// The output is the same bytes whatever order the tables come in: they go
// by name, and each one's columns, keys and indexes in the order its
// definition gives them.
//
// # Types
//
// Where a database has no type for a time, a length of time, a truth, an
// exact amount or a list, the nearest it has is written. SQLite and
// PostgreSQL keep a time as integer Unix milliseconds, a length of time as
// integer milliseconds, a truth as 0 or 1 held by a CHECK, an amount as a
// real and a list as JSON text. DuckDB has each.
//
// # CHECK
//
// A column's Check is the expression every database is given, and CheckIn
// gives one dialect another where they do not share it: a time is integer
// milliseconds in SQLite and PostgreSQL and a TIMESTAMPTZ in DuckDB. A bare
// word that is exactly the name of a column of the table is that column, so
// write keywords and types in capitals, and each column a database reserves
// is quoted. Two spellings are translated: a blob's length is its
// octet_length for DuckDB, and a GLOB is the anchored regular expression it
// means for PostgreSQL. The rest is as written.
//
// # Foreign keys
//
// SQLite and PostgreSQL check a foreign key at commit, so rows may come in
// any order inside a transaction; SQLite checks it only on a connection that
// turns foreign_keys on. DuckDB is given none, since it cannot defer one:
// [References] is one query per key that counts the rows with no parent.
// A key is written only where the table it names is among those rendered.
//
// # Comments, views and checks
//
// A table's and a column's Comment are COMMENT ON statements in DuckDB and
// PostgreSQL, which keep them where a program reads them back:
// duckdb_tables() and duckdb_columns() in DuckDB, obj_description and
// col_description in PostgreSQL. SQLite keeps none. PostgreSQL's comment is
// written for a connection whose client_encoding is UTF8: under SJIS, GBK
// and the like, the last byte of a character can join the backslash after it,
// so a comment taken from data must be run over a UTF8 connection.
//
// A [View] is declared as data and made by [RenderViews], after the tables.
// A table's Checks are named queries of the rows that break a rule, which
// [Checks] gives as [References] gives its counts.
package ddl
