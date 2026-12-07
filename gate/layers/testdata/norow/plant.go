// Package norow is a planted package with no row in layers.yaml: any import of the module is red.
package norow

import _ "github.com/birdtable/go-sql/write" // want layers-no-row
