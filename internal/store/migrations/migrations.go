// Package migrations holds till's schema, which cask applies at start.
package migrations

import "embed"

// FS holds the migration files.
//
//go:embed *.sql
var FS embed.FS
