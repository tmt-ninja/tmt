package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// The same process errors must distinguish an unwritable root from a broken
// database. Only the former can recover by restoring directory permissions.
func TestStorageDenialAcrossCommands(t *testing.T) {
	t.Parallel()
	forEachAPIRuntime(t, func(t *testing.T, seed *apiWorld) {
		id := seed.identity("Ada")
		seed.requireOK(seed.runCli(nil, "room", "create", "Review", "--json"), "create room")
		seed.requireOK(seed.runCli(nil, "room", "join", "Review", "--identity", "Ada", "--json"), "join room")
		notes := seed.jsonCLI("notes", "path", "--identity", "Ada")
		path, _ := notes["path"].(string)
		rel, err := filepath.Rel(seed.root, path)
		if err != nil || !filepath.IsLocal(rel) {
			t.Fatalf("notebook outside fixture: %v", notes)
		}
		read := func(t *testing.T, path string) []byte {
			t.Helper()
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		mode := func(t *testing.T, path string) os.FileMode {
			t.Helper()
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			return info.Mode()
		}
		database, original := read(t, seed.database), mode(t, seed.database)
		const content = "Retain exact notebook bytes.\r\n"
		// Each recovery starts with a private copy of the closed database.
		fresh := func(t *testing.T) *apiWorld {
			t.Helper()
			w := *seed
			w.t, w.root, w.env = t, t.TempDir(), maps.Clone(seed.env)
			w.database = filepath.Join(w.root, w.rt.database)
			w.env[w.rt.homeKey] = w.root
			return &w
		}
		denied := func(t *testing.T, w *apiWorld, check func()) {
			t.Helper()
			if err := os.WriteFile(w.database, database, original.Perm()); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(w.root, 0500); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := os.Chmod(w.root, 0700); err != nil {
					t.Fatal(err)
				}
			}()
			check()
		}
		type command struct {
			name, code, stdin string
			args              []string
		}
		commands := []command{
			{"list", "IDENTITY_ERROR", "", []string{"ls", "--json"}},
			{"create", "IDENTITY_ERROR", "", []string{"identity", "create", "Ada", "--json"}},
			{"status", "IDENTITY_ERROR", "", []string{"identity", "status", "show", "--identity", "Ada", "--json"}},
			{"exchange", "X_ERROR", "", []string{"x", "--identity", "Ada", "--json"}},
			{"listen", "X_ERROR", "", []string{"x", "listen", "--identity", "Ada", "--timeout", "1ms", "--debounce", "1ms", "--json"}},
			{"role", "ROLE_ERROR", "", []string{"role", "show", "--identity", "Ada", "--json"}},
			{"preamble", "PREAMBLE_ERROR", "", []string{"preamble", "show", "--json"}},
			{"path", "NOTES_IO_ERROR", "", []string{"notes", "path", "--identity", "Ada", "--json"}},
			{"rooms", "STORAGE_UNAVAILABLE", "", []string{"room", "ls", "--json"}},
			{"send", "STORAGE_UNAVAILABLE", "", []string{"room", "send", "Review", "never queued", "--identity", "Ada", "--json"}},
			{"cursor", "API_UNAVAILABLE", `{"version":1,"operation":"changes.cursor","input":{}}`, []string{"api"}},
			{"notebook", "NOTEBOOK_UNAVAILABLE", fmt.Sprintf(`{"version":1,"operation":"notes.read","input":{"identityId":%q}}`, id), []string{"api"}},
		}
		failure := func(t *testing.T, res ports.Bounded, code, root string) {
			t.Helper()
			var body map[string]json.RawMessage
			var detail struct{ Code, Message string }
			if res.ExitCode != 1 || len(res.Stderr) != 0 || res.Truncated || json.Unmarshal(res.Stdout, &body) != nil ||
				json.Unmarshal(body["error"], &detail) != nil || detail.Code != code || detail.Message == "" {
				t.Fatalf("want %s, got exit %d stdout %q stderr %q", code, res.ExitCode, res.Stdout, res.Stderr)
			}
			if code == "STORAGE_NOT_WRITABLE" && (len(body) != 1 || !strings.Contains(detail.Message, root) || !strings.Contains(detail.Message, "sandbox")) {
				t.Fatalf("denial: %s", res.Stdout)
			}
		}
		for _, cmd := range commands {
			t.Run(cmd.name, func(t *testing.T) {
				w := fresh(t)
				file := filepath.Join(w.root, rel)
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
				denied(t, w, func() {
					failure(t, w.runCli([]byte(cmd.stdin), cmd.args...), "STORAGE_NOT_WRITABLE", w.root)
					if mode(t, w.root).Perm() != 0500 || mode(t, w.database) != original ||
						!bytes.Equal(read(t, w.database), database) || string(read(t, file)) != content {
						t.Fatal("denial changed mode, database or notebook")
					}
				})
				w.requireOK(w.runCli([]byte(cmd.stdin), cmd.args...), "retry after permission restore")
			})
		}
		for _, op := range []string{"capabilities", "storage.root"} {
			t.Run(op, func(t *testing.T) {
				w := fresh(t)
				denied(t, w, func() {
					if r := w.api(op, map[string]any{}); r.status != 0 {
						t.Fatalf("discovery: %s", r.stdout)
					}
				})
			})
		}
		t.Run("forget", func(t *testing.T) {
			w := fresh(t)
			denied(t, w, func() {
				res := w.runCli(nil, "resume", "--forget", "Ada")
				if res.ExitCode != 1 || len(res.Stdout) != 0 || !bytes.Contains(res.Stderr, []byte(w.root)) ||
					!bytes.Contains(res.Stderr, []byte("No remembered session was changed")) || !bytes.Equal(read(t, w.database), database) {
					t.Fatalf("denied forget: %+v", res)
				}
			})
			w.requireOK(w.runCli(nil, "resume", "--forget", "Ada"), "forget after permission restore")
		})
		for _, kind := range []string{"corrupt", "directory"} {
			t.Run(kind, func(t *testing.T) {
				w := fresh(t)
				const corrupt = "not a SQLite database"
				if kind == "directory" {
					if err := os.Mkdir(w.database, 0700); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(w.database, []byte(corrupt), 0600); err != nil {
					t.Fatal(err)
				}
				for _, cmd := range commands {
					stdin := strings.ReplaceAll(cmd.stdin, id, "00000000-0000-4000-8000-000000000001")
					failure(t, w.runCli([]byte(stdin), cmd.args...), cmd.code, "")
				}
				if kind == "directory" && !mode(t, w.database).IsDir() || kind == "corrupt" && string(read(t, w.database)) != corrupt {
					t.Fatal("damaged database was replaced")
				}
			})
		}
	})
}
