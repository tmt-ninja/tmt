package digesthistory

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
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
	root := filepath.Join("..", "..", "..", "..", "..", "extensions", "tmt-digest", "rust", "tmt-digest", "src", "history")
	ddl := regexp.MustCompile(`(?m)^[ \t]*(CREATE (?:TABLE|INDEX)[^;]+;)`)
	var native strings.Builder
	for _, name := range []string{"store.rs", "store/usage.rs", "store/decision.rs"} {
		source, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		statements := ddl.FindAllStringSubmatch(string(source), -1)
		if len(statements) == 0 {
			t.Fatalf("no native history DDL in %s", name)
		}
		for _, statement := range statements {
			native.WriteString(statement[1])
			native.WriteByte('\n')
		}
	}
	if schema != native.String() {
		t.Fatalf("compiled Digest history schema differs from native:\n%s", native.String())
	}
}
