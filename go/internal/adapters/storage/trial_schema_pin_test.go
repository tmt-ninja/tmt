package storage

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

// Frozen from tmt-adapters/src/storage at 7bb31fbfa9 before CLI retirement.
// Pin the Go ledger in order, including every migration name, SQL filename and
// byte, and the independent hook queue version. NUL separates each field.
func TestTrialSchemaPinsMatchNativeSources(t *testing.T) {
	const want = "bda3d1b48e3ee252a500165911b6a5f4e2d5fcaa5ca16374cb70c171bd85e9c9"
	if SchemaVersion != 103 || hookQueueVersion != 3 {
		t.Fatalf("incompatible schema: migrations %d, hook queue %d", SchemaVersion, hookQueueVersion)
	}
	digest := sha256.New()
	for _, name := range migrationNames {
		fmt.Fprintf(digest, "%s\x00", name)
	}
	files, err := Schema.ReadDir("schema")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		data, err := Schema.ReadFile("schema/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(digest, "%s\x00%s\x00", file.Name(), data)
	}
	if got := fmt.Sprintf("%x", digest.Sum(nil)); got != want {
		t.Fatalf("migration names or SQL differ from the recorded Go migration history: got %s, want %s", got, want)
	}
}
