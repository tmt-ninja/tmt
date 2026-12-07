package storage

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"testing"
)

// The trial opens Ben's native root only at the exact native schema, so a
// native migration or hook-queue version that Go has not ported must fail
// here before a trial build ships. scripts/check-schema-copy.sh pins the SQL
// files; this pins the migration list and the queue version.
func TestTrialSchemaPinsMatchNativeSources(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile("../../../../rust/crates/tmt-adapters/src/storage/" + path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	var native []string
	for _, match := range regexp.MustCompile(`migration!\(\s*"([^"]+)"`).FindAllStringSubmatch(read("migrations.rs"), -1) {
		native = append(native, match[1])
	}
	if !slices.Equal(native, migrationNames[:]) {
		t.Fatalf("trial needs a migration port: native has %d migrations, Go %d (first difference near %q)",
			len(native), len(migrationNames), firstDifference(native, migrationNames[:]))
	}
	queue := regexp.MustCompile(`pub const QUEUE_SCHEMA_VERSION: u32 = (\d+);`).FindStringSubmatch(read("hook_queue.rs"))
	if queue == nil {
		t.Fatal("native hook queue version not found")
	}
	if version, err := strconv.Atoi(queue[1]); err != nil || version != hookQueueVersion {
		t.Fatalf("trial needs a migration port: native hook queue version %s, Go %d", queue[1], hookQueueVersion)
	}
}

func firstDifference(native, port []string) string {
	for i := range min(len(native), len(port)) {
		if native[i] != port[i] {
			return native[i]
		}
	}
	if len(native) > len(port) {
		return native[len(port)]
	}
	return ""
}
