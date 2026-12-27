// Package colabstore owns the Colab extension's private space.db.
// It persists ciphertext and caller-admitted state under the native schema.
package colabstore

import (
	_ "embed"
	"fmt"
	"strings"
)

// SchemaVersion is what a build must understand to open a space. A step ends
// going back to an earlier release, which refuses a newer space, and stopped
// commands refuse an older one until a serve has migrated it. Derived data that
// other builds can ignore takes no step (see page_view.sql). The next step skips
// unwrittenVersion.
const SchemaVersion = 30

//go:embed schema.sql
var schemaSQL string

// Retain the native migration order and exact SQL. The data migrations at 22
// and 23 are applied separately, within the same SQLite transaction.
func schemaSteps() ([]string, error) {
	const prefix = "\n-- colab schema "
	parts := strings.Split(schemaSQL, prefix)
	if len(parts) != SchemaVersion+1 || parts[0] != "" {
		return nil, fmt.Errorf("expected %d Colab schema steps", SchemaVersion)
	}
	steps := make([]string, 0, SchemaVersion)
	for i, part := range parts[1:] {
		version, sql, ok := strings.Cut(part, "\n")
		if !ok || version != fmt.Sprintf("%02d", i+1) || strings.TrimSpace(sql) == "" {
			return nil, fmt.Errorf("invalid Colab schema step %d", i+1)
		}
		steps = append(steps, sql)
	}
	return steps, nil
}
