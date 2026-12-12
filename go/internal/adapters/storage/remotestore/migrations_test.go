package remotestore

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRemoteMigrationSQLMatchesNative(t *testing.T) {
	native := filepath.Join("..", "..", "..", "..", "..", "extensions", "tmt-remote", "rust", "tmt-remote", "src", "store.rs")
	source, err := os.ReadFile(native)
	if err != nil {
		t.Fatal(err)
	}
	ledger := regexp.MustCompile(`"((?:CREATE TABLE IF NOT EXISTS _migrations )[^"]+)"`)
	nativeLedger := ledger.FindStringSubmatch(string(source))
	if len(nativeLedger) != 2 || migrationLedgerDDL != nativeLedger[1] {
		t.Fatal("Remote migration ledger DDL differs from native")
	}
	_, block, ok := strings.Cut(string(source), "const MIGRATIONS: [(&str, &str); ")
	if !ok {
		t.Fatal("native Remote migration declaration is missing")
	}
	_, block, ok = strings.Cut(block, "] = [\n")
	if !ok {
		t.Fatal("native Remote migration declaration has changed")
	}
	block, _, ok = strings.Cut(block, "\n];")
	if !ok {
		t.Fatal("native Remote migration declaration is incomplete")
	}
	entry := regexp.MustCompile(`\(\s*"([a-z_]+)"\s*,\s*"([^"\\]*)"\s*,?\s*\)\s*,`)
	nativeEntries := entry.FindAllStringSubmatch(block, -1)
	comments := regexp.MustCompile(`(?m)^[\t ]*//[^\n]*`)
	if remainder := strings.TrimSpace(comments.ReplaceAllString(entry.ReplaceAllString(block, ""), "")); remainder != "" {
		t.Fatalf("unrecognized native Remote migration text: %q", remainder)
	}
	if len(nativeEntries) != len(remoteMigrations) {
		t.Fatalf("Go has %d migrations, native has %d", len(remoteMigrations), len(nativeEntries))
	}
	for index, migration := range remoteMigrations {
		native := nativeEntries[index]
		if migration.name != native[1] {
			t.Errorf("migration %d name = %q, native = %q", index+1, migration.name, native[1])
		}
		if migration.sql != native[2] {
			t.Errorf("migration %d (%s) SQL differs from native", index+1, migration.name)
		}
	}
}
