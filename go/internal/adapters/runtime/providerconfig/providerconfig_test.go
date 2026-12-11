package providerconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInvalidDocumentsNameTheSourceWithoutEchoingValues is native
// provider_config.rs invalid_provider_documents_name_the_source_without_echoing_values,
// plus rows for the remaining reasons and the toml_edit span rules.
func TestInvalidDocumentsNameTheSourceWithoutEchoingValues(t *testing.T) {
	const path = "/fixture/providers.toml"
	for _, row := range []struct {
		text         string
		line, column int
		cause        string
	}{
		// Native unit table.
		{"[unknown]\ncommand = ['secret']", 1, 2, "unknown provider"},
		{"[agy]\nextra = 'secret'", 2, 1, "unknown provider launch field"},
		{"[agy]\ncommand = 'secret'", 2, 11, "command must be a nonempty array"},
		{"[agy]\ncommand = ['secret', 1]", 2, 22, "command words must be strings without NUL"},
		{"[agy.env]\nTMT_HOME = 'secret'", 2, 1, "invalid or reserved environment variable"},
		{"[agy.env]\nLIMIT = 42", 2, 9, "environment values must be strings without NUL"},
		// Remaining reasons.
		{"agy = 'secret'", 1, 7, "provider must be a table"},
		{"[[agy]]\ncommand = ['secret']", 1, 1, "provider must be a table"},
		{"[agy]\ncommand = []", 2, 11, "command must be a nonempty array"},
		{"[agy]\ncommand = ['-secret']", 2, 12, "invalid command executable"},
		{"[agy]\ncommand = ['']", 2, 12, "invalid command executable"},
		{"[agy]\ncommand = [\"se\\tcret\"]", 2, 12, "invalid command executable"},
		{"[agy]\ncommand = ['ok', \"a\\u0000b\"]", 2, 18, "command words must be strings without NUL"},
		{"[agy]\ncommand = [\n  'ok', # first\n  [1],\n]", 4, 3, "command words must be strings without NUL"},
		{"[agy]\nenv = 'secret'", 2, 7, "env must be a table"},
		{"[agy.env]\nTMUX = 'secret'", 2, 1, "invalid or reserved environment variable"},
		{"[agy.env]\n\"1A\" = 'secret'", 2, 1, "invalid or reserved environment variable"},
		{"[agy]\nenv = { A = 'x', B = 1 }", 2, 22, "environment values must be strings without NUL"},
		// A [table] spans from its header; a dotted table from its key
		// segment (CI native-pairs, run 47646573939).
		{"[agy]\n[agy.env.A]\nB = 'secret'", 2, 1, "environment values must be strings without NUL"},
		{"# c\nagy.env.A.B = 'secret'", 2, 9, "environment values must be strings without NUL"},
		// Item order: a [table] moves to the end of its parent when its
		// section ends, so [claude]'s field fails before agy's.
		{"[agy.env]\nA = 'x'\n[claude]\nextra = 1\n[agy]\nextra = 2", 4, 1, "unknown provider launch field"},
		{"[claude]\nextra = 1\n[agy]\nextra = 2", 2, 1, "unknown provider launch field"},
		// Character columns.
		{"[agy]\n\"é\" = 'secret'", 2, 1, "unknown provider launch field"},
		{"[agy]\ncommand = ['é', 1]", 2, 17, "command words must be strings without NUL"},
	} {
		_, failure := parse(path, row.text)
		if failure == nil {
			t.Fatalf("%q: accepted", row.text)
		}
		want := fmt.Sprintf("%s:%d:%d: %s", path, row.line, row.column, row.cause)
		if failure.Error() != want {
			t.Fatalf("%q: %s; want %s", row.text, failure, want)
		}
		if strings.Contains(failure.Error(), "secret") {
			t.Fatalf("%q echoes a value: %s", row.text, failure)
		}
	}
	failure := func() *Error { _, failure := parse(path, "[agy]\ncommand = ['secret'\n"); return failure }()
	if failure == nil || !strings.HasSuffix(failure.Error(), ": invalid TOML") || failure.Line == 0 ||
		strings.Contains(failure.Error(), "secret") {
		t.Fatalf("malformed TOML: %v", failure)
	}
}

func TestShowListsEveryProviderWithItsSource(t *testing.T) {
	config, failure := parse("/p", "[pi]\ncommand = ['/opt/pi', '--fast']\n[pi.env]\nZ = '1'\nA = ''\n[codex]\nenv = {}\n")
	if failure != nil {
		t.Fatal(failure)
	}
	data, err := json.Marshal(config.Show())
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"provider":"agy","command":{"value":["agy"],"source":"detected"},"env":{}},` +
		`{"provider":"claude","command":{"value":["claude"],"source":"detected"},"env":{}},` +
		`{"provider":"codex","command":{"value":["codex"],"source":"detected"},"env":{}},` +
		`{"provider":"cursor-agent","command":{"value":["cursor-agent"],"source":"detected"},"env":{}},` +
		`{"provider":"gemini","command":{"value":["gemini"],"source":"detected"},"env":{}},` +
		`{"provider":"muse","command":{"value":["muse"],"source":"detected"},"env":{}},` +
		`{"provider":"opencode","command":{"value":["opencode"],"source":"detected"},"env":{}},` +
		`{"provider":"pi","command":{"value":["/opt/pi","--fast"],"source":"file"},` +
		`"env":{"A":{"value":"","source":"file"},"Z":{"value":"1","source":"file"}}}]`
	if string(data) != want {
		t.Fatalf("show = %s\nwant   %s", data, want)
	}
}

func TestReadBoundsTheRegularFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if config, failure := Read(dir); failure != nil || len(config.Show()) != 8 {
		t.Fatalf("absent file: %v", failure)
	}
	check := func(want string) {
		t.Helper()
		_, failure := Read(dir)
		if failure == nil || failure.Error() != want {
			t.Fatalf("Read = %v; want %s", failure, want)
		}
	}
	if err := os.WriteFile(path, []byte("[agy]\ncommand = ['a']\n#"+strings.Repeat("x", maxBytes)), 0o600); err != nil {
		t.Fatal(err)
	}
	check(path + ": file exceeds 64 KiB")
	if err := os.WriteFile(path, []byte("[agy]\n# é\xff\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(path + ":2:4: file must be UTF-8")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target.toml")
	if err := os.WriteFile(target, []byte("[agy]\ncommand = ['a']\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	check(path + ": could not read a regular file")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	check(path + ": could not read a regular file")
}
