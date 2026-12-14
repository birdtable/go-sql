// Package load is a planted package of the row load: its code imports ddl, go-files' jsonl and the
// standard library, and no database driver.
package load

import (
	_ "github.com/birdtable/go-files/jsonl"
	_ "github.com/birdtable/go-sql/ddl"
	_ "github.com/birdtable/go-sql/write" // want layers-load
	_ "modernc.org/sqlite"                // want layers-load
)
