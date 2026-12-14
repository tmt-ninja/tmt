package cli

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
)

func TestHumanProfileProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		w.createIdentity("Alice")
		human := func(want string, args ...string) {
			t.Helper()
			got := w.run(args...)
			if got.ExitCode != 0 || string(got.Stdout) != want || len(got.Stderr) != 0 {
				t.Fatalf("%q: exit %d stdout %q stderr %q", args, got.ExitCode, got.Stdout, got.Stderr)
			}
		}
		human("✓ Set role profile for 'Alice'\n", "role", "set", "Review code", "--identity", "Alice")
		human("Identity 'Alice'\nReview code\n", "role", "show", "--identity", "Alice")
		human("✓ Cleared role profile for 'Alice'\n", "role", "clear", "--identity", "Alice")
		shown := w.jsonCommand("role", "show", "--identity", "Alice")
		identity := shown["identity"].(map[string]any)
		if role, ok := shown["role"]; !ok || role != nil || identity["name"] != "Alice" || identity["lifetime"] != "saved" {
			t.Fatalf("cleared role %v", shown)
		}
		human("✓ Set preamble for Alice\n", "preamble", "set", "Alice", "Be helpful")
		human("Preamble for Alice:\nBe helpful\n", "preamble", "show", "Alice")
		requireJSONEqual(t, "shown", w.jsonCommand("preamble", "show", "Alice"), map[string]any{"agent": "Alice", "preamble": "Be helpful"})
		human("✓ Cleared preamble for Alice\n", "preamble", "clear", "Alice")
		requireJSONEqual(t, "cleared", w.jsonCommand("preamble", "show", "Alice"), map[string]any{"agent": "Alice", "preamble": nil})
		original := w.jsonCommand("role", "set", "Review code", "--identity", "Alice")
		missing := w.run("role", "set", "--file", filepath.Join(w.sandbox, "missing-role.txt"), "--identity", "Alice")
		if missing.ExitCode != 1 || len(missing.Stdout) != 0 || string(missing.Stderr) != "error: Could not read a regular role file\n" {
			t.Fatalf("missing role: %q %q", missing.Stdout, missing.Stderr)
		}
		requireJSONEqual(t, "preserved role", w.jsonCommand("role", "show", "--identity", "Alice"), original)
	})
}

func TestMultibyteRoleProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		created := w.jsonCommand("identity", "create", "LargeRole")
		// Multibyte content checks the byte boundary of the JSON transport.
		content := "role-content-日本語-🚀-" + strings.Repeat("x", 48*1024)
		file := filepath.Join(w.sandbox, "large-role.txt")
		publishFixtureFile(t, file, []byte(content))
		w.jsonCommand("role", "set", "--file", file, "--identity", "LargeRole")
		got := w.run("role", "show", "--identity", "LargeRole", "--json")
		if got.ExitCode != 0 || len(got.Stderr) != 0 || len(got.Stdout) <= 32*1024 || got.Truncated {
			t.Fatalf("large role: exit %d, %d bytes, stderr %q", got.ExitCode, len(got.Stdout), got.Stderr)
		}
		doc := jsonValue(t, got.Stdout).(map[string]any)
		updated := doc["role"].(map[string]any)["updatedAt"].(string)
		requireJSONEqual(t, "large role", doc, map[string]any{"identity": created["identity"], "role": map[string]any{"content": content, "updatedAt": updated}})
	})
}

func TestFutureRoleSchemaProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.createIdentity("Preserved")
		db, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(w.ctx, "INSERT INTO _migrations VALUES (?, 'future migration', '2026-01-01T00:00:00.000Z')", storage.SchemaVersion+1)
		if closeErr := db.Close(); err != nil || closeErr != nil {
			t.Fatalf("future migration: %v, close %v", err, closeErr)
		}
		const history = "SELECT * FROM _migrations ORDER BY version"
		const identities = "SELECT * FROM identities ORDER BY id"
		before, owners := w.storedRows(history), w.storedRows(identities)
		w.preflightError(1, "ROLE_ERROR", "role", "show", "--identity", "Preserved")
		requireJSONEqual(t, "history", w.storedRows(history), before)
		requireJSONEqual(t, "identities", w.storedRows(identities), owners)
	})
}

func TestOfflineProfileProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		w.createIdentity("Alice")
		w.createIdentity("Bob")
		for _, file := range []string{w.config, filepath.Join(w.sandbox, w.binary+".json")} {
			publishFixtureFile(t, file, []byte("{ invalid"))
		}
		set := w.jsonCommand("role", "--identity", "aLiCe", "set", "\ufeff  role\r\nline\r\tend  ")
		identity := set["identity"].(map[string]any)
		role := set["role"].(map[string]any)
		if _, ok := role["updatedAt"].(string); !ok || identity["name"] != "Alice" || identity["canonicalName"] != "alice" || identity["lifetime"] != "saved" || role["content"] != "  role\nline\n\tend  " {
			t.Fatalf("normalized role %v", set)
		}
		requireJSONEqual(t, "round trip", w.jsonCommand("role", "show", "--identity", "Alice"), set)
		check := func(want map[string]any, args ...string) {
			t.Helper()
			requireJSONEqual(t, "preamble", w.jsonCommand(append([]string{"preamble"}, args...)...), want)
		}
		check(map[string]any{"agent": "Bob", "preamble": "first second", "status": "set"}, "set", "Bob", "first", "second")
		check(map[string]any{"agent": "Bob", "preamble": "beta", "status": "set"}, "set", "Bob", "beta")
		check(map[string]any{"agent": "Alice", "preamble": "prefix\n", "status": "set"}, "set", "Alice", "\ufeffprefix\r\n")
		check(map[string]any{"preambles": []any{map[string]any{"agent": "Alice", "preamble": "prefix\n"}, map[string]any{"agent": "Bob", "preamble": "beta"}}})
		for _, args := range [][]string{{"show", "--identity", "Bob"}, {"clear", "--identity", "Alice"}, {"clear", "--identity", "Alice"}} {
			if role, ok := w.jsonCommand(append([]string{"role"}, args...)...)["role"]; !ok || role != nil {
				t.Fatalf("%q: role %v, present %t", args, role, ok)
			}
		}
		check(map[string]any{"agent": "Alice", "preamble": "prefix\n"}, "show", "Alice")
		for _, status := range []string{"cleared", "not_set"} {
			check(map[string]any{"agent": "Alice", "status": status}, "clear", "Alice")
		}
		check(map[string]any{"agent": "Alice", "preamble": nil}, "show", "Alice")
	})
}

func TestInvalidProfileProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		w.createIdentity("Alice")
		initial := w.jsonCommand("role", "set", "preserved", "--identity", "Alice")
		w.preflightError(3, "NAME_NOT_FOUND", "role", "show", "--identity", "bad\nname")
		w.preflightError(3, "NAME_NOT_FOUND", "preamble", "show", "%14")
		for _, input := range []struct{ content, suffix string }{{" \ufeff\r\n", "INVALID"}, {"bad\a", "INVALID"}, {strings.Repeat("x", 65537), "TOO_LARGE"}} {
			w.preflightError(1, "ROLE_INPUT_"+input.suffix, "role", "set", input.content, "--identity", "Alice")
			w.preflightError(1, "PREAMBLE_INPUT_"+input.suffix, "preamble", "set", "Alice", input.content)
		}
		requireJSONEqual(t, "unchanged role", w.jsonCommand("role", "show", "--identity", "Alice"), initial)
		requireJSONEqual(t, "no extra owners", w.storedRows("SELECT name FROM identities"), []map[string]any{{"name": "Alice"}})
	})
}

func TestBoundedRoleFileProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.calibrateTripwire()
		w.createIdentity("Alice")
		file := filepath.Join(w.sandbox, "role.txt")
		text := strings.Repeat("é", 32768)
		publishFixtureFile(t, file, []byte(text))
		original := w.jsonCommand("role", "set", "--file", file, "--identity", "Alice")
		if original["role"].(map[string]any)["content"] != text {
			t.Fatal("truncated maximum-size role")
		}
		fifo := filepath.Join(w.sandbox, "role.fifo")
		maker := *w
		maker.executable = "/usr/bin/mkfifo"
		if got := maker.run(fifo); got.ExitCode != 0 {
			t.Fatalf("mkfifo: %q", got.Stderr)
		}
		for _, input := range []struct{ source, content, code string }{
			{file, "\xff", "ROLE_INPUT_INVALID"}, {file, strings.Repeat("x", 65537), "ROLE_INPUT_TOO_LARGE"},
			{w.sandbox, "", "ROLE_FILE_ERROR"}, {fifo, "", "ROLE_FILE_ERROR"}, {filepath.Join(w.sandbox, "missing"), "", "ROLE_FILE_ERROR"},
		} {
			if input.content != "" {
				publishFixtureFile(t, input.source, []byte(input.content))
			}
			bounded := *w
			ctx, cancel := context.WithTimeout(w.ctx, 2*time.Second)
			bounded.ctx = ctx
			bounded.preflightError(1, input.code, "role", "set", "--file", input.source, "--identity", "Alice")
			cancel()
			requireJSONEqual(t, "after file rejection", w.jsonCommand("role", "show", "--identity", "Alice"), original)
		}
	})
}

func TestVerifiedRoleFileProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, _ := w.paneCaller()
		caller.jsonCommand("name", "Writer")
		const raw = "\ufeff# Profile\r\n\tIndented text  \rFinal line\r\n"
		const normalized = "# Profile\n\tIndented text  \nFinal line\n"
		inline := caller.jsonCommand("role", "set", raw, "--identity", "Writer")
		publishFixtureFile(t, filepath.Join(w.sandbox, "profile.md"), []byte(raw))
		file := w.jsonCommand("role", "--identity=Writer", "set", "--file=profile.md")
		for _, doc := range []map[string]any{inline, file} {
			if doc["role"].(map[string]any)["content"] != normalized {
				t.Fatalf("role %v", doc)
			}
		}
		requireJSONEqual(t, "role owner", file["identity"], inline["identity"])
		w.requireOutput([]string{"role", "show", "--identity", "Writer"}, normalized)
		const query = "SELECT identity_id, content, updated_at FROM role_profiles ORDER BY identity_id"
		before := w.storedRows(query)
		for _, input := range []struct{ name, data, code string }{
			{"malformed", "\xc3(", "ROLE_INPUT_INVALID"}, {"binary", "a\x00b", "ROLE_INPUT_INVALID"}, {"empty", " \r\n\t", "ROLE_INPUT_INVALID"},
			{"large", strings.Repeat("a", 65537), "ROLE_INPUT_TOO_LARGE"}, {"", "", "ROLE_FILE_ERROR"}, {"missing", "", "ROLE_FILE_ERROR"},
		} {
			path := filepath.Join(w.sandbox, input.name)
			if input.data != "" {
				publishFixtureFile(t, path, []byte(input.data))
			}
			caller.preflightError(1, input.code, "role", "set", "--file", path, "--identity", "Writer")
			requireJSONEqual(t, "profiles after "+input.name, w.storedRows(query), before)
		}
	})
}

func TestConcurrentRoleProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, _ := w.paneCaller()
		caller.jsonCommand("name", "Concurrent")
		committed := make([]map[string]any, 4)
		t.Run("writers", func(t *testing.T) {
			for i, letter := range []string{"A", "B", "C", "D"} {
				t.Run(letter, func(t *testing.T) {
					t.Parallel()
					writer := *w
					writer.t = t
					content := strings.Repeat(letter, 4096) + "\n" + letter
					doc := writer.jsonCommand("role", "set", content, "--identity", "Concurrent")
					if doc["role"].(map[string]any)["content"] != content {
						t.Fatalf("wrong profile for writer %s", letter)
					}
					committed[i] = doc
				})
			}
		})
		final := w.jsonCommand("role", "show", "--identity", "Concurrent")
		if !slices.ContainsFunc(committed, func(doc map[string]any) bool { return reflect.DeepEqual(doc, final) }) {
			t.Fatal("final role differs from every writer receipt")
		}
		role := final["role"].(map[string]any)
		requireJSONEqual(t, "committed row", w.storedRows("SELECT identity_id,content,updated_at FROM role_profiles ORDER BY identity_id"), []map[string]any{{"identity_id": final["identity"].(map[string]any)["id"], "content": role["content"], "updated_at": role["updatedAt"]}})
	})
}
