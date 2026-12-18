// Package db embeds the goose SQL migrations so they ship inside the binary.
package db

import "embed"

// Migrations holds the goose migration files applied at startup.
//
//go:embed migrations/*.sql
var Migrations embed.FS
