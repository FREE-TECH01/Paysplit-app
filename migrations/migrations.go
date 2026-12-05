// Package migrations embeds the SQL migration files so the service can apply
// them from a single deployable binary.
package migrations

import "embed"

// FS contains every migration file in this directory.
//
//go:embed *.sql
var FS embed.FS
