package migrations

import "embed"

// FS embeds all forward-only SQL migrations in lexicographical order.
//
//go:embed *.sql
var FS embed.FS
