package storage

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

// Pin the first 103 migrations from tmt-adapters/src/storage at 7bb31fbfa9
// separately from Go additions. NUL separates names, filenames and SQL.
func TestTrialSchemaPinsMatchNativeSources(t *testing.T) {
	const want = "bda3d1b48e3ee252a500165911b6a5f4e2d5fcaa5ca16374cb70c171bd85e9c9"
	if SchemaVersion != 104 || hookQueueVersion != 3 {
		t.Fatalf("incompatible schema: migrations %d, hook queue %d", SchemaVersion, hookQueueVersion)
	}
	digest := sha256.New()
	for _, name := range migrationNames[:103] {
		fmt.Fprintf(digest, "%s\x00", name)
	}
	files, err := Schema.ReadDir("schema")
	if err != nil {
		t.Fatal(err)
	}
	added := sha256.New()
	fmt.Fprintf(added, "%s\x00", migrationNames[103])
	for _, file := range files {
		data, err := Schema.ReadFile("schema/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		target := digest
		if file.Name() == "104.sql" {
			target = added
		}
		fmt.Fprintf(target, "%s\x00%s\x00", file.Name(), data)
	}
	const wantGo = "af1a4de593f85b12ade46b7209f862a538ca3ff8aa4364bf4604990d95cb358c"
	if got := fmt.Sprintf("%x", added.Sum(nil)); got != wantGo {
		t.Fatalf("migration 104 differs: got %s, want %s", got, wantGo)
	}
	if got := fmt.Sprintf("%x", digest.Sum(nil)); got != want {
		t.Fatalf("migration names or SQL differ from the recorded Go migration history: got %s, want %s", got, want)
	}
}
