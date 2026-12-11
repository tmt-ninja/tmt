package colabstore

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestColabSchemaMatchesNativeMigrationHistory(t *testing.T) {
	path := filepath.Join("../../../../..", "extensions", "tmt-colab", "rust", "tmt-colab", "src", "store", "schema.rs")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, list, ok := strings.Cut(string(source), "const MIGRATIONS: &[&str] = &[")
	if !ok {
		t.Fatal("native Colab migration list missing")
	}
	list, _, ok = strings.Cut(list, "\n];")
	if !ok {
		t.Fatal("native Colab migration list has no end")
	}
	native := regexp.MustCompile(`(?s)r#"(.*?)"#,`).FindAllStringSubmatch(list, -1)
	steps, err := schemaSteps()
	if err != nil {
		t.Fatal(err)
	}
	if len(native) != len(steps) {
		t.Fatalf("native steps = %d, Go steps = %d", len(native), len(steps))
	}
	for i, sql := range steps {
		if strings.TrimSpace(sql) != strings.TrimSpace(native[i][1]) {
			t.Errorf("migration %d differs from the native SQL", i+1)
		}
	}
}
