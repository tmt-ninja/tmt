//go:build !nativecompat

package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// importNativeWorld gives the process a private HOME, a native root at
// TMT_HOME holding a migrated tmt.db and hook queue, and an empty tmt-go root.
func importNativeWorld(t *testing.T) (native, goRoot string) {
	t.Helper()
	world := t.TempDir()
	native, goRoot = filepath.Join(world, "native"), filepath.Join(world, "go")
	built := filepath.Join(world, "built")
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TMT_HOME", native)
	t.Setenv(home.EnvHome, goRoot)
	store, err := storage.Open(t.Context(), home.Root{Dir: built, Database: filepath.Join(built, "tmt-go.db"), Config: filepath.Join(built, "config.json")})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(native, 0o700); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{"tmt-go.db": "tmt.db", "hook-writes.db": "hook-writes.db"} {
		for _, suffix := range []string{"", "-wal"} {
			if err := os.Rename(filepath.Join(built, from+suffix), filepath.Join(native, to+suffix)); err != nil && suffix == "" {
				t.Fatal(err)
			}
		}
		_ = os.Remove(filepath.Join(built, from+"-shm"))
		db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(native, to)}).String())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return native, goRoot
}

func runImportNativeCommand(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	status := application{}.run(t.Context(), append([]string{"import-native"}, args...), &stdout, &stderr)
	return status, stdout.String(), stderr.String()
}

func TestImportNativeCommandCopiesTheDefaultNativeRootAndRefusesToOverwrite(t *testing.T) {
	native, goRoot := importNativeWorld(t)
	status, stdout, stderr := runImportNativeCommand(t, "--json")
	var result storage.ImportResult
	if status != 0 || stderr != "" || json.Unmarshal([]byte(stdout), &result) != nil ||
		result.Source != native || result.Destination != goRoot ||
		result.Store.Source != filepath.Join(native, "tmt.db") || result.Store.Destination != filepath.Join(goRoot, "tmt-go.db") ||
		result.HookQueue.Destination != filepath.Join(goRoot, "hook-writes.db") || result.Store.Bytes == 0 ||
		result.SchemaVersion != storage.SchemaVersion || result.Replaced {
		t.Fatalf("import-native --json: %d %q %q", status, stdout, stderr)
	}

	status, stdout, _ = runImportNativeCommand(t, "--json")
	var refused struct {
		Error struct{ Code, Message string }
	}
	if status != 1 || json.Unmarshal([]byte(stdout), &refused) != nil || refused.Error.Code != "IMPORT_NATIVE_EXISTS" ||
		refused.Error.Message != goRoot+" already has a tmt-go store; rerun with --replace to replace it (the former files are kept beside it)" {
		t.Fatalf("second import: %d %q", status, stdout)
	}

	status, stdout, stderr = runImportNativeCommand(t, native, "--replace")
	if status != 0 || stderr != "" ||
		!strings.HasPrefix(stdout, "Imported the native store (schema "+strconv.Itoa(storage.SchemaVersion)+") from "+native+" into "+goRoot+": 0 identities, 0 requests.\n") ||
		strings.Count(stdout, "; the former file is kept as "+filepath.Join(goRoot, "")) != 2 {
		t.Fatalf("import-native --replace: %d %q %q", status, stdout, stderr)
	}
}
