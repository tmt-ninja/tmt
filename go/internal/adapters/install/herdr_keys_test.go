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
	// Native's toml_edit leaves & < > as they are (setup/herdr_keys.rs
	// block); an escaped form would make each build call the other's block
	// stale.
	if block, err := herdrBackKeyBlock("/a&b/<c>/tmt"); err != nil || !strings.Contains(block, "\ncommand = \"'/a&b/<c>/tmt' ops squad back\"\n") {
		t.Fatalf("Herdr block with & < > = %q (%v)", block, err)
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

// A target named like a TMT executable is refused whatever its mode (Go's
// own guard, labelled). A file with an execute bit under another name is a
// configuration like any other, as native: that half of this test was the
// refusal Ben's decision of 12-08 removed; its row is in
// TestHerdrConfigWithAnExecuteBitIsHandledAsNative.
func TestInstallHerdrCannotReplaceNativeName(t *testing.T) {
	world := t.TempDir()
	body := []byte("retained\n")
	for _, mode := range []os.FileMode{0700, 0600} {
		path := filepath.Join(world, "tmt")
		if err := os.WriteFile(path, body, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		_, err := publishHerdrKeys(path, body, []byte("replacement\n"), func(string) string { return "" })
		if err == nil {
			t.Fatalf("a TMT executable's name was admitted with mode %v", mode)
		}
		if content, err := os.ReadFile(path); err != nil || string(content) != string(body) {
			t.Fatalf("executable overwritten: %q (%v)", content, err)
		}
	}
}

func TestManagedHerdrKeyClassification(t *testing.T) {
	block, err := herdrBackKeyBlock("/private/new/tmt")
	if err != nil {
		t.Fatal(err)
	}
	old, err := herdrBackKeyBlock("/private/old/tmt")
	if err != nil {
		t.Fatal(err)
	}
	const free = "# key = \"prefix+G\"\n"
	const taken = "key = 'prefix+G'\n"
	for _, test := range []struct {
		name, text, managed string
		want                herdrKeyState
	}{
		{"absent", free, "", herdrKeysAbsent},
		{"incomplete", herdrKeyBegin + "\n", "", herdrKeysEdited},
		{"repeated", block + block, "", herdrKeysEdited},
		{"inverted", herdrKeyEnd + "\n" + block, "", herdrKeysEdited},
		{"current", free + block + free, block, herdrKeysCurrent},
		{"exact block takes precedence", block + taken, block, herdrKeysCurrent},
		{"stale", free + old + free, old, herdrKeysStale},
		{"taken without block", taken, "", herdrKeysTaken},
		{"taken outside stale block", taken + old, old, herdrKeysTaken},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, start, end := classifyHerdrKeys(test.text, block)
			if state != test.want {
				t.Fatalf("state = %v, want %v", state, test.want)
			}
			if test.managed == "" {
				if start != -1 || end != -1 {
					t.Fatalf("unexpected managed range [%d:%d]", start, end)
				}
			} else if start < 0 || end > len(test.text) || start > end || test.text[start:end] != test.managed {
				t.Fatalf("range [%d:%d] does not delimit the exact managed block", start, end)
			}
		})
	}
}

func TestManagedHerdrConfigDiscoveryIsReadOnly(t *testing.T) {
	world := t.TempDir()
	home := filepath.Join(world, "home")
	xdg := filepath.Join(world, "xdg")
	target := filepath.Join(world, "dotfiles.toml")
	link := filepath.Join(world, "config.toml")
	block, err := herdrBackKeyBlock("/private/old/tmt")
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(target, []byte(block), 0600))
	must(os.Symlink(target, link))
	fallback := filepath.Join(home, ".config", "herdr", "config.toml")
	must(os.MkdirAll(filepath.Dir(fallback), 0700))
	must(os.WriteFile(fallback, []byte(block), 0600))
	bad := filepath.Join(world, "incomplete.toml")
	must(os.WriteFile(bad, []byte(herdrKeyBegin+"\n"), 0600))

	for _, test := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"linked override", map[string]string{"HERDR_CONFIG_PATH": link, "XDG_CONFIG_HOME": xdg, "HOME": home}, link},
		{"relative override", map[string]string{"HERDR_CONFIG_PATH": "relative.toml", "HOME": home}, ""},
		{"missing XDG suppresses HOME fallback", map[string]string{"XDG_CONFIG_HOME": xdg, "HOME": home}, ""},
		{"default home", map[string]string{"HOME": home}, fallback},
		{"incomplete", map[string]string{"HERDR_CONFIG_PATH": bad}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := managedHerdrConfig(func(key string) (string, bool) { value, ok := test.env[key]; return value, ok })
			if err != nil || got != test.want {
				t.Fatalf("managed config = %q (%v), want %q", got, err, test.want)
			}
		})
	}
	if resolved, err := os.Readlink(link); err != nil || resolved != target {
		t.Fatalf("linked config changed: %q (%v)", resolved, err)
	}
	for path, want := range map[string]string{target: block, fallback: block, bad: herdrKeyBegin + "\n"} {
		if body, err := os.ReadFile(path); err != nil || string(body) != want {
			t.Fatalf("config %s changed: %q (%v)", path, body, err)
		}
	}
	if _, err := os.Lstat(xdg); !os.IsNotExist(err) {
		t.Fatalf("missing configuration root was created: %v", err)
	}
	entries, err := os.ReadDir(world)
	if err != nil || len(entries) != 4 {
		t.Fatalf("private namespace changed: %v (%v)", entries, err)
	}
}
