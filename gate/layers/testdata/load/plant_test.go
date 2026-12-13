package load_test

import (
	_ "github.com/birdtable/go-sql/gate/layers/testdata/norow" // want layers-load-tests
	_ "github.com/birdtable/go-sql/load"
	_ "modernc.org/sqlite"
)
