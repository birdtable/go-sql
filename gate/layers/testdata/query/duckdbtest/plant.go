// Package duckdbtest is a planted package of the row query/duckdbtest: it imports query, the DuckDB
// driver and the standard library, and no other driver. The DuckDB driver is not planted, as this
// module does not require it.
package duckdbtest

import _ "modernc.org/sqlite" // want layers-query/duckdbtest
