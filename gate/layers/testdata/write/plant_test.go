package write_test

import (
	_ "github.com/birdtable/go-sql/gate/layers/testdata/norow" // want layers-write-tests
	_ "github.com/birdtable/go-sql/write"
	_ "modernc.org/sqlite"
)
