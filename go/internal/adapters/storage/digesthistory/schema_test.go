package digesthistory

import (
	"crypto/sha256"
	"fmt"
	"os"
	"testing"
)

func TestCompiledHistorySchemaMatchesNative(t *testing.T) {
	file, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if schema != string(file) {
		t.Fatal("compiled Digest history schema differs from schema.sql")
	}
	// Freeze the v3 DDL from Rust Digest at 6df04312920c6eb6f71c8cbf243bbb3fc7a03b6d.
	// Concatenate CREATE TABLE and CREATE INDEX statements through each semicolon
	// in store.rs, store/usage.rs and store/decision.rs order, one newline each.
	const nativeSHA256 = "4bc89eb8d725b1246e2c2d6e600dd6d8f371c2cb8174d1e77891616c0c3c919d"
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(schema))); got != nativeSHA256 {
		t.Fatalf("compiled Digest history schema SHA-256 = %s, want %s", got, nativeSHA256)
	}
}
