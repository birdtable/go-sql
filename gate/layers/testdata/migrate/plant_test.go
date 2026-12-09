package migrate_test

import (
	_ "github.com/birdtable/go-sql/gate/layers/testdata/norow" // want layers-migrate-tests
	_ "github.com/birdtable/go-sql/migrate"
	_ "modernc.org/sqlite"
)
