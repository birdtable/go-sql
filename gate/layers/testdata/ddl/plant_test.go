package ddl_test

import (
	_ "github.com/birdtable/go-sql/ddl"
	_ "github.com/birdtable/go-sql/gate/layers/testdata/norow" // want layers-ddl-tests
	_ "modernc.org/sqlite"
)
