package cli

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func requireNotebook(t *testing.T, path, body string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("notebook %q: %v, %v", path, info, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != body {
		t.Fatalf("notebook %q: got %q, %v", path, got, err)
	}
	return info
}

func requireAbsentPath(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected %s absent, got %v", path, err)
	}
}

func TestPrivateNotebookProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		// The non-ASCII name exercises canonical lookup independently of the UUID path.
		const name = "Research & QA / 東京"
		id := w.createIdentity(name)
		path := filepath.Join(w.root, "notes", id, "notes.md")
		plain := w.run("notes", "path", "--identity", "RESEARCH & QA / 東京")
		if plain.ExitCode != 0 || plain.Signal != 0 || len(plain.Stderr) != 0 || !filepath.IsAbs(path) || string(plain.Stdout) != path+"\n" {
			t.Fatalf("plain path: exit %d stdout %q stderr %q", plain.ExitCode, plain.Stdout, plain.Stderr)
		}
		for _, dir := range []string{filepath.Join(w.root, "notes"), filepath.Dir(path)} {
			if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
				t.Fatalf("directory %s: %v, %v", dir, info, err)
			}
		}
		requireNotebook(t, path, "")
		const exact = "# Notes\n\x00\xff"
		if err := os.WriteFile(path, []byte(exact), 0600); err != nil {
			t.Fatal(err)
		}
		original := requireNotebook(t, path, exact)
		check := func(world *cliProcessWorld) {
			t.Helper()
			requireJSONEqual(t, "reopen", world.jsonCommand("notes", "path", "--identity", name), map[string]any{"identityId": id, "path": path, "created": false})
			if !os.SameFile(original, requireNotebook(t, path, exact)) {
				t.Fatal("replaced notebook")
			}
		}
		check(w)
		if got := w.run("role", "set", "analysis role", "--identity", name); got.ExitCode != 0 {
			t.Fatalf("set role: %q", got.Stderr)
		}
		nested := *w
		nested.sandbox = filepath.Join(w.sandbox, "nested", "workspace")
		if err := os.MkdirAll(nested.sandbox, 0700); err != nil {
			t.Fatal(err)
		}
		check(&nested)
	})
}

func TestConcurrentNotebookProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		id := w.createIdentity("Concurrent")
		path := filepath.Join(w.root, "notes", id, "notes.md")
		open := func(label string, want int) {
			t.Helper()
			results := make([]map[string]any, 8)
			t.Run(label, func(t *testing.T) {
				for i := range results {
					t.Run(fmt.Sprint(i), func(t *testing.T) {
						t.Parallel()
						// A parallel subtest may wait for a slot past the world's
						// setup budget (w.ctx) on a busy shard; each command keeps
						// its own 10 s bound.
						reader := *w
						reader.t, reader.ctx = t, t.Context()
						results[i] = reader.jsonCommand("notes", "path", "--identity", "Concurrent")
					})
				}
			})
			creators := 0
			for _, result := range results {
				created := result["created"].(bool)
				if created {
					creators++
				}
				requireJSONEqual(t, label, result, map[string]any{"identityId": id, "path": path, "created": created})
			}
			if creators != want {
				t.Fatalf("%s: %d creators, want %d", label, creators, want)
			}
		}
		open("first", 1)
		requireNotebook(t, path, "")
		const sentinel = "# concurrent sentinel\n"
		if err := os.WriteFile(path, []byte(sentinel), 0600); err != nil {
			t.Fatal(err)
		}
		original := requireNotebook(t, path, sentinel)
		open("again", 0)
		if !os.SameFile(original, requireNotebook(t, path, sentinel)) {
			t.Fatal("concurrent reopen replaced notebook")
		}
	})
}

func TestNotebookEligibilityProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.createIdentity("Schema owner")
		const temporary = "11111111-1111-4111-8111-111111111111"
		const retired = "22222222-2222-4222-8222-222222222222"
		db, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(w.ctx, `INSERT INTO identities
 (id,name,canonical_name,created_at,updated_at,lifetime,retired_at_ms) VALUES
 (?, 'Temporary','temporary','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','temporary',NULL),
 (?, 'Retired','retired','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','saved',1),
 ('../escape','Corrupt','corrupt','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','saved',NULL)`, temporary, retired)
		if closeErr := db.Close(); err != nil || closeErr != nil {
			t.Fatalf("seed: %v, close: %v", err, closeErr)
		}
		notes := filepath.Join(w.root, "notes")
		w.preflightError(1, "NOTES_SAVED_IDENTITY_REQUIRED", "notes", "path", "--identity", "Temporary")
		requireAbsentPath(t, filepath.Join(notes, temporary))
		promoted := w.jsonCommand("identity", "create", "Temporary")
		owner := promoted["identity"].(map[string]any)
		if promoted["created"] != false || owner["id"] != temporary || owner["lifetime"] != "saved" {
			t.Fatalf("promotion: %v", promoted)
		}
		requireJSONEqual(t, "promoted", w.jsonCommand("notes", "path", "--identity", "Temporary"), map[string]any{"identityId": temporary, "path": filepath.Join(notes, temporary, "notes.md"), "created": true})
		for _, name := range []string{"Missing", "Retired"} {
			w.preflightError(3, "NAME_NOT_FOUND", "notes", "path", "--identity", name)
		}
		requireAbsentPath(t, filepath.Join(notes, retired))
		w.preflightError(1, "NOTES_IO_ERROR", "notes", "path", "--identity", "Corrupt")
		requireAbsentPath(t, filepath.Join(w.root, "escape"))
	})
}

func TestNotebookOutsideProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.preflightError(1, "IDENTITY_REQUIRED", "notes", "path")
		requireAbsentPath(t, w.root)
	})
}

func TestRetiredNotebookProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		old := w.createIdentity("Reusable")
		first := w.jsonCommand("notes", "path", "--identity", "Reusable")["path"].(string)
		if first != filepath.Join(w.root, "notes", old, "notes.md") {
			t.Fatalf("unexpected notebook path %q", first)
		}
		if err := os.WriteFile(first, []byte("# retained\n"), 0600); err != nil {
			t.Fatal(err)
		}
		w.jsonCommand("rm", "Reusable", "--force")
		fresh := w.createIdentity("REUSABLE")
		if fresh == old {
			t.Fatal("reused retired identity")
		}
		second := filepath.Join(w.root, "notes", fresh, "notes.md")
		requireJSONEqual(t, "new owner", w.jsonCommand("notes", "path", "--identity", "reusable"), map[string]any{"identityId": fresh, "path": second, "created": true})
		requireNotebook(t, first, "# retained\n")
		requireNotebook(t, second, "")
	})
}

func TestNotebookTargetProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		id := w.createIdentity("Safety")
		outside := t.TempDir()
		sentinel := filepath.Join(outside, "sentinel")
		publishFixtureFile(t, sentinel, []byte("untouched"))
		notes := filepath.Join(w.root, "notes")
		owner := filepath.Join(notes, id)
		target := filepath.Join(owner, "notes.md")
		reject := func() {
			t.Helper()
			before := snapshotInstallFixture(t, outside)
			w.preflightError(1, "NOTES_IO_ERROR", "notes", "path", "--identity", "Safety")
			if !maps.Equal(before, snapshotInstallFixture(t, outside)) {
				t.Fatal("changed outside directory")
			}
		}
		for _, link := range []struct{ path, destination string }{
			{notes, outside}, {owner, outside}, {target, sentinel}, {target, filepath.Join(outside, "missing.md")},
		} {
			if err := os.Symlink(link.destination, link.path); err != nil {
				t.Fatal(err)
			}
			reject()
			if got, err := os.Readlink(link.path); err != nil || got != link.destination {
				t.Fatalf("link %s: %q %v", link.path, got, err)
			}
			if err := os.Remove(link.path); err != nil {
				t.Fatal(err)
			}
			if link.path != target {
				if err := os.Mkdir(link.path, 0700); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := os.Mkdir(target, 0700); err != nil {
			t.Fatal(err)
		}
		reject()
		if info, err := os.Lstat(target); err != nil || !info.IsDir() {
			t.Fatalf("nonregular target: %v %v", info, err)
		}
	})
}
