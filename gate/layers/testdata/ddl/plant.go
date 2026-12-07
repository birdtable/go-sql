// Package ddl is a planted package of the row ddl: its code imports nothing of the module and
// nothing past the standard library, no database driver either.
package ddl

import _ "modernc.org/sqlite" // want layers-ddl
