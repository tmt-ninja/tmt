package storage

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"slices"
	"strings"
)

// Schema holds the migration files, byte-identical copies of
// rust/crates/tmt-adapters/src/storage/schema (checked by go/scripts/check-schema-copy.sh).
// The Rust files stay the single owner; refresh the copies, never edit them here.
//
//go:embed schema/*.sql
var Schema embed.FS

// Embed the approved Go migration owners themselves so that the exporter
// describes the compiled binary even outside a source checkout.
//
//go:embed schema.go migration_names.go migrations.go migration_rebuilds.go hook_queue_schema.go hook_queue_bootstrap.go
var compiledSchemaOwners embed.FS

type CompiledSchemaSource struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// CompiledSchemaSources hashes the SQL and Go owners at their repository paths.
// The preparation caller binds the resulting evidence to its captured cut.
func CompiledSchemaSources() ([]CompiledSchemaSource, error) {
	const owner = "go/internal/adapters/storage/"
	var sources []CompiledSchemaSource
	for _, input := range []struct {
		files embed.FS
		dir   string
	}{{Schema, "schema"}, {compiledSchemaOwners, "."}} {
		entries, err := fs.ReadDir(input.files, input.dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if input.dir != "." {
				name = input.dir + "/" + name
			}
			body, err := input.files.ReadFile(name)
			if err != nil {
				return nil, err
			}
			digest := sha256.Sum256(body)
			sources = append(sources, CompiledSchemaSource{Path: owner + name, SHA256: hex.EncodeToString(digest[:])})
		}
	}
	slices.SortFunc(sources, func(a, b CompiledSchemaSource) int { return strings.Compare(a.Path, b.Path) })
	return sources, nil
}
