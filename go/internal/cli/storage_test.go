package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestStorageReportsPrivateFootprintWithoutMaintenance(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv(home.EnvHome, filepath.Join(world, "go"))
	root, err := home.Resolve(os.LookupEnv, world)
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		args = append([]string{"storage"}, args...)
		if status := (application{}).run(t.Context(), args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("storage %q exit %d: %q, %q", args, status, &stdout, &stderr)
		}
		return stdout.String()
	}
	type report struct {
		DataRoot string
		Database struct {
			Present  bool
			PageSize uint64
			Bytes    uint64
		}
		Notes struct {
			Present  bool
			Bytes    uint64
			Files    uint64
			Complete bool
		}
		Colab struct {
			Present bool
			Backups []struct{ Path string }
		}
		Compaction struct {
			Pending bool
			Command *string
		}
	}
	read := func() report {
		t.Helper()
		var result report
		if err := json.Unmarshal([]byte(run("--json")), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	absent := read()
	if absent.DataRoot != root.Dir || absent.Database.Present || absent.Notes.Present || absent.Colab.Present ||
		absent.Compaction.Pending || absent.Compaction.Command != nil {
		t.Fatalf("empty footprint: %+v", absent)
	}
	if _, err := os.Stat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("storage created its root: %v", err)
	}
	storagetest.Seed(t, root.Dir)
	for name, data := range map[string]string{
		"notes/worker/notes.md":       "notes",
		"colab/space.db":              "opaque colab database",
		"colab/space.db.pre-v2.bak":   "backup",
		"colab/space.db.pre-vbad.bak": "unrelated",
	} {
		path := filepath.Join(root.Dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root.Dir)
	if err != nil {
		t.Fatal(err)
	}
	present := read()
	wantHint := flavor.NativeCompatible && present.Compaction.Pending
	if !present.Database.Present || present.Database.PageSize == 0 || present.Database.Bytes != uint64(len(before)) ||
		!present.Notes.Present || present.Notes.Bytes != 5 || present.Notes.Files != 1 || !present.Notes.Complete ||
		!present.Colab.Present || len(present.Colab.Backups) != 1 ||
		filepath.Base(present.Colab.Backups[0].Path) != "space.db.pre-v2.bak" || (present.Compaction.Command != nil) != wantHint {
		t.Fatalf("populated footprint: %+v", present)
	}
	human := run()
	if !strings.Contains(human, "5 B in 1 files") || !strings.Contains(human, "space.db.pre-v2.bak 6 B") || strings.Contains(human, "finish the one-time compaction of tmt.db with: tmt upgrade") != wantHint {
		t.Fatalf("human footprint: %q", human)
	}
	after, err := os.ReadFile(root.Database)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("storage changed the database: %v", err)
	}
	later, err := os.ReadDir(root.Dir)
	if err != nil || len(later) != len(entries) {
		t.Fatalf("storage left extra state: %v, %v", later, err)
	}
	for i := range later {
		if later[i].Name() != entries[i].Name() {
			t.Fatalf("storage left extra state: %v, %v", later, entries)
		}
	}
}

func TestStorageCompactionReportMatchesReadOnlyNative(t *testing.T) {
	for _, test := range []struct {
		name, vacuum string
		pending      string
	}{
		{name: "absent", pending: "false"},
		{name: "legacy", vacuum: "NONE", pending: "true"},
		{name: "full", vacuum: "FULL", pending: "true"},
		{name: "incremental", vacuum: "INCREMENTAL", pending: "false"},
		{name: "unreadable", pending: "null"},
	} {
		t.Run(test.name, func(t *testing.T) {
			world := t.TempDir()
			env := installProviderFixture(t, world)
			env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
			for key, value := range env {
				t.Setenv(key, value)
			}
			dir := env[home.EnvHome]
			db := filepath.Join(dir, home.DatabaseName)
			var before []byte
			if test.name != "absent" {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if test.vacuum == "" {
					if err := os.WriteFile(db, bytes.Repeat([]byte("invalid!"), 512), 0600); err != nil {
						t.Fatal(err)
					}
				} else {
					dsn := url.URL{Scheme: "file", Path: db}
					conn, err := sql.Open("sqlite", dsn.String())
					if err != nil {
						t.Fatal(err)
					}
					_, execErr := conn.ExecContext(t.Context(), "PRAGMA auto_vacuum="+test.vacuum+
						"; CREATE TABLE fixture (blob BLOB); INSERT INTO fixture VALUES (zeroblob(10240)); DELETE FROM fixture")
					closeErr := conn.Close()
					if execErr != nil || closeErr != nil {
						t.Fatalf("create fixture: %v, close: %v", execErr, closeErr)
					}
				}
				var err error
				before, err = os.ReadFile(db)
				if err != nil {
					t.Fatal(err)
				}
			}

			human := runSetupFixtureCommand(t, world, env, "", 0, "storage")
			raw := runSetupFixtureCommand(t, world, env, "", 0, "storage", "--json")
			var doc struct {
				Compaction struct {
					Pending json.RawMessage
					Command *string
				}
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			wantHint := flavor.NativeCompatible && test.pending == "true"
			hint := "hint: finish the one-time compaction of tmt.db with: tmt upgrade\n"
			if string(doc.Compaction.Pending) != test.pending || (doc.Compaction.Command != nil) != wantHint ||
				bytes.Contains(human, []byte(hint)) != wantHint || wantHint && *doc.Compaction.Command != "tmt upgrade" {
				t.Fatalf("storage %s: %s\n%s", test.name, raw, human)
			}
			if before == nil {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatalf("storage provisioned data: %v", err)
				}
				return
			}
			after, err := os.ReadFile(db)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("storage rewrote data: %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != home.DatabaseName {
				t.Fatalf("storage left extra files: %v, %v", entries, err)
			}
		})
	}
}

// An upgrade runs this step with the new program, so the person learns there
// that the store could not be copied, and the store stays as it was.
func TestNativeCompactDatabaseReportsAStoreItCannotUpdate(t *testing.T) {
	world := t.TempDir()
	env := installProviderFixture(t, world)
	env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
	for key, value := range env {
		t.Setenv(key, value)
	}
	root := storagetest.Seed(t, env[home.EnvHome])
	change := func(statement string) {
		t.Helper()
		db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: root.Database}).String())
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	change("DELETE FROM _migrations WHERE version=(SELECT MAX(version) FROM _migrations)")
	blocker := filepath.Join(root.Dir, fmt.Sprintf("%s.pre-v%d.bak.partial", filepath.Base(root.Database), storage.SchemaVersion-1))
	if err := os.MkdirAll(filepath.Join(blocker, "in-the-way"), 0700); err != nil {
		t.Fatal(err)
	}
	report := string(runSetupFixtureCommand(t, world, env, "", 1, "__native-compact-database", "--json"))
	if !strings.Contains(report, "could not save a copy of "+home.DatabaseName) || !strings.Contains(report, "Nothing was changed") {
		t.Fatalf("report: %s", report)
	}
	listed := string(runSetupFixtureCommand(t, world, env, "", 1, "identity", "ls", "--json"))
	if !strings.Contains(listed, "could not save a copy of "+home.DatabaseName) {
		t.Fatalf("a command says: %s", listed)
	}
}

func TestNativeCompactDatabaseUsesOnlyPrivateCopies(t *testing.T) {
	world := t.TempDir()
	env := installProviderFixture(t, world)
	env["TMT_GO_HOME"] = filepath.Join(world, "go-state")
	for key, value := range env {
		t.Setenv(key, value)
	}
	mainDir := env[home.EnvHome]
	fixture := filepath.Join(mainDir, home.DatabaseName)
	const worker = "__native-compact-database"
	runGo := func(args ...string) []byte {
		t.Helper()
		return runSetupFixtureCommand(t, world, env, "", 0, append([]string{worker}, args...)...)
	}
	if got := string(runGo("--json")); got != "{\"status\":\"absent\"}\n" {
		t.Fatalf("absent compaction: %s", got)
	}
	if _, err := os.Stat(mainDir); !os.IsNotExist(err) {
		t.Fatalf("absent compaction provisioned storage: %v", err)
	}
	if err := os.Mkdir(mainDir, 0700); err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Repeat([]byte("invalid!"), 512)
	if err := os.WriteFile(fixture, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	if got := string(runGo()); got != "The Core database was not compacted: the file is not a SQLite database; nothing changed.\n" {
		t.Fatalf("corrupt compaction: %s", got)
	}
	if got, err := os.ReadFile(fixture); err != nil || !bytes.Equal(got, corrupt) {
		t.Fatalf("corrupt database changed: %v", err)
	}
	seed := storagetest.Seed(t, filepath.Join(world, "template"))
	image, err := os.ReadFile(seed.Database)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture, image, 0600); err != nil {
		t.Fatal(err)
	}
	dsn := url.URL{Scheme: "file", Path: fixture}
	conn, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	_, execErr := conn.ExecContext(t.Context(),
		"CREATE TABLE fixture (note TEXT); INSERT INTO fixture VALUES ('keep')")
	closeErr := conn.Close()
	if execErr != nil || closeErr != nil {
		t.Fatalf("fixture create: %v; close: %v", execErr, closeErr)
	}
	before, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var goReport map[string]any
	if err := json.Unmarshal(runGo("--json"), &goReport); err != nil {
		t.Fatal(err)
	}
	if goReport["status"] != "compacted" || goReport["bytesBefore"] != float64(len(before)) || goReport["bytesAfter"] == nil {
		t.Fatalf("compaction result: %v", goReport)
	}

	if got := string(runGo("--json")); got != "{\"status\":\"current\"}\n" {
		t.Fatalf("already compacted: %s", got)
	}
}

func TestNativeRenameDatabaseOnPrivateRoots(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("replacement flavor only")
	}
	for _, tc := range []struct {
		name   string
		status string
	}{
		{"absent", "absent"},
		{"current", "current"},
		{"rename", "renamed"},
		{"interrupted", "renamed"},
		{"reader", "in-use"},
		{"foreign-link", "refused"},
		{"separate-files", "refused"},
		{"stray-journal", "refused"},
		{"corrupt", "refused"},
		{"error", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			dir := filepath.Join(world, "state")
			env[home.EnvHome] = dir
			for key, value := range env {
				t.Setenv(key, value)
			}
			former, current := filepath.Join(dir, "tmux-team.db"), filepath.Join(dir, "tmt.db")
			var db *sql.DB
			if tc.name != "absent" {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if tc.name == "current" {
					writeRenameFixture(t, current, []byte("existing database"))
				} else if tc.name == "corrupt" {
					writeRenameFixture(t, former, bytes.Repeat([]byte("invalid!"), 512))
				} else {
					dsn := url.URL{Scheme: "file", Path: former}
					var err error
					db, err = sql.Open("sqlite", dsn.String())
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = db.Close() })
					db.SetMaxOpenConns(1)
					if _, err := db.ExecContext(t.Context(), "PRAGMA journal_mode=WAL; CREATE TABLE fixture(note TEXT); INSERT INTO fixture VALUES ('retained')"); err != nil {
						t.Fatal(err)
					}
					if tc.name == "reader" {
						// Establish an idle WAL connection, with no active
						// transaction to confuse the lock boundary.
						var note string
						if err := db.QueryRowContext(t.Context(), "SELECT note FROM fixture").Scan(&note); err != nil {
							t.Fatal(err)
						}
					} else if err := db.Close(); err != nil {
						t.Fatal(err)
					}
				}
			}
			switch tc.name {
			case "interrupted":
				if err := os.Link(former, current); err != nil {
					t.Fatal(err)
				}
			case "foreign-link":
				if err := os.Rename(former, current); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(current, former); err != nil {
					t.Fatal(err)
				}
			case "separate-files":
				writeRenameFixture(t, current, []byte("other database"))
			case "stray-journal":
				writeRenameFixture(t, current+"-journal", []byte("potential transaction"))
			case "error":
				if err := os.Mkdir(current+"-wal", 0700); err != nil {
					t.Fatal(err)
				}
			}
			run := func(status int, args ...string) []byte {
				return runSetupFixtureCommand(t, world, env, "", status, append([]string{"__native-rename-database"}, args...)...)
			}
			if tc.name == "error" {
				got := run(1, "--json")
				var document map[string]map[string]string
				if err := json.Unmarshal(got, &document); err != nil {
					t.Fatalf("rename error = %s, %v", got, err)
				}
				details := document["error"]
				if len(document) != 1 || len(details) != 2 ||
					details["code"] != "DATABASE_RENAME_FAILED" || details["message"] == "" {
					t.Fatalf("rename error = %s", got)
				}
				if info, err := os.Lstat(current + "-wal"); err != nil || !info.IsDir() {
					t.Fatalf("removed the directory at a sidecar name: %v, %v", info, err)
				}
				if _, err := os.Lstat(current); !os.IsNotExist(err) {
					t.Fatalf("published the new name after a failed sidecar unlink: %v", err)
				}
				return
			}
			got := run(0, "--json")
			var document struct{ Status string }
			if err := json.Unmarshal(got, &document); err != nil || document.Status != tc.status {
				t.Fatalf("rename = %s, %v", got, err)
			}
			switch tc.status {
			case "renamed":
				target, err := os.Readlink(former)
				if err != nil || target != "tmt.db" {
					t.Fatalf("former link = %q, %v", target, err)
				}
				if replay := string(run(0)); replay != "The Core database already has its current name.\n" {
					t.Fatalf("replay = %q", replay)
				}
			case "absent":
				if _, err := os.Lstat(dir); !os.IsNotExist(err) {
					t.Fatalf("provisioned an absent root: %v", err)
				}
			case "in-use":
				if _, err := os.Lstat(current); !os.IsNotExist(err) {
					t.Fatalf("renamed the held database: %v", err)
				}
			}
		})
	}
}

func writeRenameFixture(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
}
