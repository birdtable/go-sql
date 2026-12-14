// Package query is a planted package of the row query: its code imports nothing of the module and
// nothing past the standard library, no database driver either.
package query

import _ "modernc.org/sqlite" // want layers-query
