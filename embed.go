// Package whydah exposes repository-level assets embedded into the Go binary.
package whydah

import "embed"

// MigrationsFS embeds the canonical SQL migrations under packages/core/drizzle
// so deployments without the repository checkout can still migrate.
//
//go:embed packages/core/drizzle
var MigrationsFS embed.FS
