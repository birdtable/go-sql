// Package migrate is a planted package of the row migrate: its code imports ddl, write and the
// standard library, and no database driver.
package migrate

import (
	_ "github.com/birdtable/go-sql/ddl"
	_ "github.com/birdtable/go-sql/write"
	_ "modernc.org/sqlite" // want layers-migrate
)
