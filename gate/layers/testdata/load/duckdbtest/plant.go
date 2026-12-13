// Package duckdbtest is a planted package of the row load/duckdbtest: it imports load, ddl, the
// DuckDB driver and the standard library, and no other driver. The DuckDB driver is not planted, as
// this module does not require it.
package duckdbtest

import (
	_ "github.com/birdtable/go-files/jsonl" // want layers-load/duckdbtest
	_ "github.com/birdtable/go-sql/load"
	_ "modernc.org/sqlite" // want layers-load/duckdbtest
)
