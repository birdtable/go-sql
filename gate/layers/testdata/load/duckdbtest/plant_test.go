package duckdbtest_test

import (
	_ "github.com/birdtable/go-files/jsonl"
	_ "github.com/birdtable/go-sql/load"
	_ "modernc.org/sqlite" // want layers-load/duckdbtest-tests
)
