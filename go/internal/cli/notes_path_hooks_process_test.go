package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ported: reminds only saved <provider> sessions after admitted compaction
// and obeys the global toggle.
func TestNotesPathHooksProcessCompactionReminder(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"claude", "codex"} {
		for _, saved := range []bool{true, false} {
			name := provider + map[bool]string{true: "-saved", false: "-temporary"}[saved]
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
					scenario := w.providerScenario()
					scenario.owner().jsonCommand("name", "Fixture Owner", "-s")
					const session = "55555555-5555-4555-8555-555555555555"
					hook := func(source string) map[string]any {
						return map[string]any{"args": []string{"__hook", provider},
							"input": map[string]any{"hook_event_name": "SessionStart", "session_id": session, "source": source}}
					}
					bind := []string{"name", "Notes Reader", "--json"}
					if saved {
						bind = []string{"name", "Notes Reader", "-s", "--json"}
					}
					results := scenario.run(provider, filepath.Join(w.sandbox, "notes home"), []map[string]any{
						{"args": bind}, hook("startup"), hook("compact"),
						{"args": []string{"config", "set", "notes.compactionReminder", "false", "--global", "--json"}},
						hook("compact"),
						{"args": []string{"config", "set", "notes.compactionReminder", "true", "--global", "--json"}},
						{"args": []string{"notes", "path", "--json"}},
						hook("compact"),
						// A later startup must not reuse the previously recorded Compacted transition.
						hook("startup"),
					}, nil)
					if len(results) != 9 {
						t.Fatalf("%d results: %+v", len(results), results)
					}
					identity := jsonObject(t, results[0].Stdout)
					if identity["lifetime"] != map[bool]string{true: "saved", false: "temporary"}[saved] {
						t.Fatalf("identity %v", identity)
					}
					context := func(index int) string {
						t.Helper()
						result := results[index]
						if result.Code == nil || *result.Code != 0 || result.Stderr != "" {
							t.Fatalf("step %d: %+v", index, result)
						}
						text := hookContext(t, result.Stdout)
						if len(text) > 4096 {
							t.Fatalf("step %d context is %d bytes", index, len(text))
						}
						return text
					}
					const compacted = "Context was compacted."
					for _, index := range []int{1, 4, 8} {
						if strings.Contains(context(index), compacted) {
							t.Fatalf("step %d reminded: %q", index, context(index))
						}
					}
					const rest = ". Refresh open work, decisions and rules; remove finished items and move history to issues. Keep notes near 8,000 bytes."
					if !saved {
						if strings.Contains(context(2), compacted) || strings.Contains(context(7), compacted) {
							t.Fatalf("temporary identity reminded: %q / %q", context(2), context(7))
						}
						if *results[6].Code != 1 || field(jsonObject(t, results[6].Stdout), "error.code") != "NOTES_SAVED_IDENTITY_REQUIRED" {
							t.Fatalf("notes path %+v", results[6])
						}
						if _, err := os.Stat(filepath.Join(w.root, "notes")); !os.IsNotExist(err) {
							t.Fatalf("notes directory: %v", err)
						}
						return
					}
					id := identity["id"].(string)
					if want := compacted + " Re-read your notes using " + filepath.Base(w.executable) + " notes path --identity '" + id + "'" + rest; !strings.Contains(context(2), want) {
						t.Fatalf("first reminder %q, want %q", context(2), want)
					}
					notebook := jsonObject(t, results[6].Stdout)
					requireSubset(t, notebook, map[string]any{"identityId": id, "created": true})
					path, _ := notebook["path"].(string)
					quoted, _ := json.Marshal(path)
					if want := compacted + " Re-read your notes at " + string(quoted) + rest; !strings.Contains(context(7), want) {
						t.Fatalf("second reminder %q, want %q", context(7), want)
					}
					if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
						t.Fatalf("notebook %q: %v %q", path, err, data)
					}
				})
			})
		}
	}
}
