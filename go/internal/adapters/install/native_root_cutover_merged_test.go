//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestNativeRootCutoverMovesWholePrivateDirectory(t *testing.T) {
	world := t.TempDir()
	former := filepath.Join(world, ".tmux-team")
	current := filepath.Join(world, ".config", "tmt")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(former, 0700))
	files := map[string]string{
		"config.json":      "fixture configuration",
		"tmux-team.db":     "fixture database",
		"tmux-team.db-wal": "fixture journal",
		"tmux-team.db-shm": "fixture shared state",
	}
	for name, body := range files {
		must(os.WriteFile(filepath.Join(former, name), []byte(body), 0600))
	}
	source, err := os.Lstat(former)
	must(err)
	database, err := os.Open(filepath.Join(former, "tmux-team.db"))
	must(err)
	defer database.Close()
	before, err := database.Stat()
	must(err)
	admitted := false
	moved, err := moveNativeRoot(former, current, source, func() error {
		admitted = true
		if _, err := os.Lstat(filepath.Dir(current)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("destination parent existed before admission: %v", err)
		}
		return nil
	}, sys.RenameNoReplace)
	if err != nil || !moved || !admitted {
		t.Fatalf("move=%v admitted=%v error=%v", moved, admitted, err)
	}
	if _, err := os.Lstat(former); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("former directory survived: %v", err)
	}
	info, err := os.Lstat(current)
	must(err)
	if !os.SameFile(source, info) {
		t.Fatal("directory incarnation changed")
	}
	after, err := os.Stat(filepath.Join(current, "tmux-team.db"))
	must(err)
	if !os.SameFile(before, after) {
		t.Fatal("database incarnation changed")
	}
	if body, err := io.ReadAll(database); err != nil || string(body) != files["tmux-team.db"] {
		t.Fatalf("open database handle read %q (%v)", body, err)
	}
	for name, want := range files {
		if body, err := os.ReadFile(filepath.Join(current, name)); err != nil || string(body) != want {
			t.Fatalf("%s = %q (%v)", name, body, err)
		}
	}
}

func TestNativeRootCutoverUnmanagedRefusesBeforeParentCreation(t *testing.T) {
	world := t.TempDir()
	former := filepath.Join(world, ".tmux-team")
	if err := os.Mkdir(former, 0700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(former, "kept")
	if err := os.WriteFile(original, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	noOverrides := func(string) (string, bool) { return "", false }
	_, _, moved, err := PrepareManagedNativeRootCutover(noOverrides, world, world, filepath.Join(world, "unmanaged"))
	if moved || err == nil || !strings.Contains(err.Error(), "from an unmanaged executable:") {
		t.Fatalf("move=%v error=%v", moved, err)
	}
	if _, err := os.Lstat(filepath.Join(world, ".config")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed admission created a destination parent: %v", err)
	}
	if body, err := os.ReadFile(original); err != nil || string(body) != "keep" {
		t.Fatalf("former bytes changed: %q (%v)", body, err)
	}
}

func TestNativeRootCutoverClassifiesNoReplaceAndReplay(t *testing.T) {
	for _, scenario := range []string{"destination race", "peer exists", "peer not-found", "missing without destination", "unsupported", "source swap"} {
		t.Run(scenario, func(t *testing.T) {
			world := t.TempDir()
			former := filepath.Join(world, "tmux-team")
			current := filepath.Join(world, "tmt")
			retained := filepath.Join(world, "retained")
			write := func(dir, body string) {
				t.Helper()
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "kept"), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(former, "original")
			source, err := os.Lstat(former)
			if err != nil {
				t.Fatal(err)
			}
			check := func(dir, want string) {
				t.Helper()
				if body, err := os.ReadFile(filepath.Join(dir, "kept")); err != nil || string(body) != want {
					t.Fatalf("%s: got %q (%v), want %q", dir, body, err, want)
				}
			}
			admit := func() error {
				if scenario == "source swap" {
					if err := os.Rename(former, retained); err != nil {
						return err
					}
					write(former, "replacement")
				}
				return nil
			}
			rename := func(from, to string) error {
				switch scenario {
				case "destination race":
					write(to, "existing destination")
					err := sys.RenameNoReplace(from, to)
					if !errors.Is(err, fs.ErrExist) {
						t.Fatalf("exclusive rename = %v", err)
					}
					return err
				case "peer exists", "peer not-found":
					if err := sys.RenameNoReplace(from, to); err != nil {
						t.Fatal(err)
					}
					if scenario == "peer exists" {
						return fs.ErrExist
					}
					return fs.ErrNotExist
				case "missing without destination":
					return fs.ErrNotExist
				case "unsupported":
					return errors.New("atomic exclusive rename is unavailable")
				default:
					t.Fatalf("rename attempted after source replacement")
					return nil
				}
			}
			moved, err := moveNativeRoot(former, current, source, admit, rename)
			if moved {
				t.Fatal("reported a move this invocation did not perform")
			}
			switch scenario {
			case "peer exists", "peer not-found":
				if err != nil {
					t.Fatal(err)
				}
				check(current, "original")
				if _, err := os.Lstat(former); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("peer left the former directory: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "Refusing to initialize separate state.") {
				t.Fatalf("expected refusal, got %v", err)
			}
			switch scenario {
			case "source swap":
				check(retained, "original")
				check(former, "replacement")
			case "destination race":
				check(former, "original")
				check(current, "existing destination")
			default:
				check(former, "original")
				if _, err := os.Lstat(current); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("refusal created the destination: %v", err)
				}
			}
		})
	}
}
