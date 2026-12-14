package storage

import "testing"

// Each participating fixture owns its database in both build modes.
func parallelStorageFixture(t *testing.T) {
	t.Helper()
	t.Parallel()
}
