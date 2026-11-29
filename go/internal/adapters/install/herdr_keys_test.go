package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallHerdrBlockUsesNativeShellQuoting(t *testing.T) {
	block, err := herdrBackKeyBlock("/opt/tmt bin/tmt")
	if err != nil {
		t.Fatal(err)
	}
	want := "# BEGIN tmt herdr keys (managed by tmt install herdr)\n[[keys.command]]\nkey = \"prefix+G\"\ntype = \"shell\"\ncommand = \"'/opt/tmt bin/tmt' ops squad back\"\n# END tmt herdr keys\n"
	if block != want {
		t.Fatalf("Herdr block = %q; want %q", block, want)
	}
	if block, err := herdrBackKeyBlock("/a'b/tmt"); err != nil || !strings.Contains(block, "\"'/a'\\\\''b/tmt' ops squad back\"") {
		t.Fatalf("Herdr escaped block = %q (%v)", block, err)
	}
}

func TestInstallHerdrRechecksOriginalAndRemovesOnlyOwnedCandidate(t *testing.T) {
	world := t.TempDir()
	path := filepath.Join(world, "config.toml")
	original := []byte("old\n")
	concurrent := []byte("new user edit\n")
	if err := os.WriteFile(path, original, 0640); err != nil {
		t.Fatal(err)
	}
	var staged string
	_, err := publishHerdrKeys(path, original, []byte("replacement\n"), func(candidate string) string {
		staged = candidate
		if info, err := os.Stat(candidate); err != nil || info.Mode().Perm() != 0640 {
			t.Fatalf("validating candidate mode: %v (%v)", info, err)
		}
		if err := os.WriteFile(path, concurrent, 0640); err != nil {
			t.Fatal(err)
		}
		return ""
	})
	if err == nil || !strings.Contains(err.Error(), "changed meanwhile") {
		t.Fatalf("concurrent edit error = %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(concurrent) {
		t.Fatalf("user edit overwritten: %q (%v)", data, err)
	}
	if _, err := os.Lstat(staged); !os.IsNotExist(err) {
		t.Fatalf("candidate left behind: %v", err)
	}
}

func TestInstallHerdrCannotReplaceExecutableOrNativeName(t *testing.T) {
	world := t.TempDir()
	body := []byte("retained\n")
	for name, mode := range map[string]os.FileMode{"launcher": 0700, "tmt": 0600} {
		path := filepath.Join(world, name)
		if err := os.WriteFile(path, body, mode); err != nil {
			t.Fatal(err)
		}
		_, err := publishHerdrKeys(path, body, []byte("replacement\n"), func(string) string { return "" })
		if err == nil {
			t.Fatalf("executable was admitted: %s", path)
		}
		if content, err := os.ReadFile(path); err != nil || string(content) != string(body) {
			t.Fatalf("executable overwritten: %q (%v)", content, err)
		}
	}
}
