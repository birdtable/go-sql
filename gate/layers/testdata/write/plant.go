// Package write is a planted package of the row write: its code imports nothing of the module and
// nothing past the standard library, no database driver either.
package write

import _ "modernc.org/sqlite" // want layers-write
