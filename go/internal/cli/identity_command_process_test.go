package cli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// Ported from typescript/test/native/identity.test.ts: the public identity
// command matrix through the built executable of each arm, with stored rows
// read and seeded through SQL like the TypeScript better-sqlite3 fixture.

var identityUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// identityDocument requires exit 0, empty stderr and an identity with exactly
// the four public fields, and returns the whole document.
func (w *cliProcessWorld) identityDocument(result ports.Bounded) (doc, identity map[string]any) {
	w.t.Helper()
	if result.ExitCode != 0 || len(result.Stderr) != 0 || json.Unmarshal(result.Stdout, &doc) != nil {
		w.t.Fatalf("exit %d stdout %q stderr %q", result.ExitCode, result.Stdout, result.Stderr)
	}
	identity, _ = doc["identity"].(map[string]any)
	keys := slices.Sorted(func(yield func(string) bool) {
		for key := range identity {
			if !yield(key) {
				return
			}
		}
	})
	id, _ := identity["id"].(string)
	lifetime := identity["lifetime"]
	_, name := identity["name"].(string)
	_, canonical := identity["canonicalName"].(string)
	if !slices.Equal(keys, []string{"canonicalName", "id", "lifetime", "name"}) || !identityUUID.MatchString(strings.ToLower(id)) ||
		(lifetime != "saved" && lifetime != "temporary") || !name || !canonical {
		w.t.Fatalf("identity %v", identity)
	}
	return doc, identity
}

func (w *cliProcessWorld) createdIdentity(name string) map[string]any {
	w.t.Helper()
	_, identity := w.identityDocument(w.run("identity", "create", name, "--json"))
	return identity
}

// requireJSONResult requires exit 0 and a whole document equal to want.
func (w *cliProcessWorld) requireJSONResult(result ports.Bounded, want string) {
	w.t.Helper()
	var got, expected any
	if result.ExitCode != 0 || json.Unmarshal(result.Stdout, &got) != nil {
		w.t.Fatalf("exit %d stdout %q stderr %q", result.ExitCode, result.Stdout, result.Stderr)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		w.t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		w.t.Fatalf("got %s, want %s", result.Stdout, want)
	}
}

func (w *cliProcessWorld) requireJSONOf(want string, args ...string) {
	w.t.Helper()
	w.requireJSONResult(w.run(append(args, "--json")...), want)
}

// errorOf requires the exit status and error code and returns the document.
func (w *cliProcessWorld) errorOf(result ports.Bounded, status int, code string) map[string]any {
	w.t.Helper()
	var doc map[string]any
	_ = json.Unmarshal(result.Stdout, &doc)
	failure, _ := doc["error"].(map[string]any)
	if result.ExitCode != status || failure == nil || failure["code"] != code || failure["message"] == "" {
		w.t.Fatalf("want exit %d and %s, got exit %d stdout %q stderr %q", status, code, result.ExitCode, result.Stdout, result.Stderr)
	}
	return failure
}

func encode(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func (w *cliProcessWorld) mutate(statements ...string) {
	w.t.Helper()
	db, err := sql.Open("sqlite", w.database)
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(w.ctx, "PRAGMA foreign_keys = ON"); err != nil {
		w.t.Fatal(err)
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(w.ctx, statement); err != nil {
			w.t.Fatalf("%s: %v", statement, err)
		}
	}
}

func (w *cliProcessWorld) rows(statement string) []map[string]any {
	w.t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(w.database))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	return storagetest.QueryRows(w.t, w.ctx, db, statement)
}

func seedIdentitySQL(id, name, canonical, lifetime, retired string) string {
	return "INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime, retired_at_ms) VALUES ('" +
		id + "', '" + name + "', '" + canonical + "', '2026-01-01T00:00:00.000Z', '2026-01-02T00:00:00.000Z', '" + lifetime + "', " + retired + ")"
}

func seedDependentsSQL(id, binding, pane, server, suffix string) []string {
	return []string{
		"INSERT INTO role_profiles (identity_id, content, updated_at) VALUES ('" + id + "', 'role-" + suffix + "', '2026-01-03T00:00:00.000Z')",
		"INSERT INTO identity_preambles (identity_id, content, updated_at) VALUES ('" + id + "', 'preamble-" + suffix + "', '2026-01-04T00:00:00.000Z')",
		"INSERT INTO bindings (id, identity_id, transport, pane_id, server_id, socket_path, server_pid, server_start_time, pane_pid, bound_at, last_verified_at) VALUES ('" +
			binding + "', '" + id + "', 'tmux', '" + pane + "', '" + server + "', '/tmp/" + suffix + ".sock', 101, 'start-" + suffix + "', 202, '2026-01-05T00:00:00.000Z', '2026-01-06T00:00:00.000Z')",
	}
}

func (w *cliProcessWorld) dependents(id string) [3][]map[string]any {
	w.t.Helper()
	return [3][]map[string]any{
		w.rows("SELECT identity_id, content, updated_at FROM role_profiles WHERE identity_id = '" + id + "'"),
		w.rows("SELECT identity_id, content, updated_at FROM identity_preambles WHERE identity_id = '" + id + "'"),
		w.rows("SELECT id, identity_id, transport, pane_id, server_id, socket_path, server_pid, server_start_time, pane_pid, bound_at, last_verified_at FROM bindings WHERE identity_id = '" + id + "'"),
	}
}

func (w *cliProcessWorld) identityRow(id string) map[string]any {
	w.t.Helper()
	rows := w.rows("SELECT * FROM identities WHERE id = '" + id + "'")
	if len(rows) != 1 {
		w.t.Fatalf("identity %s rows %v", id, rows)
	}
	return rows[0]
}

func TestIdentityCommandProcessLifecycle(t *testing.T) {
	// Ported: keeps create/show/list exact across restarts and directories.
	t.Run("exact across directories", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const global, local = "{ unrelated malformed global config", "{ unrelated malformed local config"
			writeFixture(t, w.config, global)
			writeFixture(t, w.workspaceFile(w.sandbox), local)
			doc, created := w.identityDocument(w.run("identity", "create", "  Alice  ", "--json"))
			if created["name"] != "Alice" || created["canonicalName"] != "alice" || created["lifetime"] != "saved" ||
				!reflect.DeepEqual(doc, map[string]any{"identity": created, "created": true}) {
				t.Fatalf("created %v", doc)
			}
			nested := filepath.Join(w.sandbox, "nested", "directory")
			if err := os.MkdirAll(nested, 0700); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				dir  string
				args []string
				want map[string]any
			}{
				{nested, []string{"identity", "create", "ALICE"}, map[string]any{"identity": created, "created": false}},
				{nested, []string{"identity", "show", "alice"}, map[string]any{"identity": created}},
				{w.sandbox, []string{"identity", "list"}, map[string]any{"identities": []any{created}}},
			} {
				result, err := w.start(tc.dir, nil, nil, append(tc.args, "--json")...)
				if err != nil {
					t.Fatal(err)
				}
				w.requireJSONResult(result, encode(tc.want))
			}
			if readFixture(t, w.config) != global || readFixture(t, w.workspaceFile(w.sandbox)) != local {
				t.Fatal("identity commands changed the configuration files")
			}
		})
	})
	// Ported: reuses Unicode canonical names and exposes only the public
	// identity fields.
	t.Run("Unicode canonical names", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			doc, first := w.identityDocument(w.run("identity", "create", "Ｇｅｍｉｎｉ", "--json"))
			if first["name"] != "Ｇｅｍｉｎｉ" || first["canonicalName"] != "gemini" || first["lifetime"] != "saved" ||
				!reflect.DeepEqual(doc, map[string]any{"identity": first, "created": true}) {
				t.Fatalf("created %v", doc)
			}
			w.requireJSONOf(encode(map[string]any{"identity": first, "created": false}), "identity", "create", "GEMINI")
			w.identityDocument(w.run("identity", "show", "ＧＥＭＩＮＩ", "--json"))
			w.requireJSONOf(encode(map[string]any{"identity": first}), "identity", "show", "ＧＥＭＩＮＩ")
		})
	})
	// Ported: promotes a temporary row in place while retaining bindings,
	// roles, and preambles.
	t.Run("temporary promotion", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const id = "11111111-1111-4111-8111-111111111111"
			w.requireJSONOf(`{"identities":[]}`, "identity", "list")
			w.mutate(append([]string{seedIdentitySQL(id, "Temporary Name", "temporary name", "temporary", "NULL")},
				seedDependentsSQL(id, "11111111-1111-4111-8111-111111111112", "%12", "11111111-1111-4111-8111-111111111113", "temporary")...)...)
			before, dependents := w.identityRow(id), w.dependents(id)
			promoted := `{"identity":{"id":"` + id + `","name":"Temporary Name","canonicalName":"temporary name","lifetime":"saved"},"created":false}`
			w.requireJSONOf(promoted, "identity", "create", "TEMPORARY NAME")
			after := w.identityRow(id)
			if after["updated_at"] == before["updated_at"] || after["lifetime"] != "saved" {
				t.Fatalf("promoted row %v from %v", after, before)
			}
			for key, value := range before {
				if key != "updated_at" && key != "lifetime" && !reflect.DeepEqual(after[key], value) {
					t.Fatalf("%s changed: %v -> %v", key, value, after[key])
				}
			}
			if !reflect.DeepEqual(w.dependents(id), dependents) {
				t.Fatal("promotion changed dependent rows")
			}
			w.requireJSONOf(promoted, "identity", "create", "temporary name")
			if !reflect.DeepEqual(w.identityRow(id), after) {
				t.Fatal("a repeated create changed the saved row")
			}
		})
	})
	// Ported: omits retired identities and gives a reused name a fresh UUID
	// without dependent rows.
	t.Run("retired name reuse", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const retired = "22222222-2222-4222-8222-222222222222"
			w.requireJSONOf(`{"identities":[]}`, "identity", "list")
			w.mutate(append([]string{seedIdentitySQL(retired, "Reusable", "reusable", "saved", "1700000000000")},
				seedDependentsSQL(retired, "22222222-2222-4222-8222-222222222223", "%13", "22222222-2222-4222-8222-222222222224", "retired")...)...)
			before, dependents := w.identityRow(retired), w.dependents(retired)
			w.requireJSONOf(`{"identities":[]}`, "identity", "list")
			w.errorOf(w.run("identity", "show", "REUSABLE", "--json"), 3, "NAME_NOT_FOUND")
			doc, replacement := w.identityDocument(w.run("identity", "create", "REUSABLE", "--json"))
			if replacement["name"] != "REUSABLE" || replacement["canonicalName"] != "reusable" || replacement["id"] == retired ||
				!reflect.DeepEqual(doc, map[string]any{"identity": replacement, "created": true}) {
				t.Fatalf("replacement %v", doc)
			}
			fresh := w.dependents(replacement["id"].(string))
			if !reflect.DeepEqual(w.identityRow(retired), before) || !reflect.DeepEqual(w.dependents(retired), dependents) ||
				len(fresh[0])+len(fresh[1])+len(fresh[2]) != 0 {
				t.Fatalf("reuse changed the retired rows or gave the replacement dependents %v", fresh)
			}
			w.requireJSONOf(encode(map[string]any{"identities": []any{replacement}}), "identity", "list")
		})
	})
	// Ported: uses canonical SQLite BINARY order for saved and temporary rows.
	t.Run("BINARY order", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			byCanonical := map[string]map[string]any{}
			for _, name := range []string{"Zulu", "Apple", "Ä", "zebra"} {
				identity := w.createdIdentity(name)
				byCanonical[identity["canonicalName"].(string)] = identity
			}
			temporary := map[string]any{"id": "33333333-3333-4333-8333-333333333333", "name": "Temporary Row", "canonicalName": "temporary row", "lifetime": "temporary"}
			w.mutate(seedIdentitySQL("33333333-3333-4333-8333-333333333333", "Temporary Row", "temporary row", "temporary", "NULL"))
			w.requireJSONOf(encode(map[string]any{"identities": []any{byCanonical["apple"], temporary, byCanonical["zebra"], byCanonical["zulu"], byCanonical["ä"]}}), "identity", "list")
		})
	})
	// Ported: does not invoke tmux, read malformed unrelated config, or leak
	// extra fields. forEachOfflineRuntime fails on any tmux call.
	t.Run("no tmux or config reads", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			const global, local = "{ malformed global config", "{ malformed local config"
			writeFixture(t, w.config, global)
			writeFixture(t, w.workspaceFile(w.sandbox), local)
			w.calibrateTripwire()
			doc, identity := w.identityDocument(w.run("identity", "create", "No Tmux", "--json"))
			if len(doc) != 2 || doc["created"] != true {
				t.Fatalf("create document %v", doc)
			}
			id := identity["id"].(string)
			w.mutate(seedDependentsSQL(id, "11111111-1111-4111-8111-111111111112", "%12", "11111111-1111-4111-8111-111111111113", "temporary")...)
			dependents := w.dependents(id)
			w.requireJSONOf(encode(map[string]any{"identity": identity}), "identity", "show", "no tmux")
			w.requireJSONOf(encode(map[string]any{"identities": []any{identity}}), "identity", "list")
			if !reflect.DeepEqual(w.dependents(id), dependents) || readFixture(t, w.config) != global || readFixture(t, w.workspaceFile(w.sandbox)) != local {
				t.Fatal("reads changed rows or configuration files")
			}
		})
	})
	// Ported: honors a sandbox-contained explicit path override across
	// directories.
	t.Run("explicit root", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			override := filepath.Join(w.sandbox, "custom root's files")
			nested := filepath.Join(w.sandbox, "override", "child")
			if err := os.MkdirAll(nested, 0700); err != nil {
				t.Fatal(err)
			}
			env := map[string]string{w.rootKey(): override}
			created, err := w.start(w.sandbox, env, nil, "identity", "create", "Override", "--json")
			if err != nil {
				t.Fatal(err)
			}
			_, identity := w.identityDocument(created)
			if _, err := os.Stat(filepath.Join(override, filepath.Base(w.database))); err != nil {
				t.Fatalf("override database: %v", err)
			}
			w.requireNoDatabase()
			for _, tc := range []struct {
				args []string
				want map[string]any
			}{
				{[]string{"identity", "show", "override"}, map[string]any{"identity": identity}},
				{[]string{"identity", "list"}, map[string]any{"identities": []any{identity}}},
			} {
				result, err := w.start(nested, env, nil, append(tc.args, "--json")...)
				if err != nil {
					t.Fatal(err)
				}
				w.requireJSONResult(result, encode(tc.want))
			}
		})
	})
}

func TestIdentityCommandProcessValidation(t *testing.T) {
	// Ported: keeps semantic validation and missing-name lookup bounded and
	// distinct.
	t.Run("invalid and missing names", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			for _, operation := range []string{"create", "show"} {
				for _, name := range []string{"", " \uFEFF ", "bad\u007f", "%12", "10.3"} {
					w.errorOf(w.run("identity", operation, name, "--json"), 1, "INVALID_NAME")
				}
			}
			w.requireJSONOf(`{"identities":[]}`, "identity", "list")
			missing := w.run("identity", "show", "Missing", "--json")
			if missing.ExitCode != 3 || len(missing.Stderr) != 0 {
				t.Fatalf("%+v", missing)
			}
			w.requireJSONResult(ports.Bounded{Stdout: missing.Stdout}, `{"error":{"code":"NAME_NOT_FOUND","message":"Identity 'Missing' was not found."}}`)
		})
	})
	// Ported: bounds a new name at 64 characters while a name an identity
	// already holds still resolves.
	t.Run("64 character bound", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			sixtyFour, sixtyFive := strings.Repeat("n", 64), strings.Repeat("n", 65)
			created := w.createdIdentity(sixtyFour)
			if created["name"] != sixtyFour {
				t.Fatalf("%v", created)
			}
			if message, _ := w.errorOf(w.run("identity", "create", sixtyFive, "--json"), 1, "INVALID_NAME")["message"].(string); !strings.Contains(message, "64") {
				t.Fatalf("message %q", message)
			}
			w.mutate("UPDATE identities SET name = '" + sixtyFive + "', canonical_name = '" + sixtyFive + "' WHERE id = '" + created["id"].(string) + "'")
			held := map[string]any{"id": created["id"], "name": sixtyFive, "canonicalName": sixtyFive, "lifetime": "saved"}
			w.requireJSONOf(encode(map[string]any{"identity": held}), "identity", "show", sixtyFive)
			w.requireJSONOf(encode(map[string]any{"identities": []any{held}}), "identity", "list")
			w.errorOf(w.run("identity", "show", strings.Repeat("m", 65), "--json"), 1, "INVALID_NAME")
		})
	})
	// Ported: rejects grammar errors before opening storage.
	t.Run("grammar before storage", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			result := w.run("identity", "create", "Alice", "extra", "--json")
			w.errorOf(result, 1, "USAGE_ERROR")
			if len(result.Stderr) != 0 {
				t.Fatalf("stderr %q", result.Stderr)
			}
			w.requireNoDatabase()
		})
	})
	// Ported: the corrupt-storage half of "maps corrupt and blocked storage
	// to a bounded generic error". The blocked half stays in TypeScript: the
	// clitest guard refuses a root that is a file.
	t.Run("corrupt storage", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			writeFixture(t, w.database, "not a sqlite database")
			failure := w.errorOf(w.run("identity", "list", "--json"), 1, "IDENTITY_ERROR")
			if failure["message"] != "Could not complete the identity operation. The store's file is damaged." || readFixture(t, w.database) != "not a sqlite database" {
				t.Fatalf("%v", failure)
			}
		})
	})
	// Ported: rejects an unsupported future migration without mutating
	// history or rows.
	t.Run("future migration", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.requireJSONOf(`{"identities":[]}`, "identity", "list")
			created := w.createdIdentity("History Fixture")
			history := w.rows("SELECT version, name, applied_at FROM _migrations ORDER BY version")
			identities := w.rows("SELECT * FROM identities ORDER BY id")
			next := history[len(history)-1]["version"].(int64) + 1
			w.mutate("INSERT INTO _migrations (version, name, applied_at) VALUES (" + encode(next) + ", 'unsupported future migration', '2026-01-07T00:00:00.000Z')")
			failure := w.errorOf(w.run("identity", "show", created["canonicalName"].(string), "--json"), 1, "IDENTITY_ERROR")
			want := fmt.Sprintf("A newer %[1]s has updated %[2]s to store version %[3]d; this one reads up to %[4]d. Run %[1]s upgrade to use it.",
				flavor.Binary, flavor.DatabaseName, next, next-1)
			if failure["message"] != want {
				t.Fatalf("%v, want %q", failure, want)
			}
			history = append(history, map[string]any{"version": next, "name": "unsupported future migration", "applied_at": "2026-01-07T00:00:00.000Z"})
			if got := w.rows("SELECT version, name, applied_at FROM _migrations ORDER BY version"); !reflect.DeepEqual(got, history) {
				t.Fatalf("history %v, want %v", got, history)
			}
			if got := w.rows("SELECT * FROM identities ORDER BY id"); !reflect.DeepEqual(got, identities) {
				t.Fatalf("identities %v, want %v", got, identities)
			}
		})
	})
}

func TestIdentityCommandProcessHumanOutput(t *testing.T) {
	// Ported: keeps human output explicit for empty, create, show, and list
	// cases.
	t.Run("explicit human output", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.requireText("No identities found.\nhint: "+w.binary+" name <name>\n", "identity", "list")
			human := w.run("identity", "create", "Human")
			if human.ExitCode != 0 || !strings.Contains(string(human.Stdout), "Created saved identity 'Human'") ||
				string(human.Stderr) != "hint: receive work for this saved identity with "+w.binary+" x listen --identity=Human\n" {
				t.Fatalf("create: %+v stdout %q stderr %q", human, human.Stdout, human.Stderr)
			}
			repeated := w.run("identity", "create", "human")
			if repeated.ExitCode != 0 || !strings.Contains(string(repeated.Stdout), "Saved identity 'Human' already exists") || len(repeated.Stderr) != 0 {
				t.Fatalf("repeat: stdout %q stderr %q", repeated.Stdout, repeated.Stderr)
			}
			_, shown := w.identityDocument(w.run("identity", "show", "human", "--json"))
			id := shown["id"].(string)
			w.requireText("Human\n  lifetime   saved\n  canonical  human\n  id         "+id+"\n", "identity", "show", "human")
			missing := w.run("identity", "show", "missing")
			if missing.ExitCode != 3 || len(missing.Stdout) != 0 || string(missing.Stderr) != "error: Identity 'missing' was not found\n" {
				t.Fatalf("missing: %+v stdout %q stderr %q", missing, missing.Stdout, missing.Stderr)
			}
			w.requireText("SAVED 1\n  Human  "+id[:8]+"\n", "identity", "list")
		})
	})
	// Ported: aligns Unicode and variable-length names in the human identity
	// table.
	t.Run("Unicode alignment", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			names := []string{"A", "ＡＢ", "Longest identity name", "é"}
			ids := map[string]string{}
			var listed []any
			for index, name := range names {
				identity := w.createdIdentity(name)
				ids[name] = identity["id"].(string)
				listed = append(listed, map[string]any{"id": ids[name], "name": name,
					"canonicalName": []string{"a", "ab", "longest identity name", "é"}[index], "lifetime": "saved"})
			}
			w.requireText("SAVED 4\n"+
				"  A                      "+ids["A"][:8]+"\n"+
				"  ＡＢ                   "+ids["ＡＢ"][:8]+"\n"+
				"  Longest identity name  "+ids["Longest identity name"][:8]+"\n"+
				"  é                      "+ids["é"][:8]+"\n", "identity", "list")
			w.requireJSONOf(encode(map[string]any{"identities": listed}), "identity", "list")
		})
	})
}

func TestIdentityCommandProcessMetadata(t *testing.T) {
	// Ported: sets, searches, lists, gets, removes, and retires exact
	// identity metadata.
	t.Run("metadata lifecycle", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			alice, bob := w.createdIdentity("Alice"), w.createdIdentity("Bob")
			id := alice["id"].(string)
			set := []string{"identity", "meta", "set", "--identity", "alice", "project", "tmt=alpha"}
			w.requireJSONOf(`{"identityId":"`+id+`","key":"project","value":"tmt=alpha","changed":true}`, set...)
			w.requireJSONOf(`{"identityId":"`+id+`","key":"project","value":"tmt=alpha","changed":false}`, set...)
			for _, pair := range [][2]string{{"department", "engineering"}, {"capability.review", "true"}} {
				if result := w.run("identity", "meta", "set", "--identity", "alice", pair[0], pair[1]); result.ExitCode != 0 {
					t.Fatalf("%+v", result)
				}
			}
			if result := w.run("identity", "meta", "set", "--identity", "bob", "project", "other"); result.ExitCode != 0 {
				t.Fatalf("%+v", result)
			}
			w.requireText("tmt=alpha\n", "identity", "meta", "get", "--identity", "alice", "project")
			w.requireJSONOf(`{"identityId":"`+id+`","metadata":{"capability.review":"true","department":"engineering","project":"tmt=alpha"}}`,
				"identity", "meta", "list", "--identity", "alice")
			w.requireJSONOf(encode(map[string]any{"identities": []any{alice}}),
				"identity", "list", "--where", "project=tmt=alpha", "--where", "department=engineering", "--has", "capability.review")
			w.requireJSONOf(`{"identities":[]}`, "identity", "list", "--has", "missing")
			rm := []string{"identity", "meta", "rm", "--identity", "alice", "project"}
			w.requireJSONOf(`{"identityId":"`+id+`","key":"project","removed":true}`, rm...)
			w.requireJSONOf(`{"identityId":"`+id+`","key":"project","removed":false}`, rm...)
			missing := w.run("identity", "meta", "get", "--identity", "alice", "project", "--json")
			if failure := w.errorOf(missing, missing.ExitCode, "METADATA_KEY_NOT_FOUND"); failure["message"] != "The metadata key was not found." {
				t.Fatalf("%v", failure)
			}
			if result := w.run("rm", "Alice", "--force", "--json"); result.ExitCode != 0 {
				t.Fatalf("rm: %+v %q", result, result.Stdout)
			}
			if rows := w.rows("SELECT COUNT(*) AS count FROM identity_metadata WHERE identity_id = '" + id + "'"); rows[0]["count"] != int64(0) {
				t.Fatalf("metadata rows %v", rows)
			}
			w.requireJSONOf(`{"identities":[]}`, "identity", "list", "--has", "department")
			w.requireJSONOf(encode(map[string]any{"identities": []any{bob}}), "identity", "list")
		})
	})
	// Ported: atomically applies previewed metadata through CLI and API, with
	// conflict exit 5.
	t.Run("atomic apply", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			alice := w.createdIdentity("Alice")
			id := alice["id"].(string)
			apply := func(changes string, selector string) (ports.Bounded, error) {
				return w.start(w.sandbox, nil, []byte(changes), "identity", "meta", "apply", "--identity", selector, "--json")
			}
			api := func(changes string, selector string) (ports.Bounded, error) {
				return w.start(w.sandbox, nil, []byte(`{"version":1,"operation":"identity.meta.apply","input":{"identityId":`+encode(selector)+`,"changes":`+changes+`}}`), "api")
			}
			must := func(result ports.Bounded, err error) ports.Bounded {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			durable := func() []map[string]any {
				return w.rows("SELECT key, value FROM identity_metadata WHERE identity_id = '" + id + "' ORDER BY key")
			}
			w.requireJSONResult(must(apply(`[{"key":"pending","expect":"absent","then":{"set":"review"}},{"key":"state","expect":"any","then":{"set":"blocked"}}]`, id)),
				`{"identityId":"`+id+`","changed":true}`)
			before := durable()
			for _, mutate := range []func(string, string) (ports.Bounded, error){apply, api} {
				conflict := must(mutate(`[{"key":"pending","expect":{"value":"review"},"then":"remove"},{"key":"state","expect":{"value":"working"},"then":{"set":"done"}},{"key":"missing","expect":{"value":"old"},"then":{"set":"new"}}]`, id))
				if conflict.ExitCode != 5 {
					t.Fatalf("conflict %+v %q", conflict, conflict.Stdout)
				}
				w.requireJSONResult(ports.Bounded{Stdout: conflict.Stdout},
					`{"error":{"code":"METADATA_CONFLICT","message":"Metadata expectations did not match current values; no changes were applied.","current":{"missing":null,"state":"blocked"}}}`)
				if !reflect.DeepEqual(durable(), before) {
					t.Fatal("a conflict changed metadata")
				}
			}
			w.requireJSONResult(must(api(`[{"key":"pending","expect":{"value":"review"},"then":"remove"},{"key":"state","expect":{"value":"blocked"},"then":{"set":"working"}},{"key":"missing","expect":"absent","then":"remove"}]`, id)),
				`{"identityId":"`+id+`","changed":true}`)
			if got := durable(); !reflect.DeepEqual(got, []map[string]any{{"key": "state", "value": "working"}}) {
				t.Fatalf("metadata %v", got)
			}
			w.requireJSONResult(must(apply(`[{"key":"state","expect":"any","then":{"set":"working"}},{"key":"missing","expect":"any","then":"remove"}]`, "Alice")),
				`{"identityId":"`+id+`","changed":false}`)
			var wait sync.WaitGroup
			results := make([]ports.Bounded, 2)
			errs := make([]error, 2)
			for i, next := range []string{"first", "second"} {
				wait.Add(1)
				go func() {
					defer wait.Done()
					results[i], errs[i] = apply(`[{"key":"state","expect":{"value":"working"},"then":{"set":"`+next+`"}},{"key":"owner","expect":"absent","then":{"set":"`+next+`"}}]`, id)
				}()
			}
			wait.Wait()
			statuses := []int{must(results[0], errs[0]).ExitCode, must(results[1], errs[1]).ExitCode}
			slices.Sort(statuses)
			rows := durable()
			if !slices.Equal(statuses, []int{0, 5}) || len(rows) != 2 || rows[0]["key"] != "owner" || rows[1]["key"] != "state" ||
				rows[0]["value"] != rows[1]["value"] || (rows[0]["value"] != "first" && rows[0]["value"] != "second") {
				t.Fatalf("racing applies: statuses %v rows %v", statuses, rows)
			}
			for _, result := range results {
				if result.ExitCode == 5 {
					current := w.errorOf(result, 5, "METADATA_CONFLICT")["current"]
					if !reflect.DeepEqual(current, map[string]any{"owner": rows[0]["value"], "state": rows[0]["value"]}) {
						t.Fatalf("conflict current %v", current)
					}
				}
			}
			w.errorOf(must(apply(`[{"key":"state","expect":"any","then":{"set":"must not commit"}},{"key":"other","expect":"any","then":{"set":"line\nfeed"}}]`, id)), 1, "IDENTITY_METADATA_INVALID")
			if !reflect.DeepEqual(durable(), rows) {
				t.Fatal("an invalid apply committed")
			}
			w.mutate("UPDATE identities SET retired_at_ms = 1 WHERE id = '" + id + "'")
			replacement := w.createdIdentity(id)
			for _, mutate := range []func(string, string) (ports.Bounded, error){apply, api} {
				refused := must(mutate(`[{"key":"state","expect":"any","then":{"set":"wrong identity"}}]`, id))
				var doc struct{ Error struct{ Code string } }
				if refused.ExitCode == 0 || json.Unmarshal(refused.Stdout, &doc) != nil || doc.Error.Code != "NAME_NOT_FOUND" {
					t.Fatalf("retired target: %+v %q", refused, refused.Stdout)
				}
			}
			w.requireJSONOf(`{"identityId":"`+replacement["id"].(string)+`","metadata":{}}`, "identity", "meta", "list", "--identity", replacement["id"].(string))
		})
	})
	// Ported: rejects invalid metadata and requires an explicit or verified
	// caller identity. Both arms probe tmux for the caller before refusing.
	t.Run("invalid metadata", func(t *testing.T) {
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			if failure := w.errorOf(w.run("identity", "meta", "list", "--json"), 1, "IDENTITY_REQUIRED"); failure["message"] != "An identity is required; use --identity or run from a verified bound pane." {
				t.Fatalf("%v", failure)
			}
			w.requireNoDatabase()
			alice := w.createdIdentity("Alice")
			if result := w.run("identity", "meta", "set", "--identity", "alice", "preserved", "original", "--json"); result.ExitCode != 0 {
				t.Fatalf("%+v", result)
			}
			for _, pair := range [][2]string{{"Upper", "value"}, {"preserved", "line\nfeed"}, {"preserved", ""}, {"preserved", strings.Repeat("é", 512) + "a"}} {
				w.errorOf(w.run("identity", "meta", "set", "--identity", "alice", pair[0], pair[1], "--json"), 1, "IDENTITY_METADATA_INVALID")
				w.requireJSONOf(`{"identityId":"`+alice["id"].(string)+`","key":"preserved","value":"original"}`, "identity", "meta", "get", "--identity", "alice", "preserved")
			}
			if message, _ := w.errorOf(w.run("identity", "list", "--where", "project", "--json"), 1, "USAGE_ERROR")["message"].(string); !strings.Contains(message, "KEY=VALUE") {
				t.Fatalf("message %q", message)
			}
		})
	})
}

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func readFixture(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
