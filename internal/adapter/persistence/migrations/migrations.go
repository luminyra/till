// Package migrations holds till's schema, which cask applies at start.
//
// A migration that was released is frozen: cask keeps the checksum of the whole
// file, comments included, and a deployed till does not start with another. Put
// every change in a new file with the next number. The header of 0001_init.sql
// says that it is edited in place and the database recreated. That is no longer so,
// and stands there only because the file cannot change.
package migrations

import "embed"

// FS holds the migration files.
//
//go:embed *.sql
var FS embed.FS
