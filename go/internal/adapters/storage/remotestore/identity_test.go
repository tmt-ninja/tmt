package remotestore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func TestMachineSeedRefusesUnsafeOrInvalidExistingFilesWithoutReplacement(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		n          int
		mode       os.FileMode
	}{
		{"short", "REMOTE_KEY_INVALID", 31, 0600}, {"long", "REMOTE_KEY_INVALID", 33, 0600}, {"public", "REMOTE_STATE_UNSAFE", 32, 0644}, {"symlink", "REMOTE_STATE_UNSAFE", 32, 0600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "remote")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			key := filepath.Join(dir, "machine.key")
			target := key
			if tc.name == "symlink" {
				target = filepath.Join(root, "other")
				if err := os.Symlink(target, key); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(target, make([]byte, tc.n), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(target, tc.mode); err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(key)
			if err != nil {
				t.Fatal(err)
			}
			err = WithDoor(t.Context(), root, nil, func(*Store, MachineKey, *os.File) error { t.Fatal("admitted unsafe key"); return nil })
			var e *remoteprotocol.Error
			if !errors.As(err, &e) || e.Code != tc.code {
				t.Fatalf("refusal %v", err)
			}
			after, err := os.Lstat(key)
			if err != nil || !os.SameFile(before, after) {
				t.Fatal("replaced key")
			}
			b, err := os.ReadFile(target)
			if err != nil || string(b) != string(make([]byte, tc.n)) {
				t.Fatal("changed key")
			}
			if _, err := os.Stat(filepath.Join(dir, "remote.db")); !os.IsNotExist(err) {
				t.Fatal("opened DB before key admission")
			}
		})
	}
}

func TestReplacementRequiresExistingKeyAndExactServingEndpoint(t *testing.T) {
	root := t.TempDir()
	const origin = "http://127.0.0.1:38222"
	if _, err := ReplacementPort(t.Context(), root, origin, "/"); err == nil {
		t.Fatal("missing state accepted")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal("preflight initialized state")
	}
	store, err := OpenServing(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m, err := store.Machine(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RememberPort(t.Context(), 38222); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(root, "remote", "machine.key")
	if _, err := ReplacementPort(t.Context(), root, origin, m.RoutePrefix); err == nil {
		t.Fatal("missing key accepted")
	}
	if _, err := os.Stat(key); !os.IsNotExist(err) {
		t.Fatal("preflight created a key")
	}
	for _, size := range []int{31, 33, 32} {
		if err := os.WriteFile(key, make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
		port, err := ReplacementPort(t.Context(), root, origin, m.RoutePrefix)
		if size != 32 && err == nil || size == 32 && (err != nil || port != 38222) {
			t.Fatal(size, port, err)
		}
	}
	if _, err := ReplacementPort(t.Context(), root, origin, m.RoutePrefix+"x"); err == nil {
		t.Fatal("changed prefix accepted")
	}
	if _, err := ReplacementPort(t.Context(), root, "http://127.0.0.1:38223", m.RoutePrefix); err == nil {
		t.Fatal("changed port accepted")
	}
	if _, err := OpenServing(t.Context(), root); !errors.Is(err, errAlreadyRun) {
		t.Fatal("preflight disturbed serving lease", err)
	}
}

func TestRemoteNameRefusalBeforeTouchPreservesSettings(t *testing.T) {
	root := t.TempDir()
	if _, err := SetOpen(root, false); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "remote", "settings.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	_, err = SetRemoteName(root, "Studio")
	var e *remoteprotocol.Error
	if !errors.As(err, &e) || e.Code != "REMOTE_SETTINGS_UNAVAILABLE" {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != string(before) {
		t.Error("refusal changed settings")
	}
}

func TestConfirmStopDistinguishesLeaseTimeoutFromSuccessor(t *testing.T) {
	root := t.TempDir()
	dir, path, err := openRemoteDirectory(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	lease, err := takeServeLease(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	var e *remoteprotocol.Error
	if err := ConfirmStop(ctx, root); !errors.As(err, &e) || e.Code != "REMOTE_STOP_TIMEOUT" || e.Message != "Shutdown was requested, but Remote did not release its lifecycle lease within the stop deadline." {
		t.Errorf("timeout: %v", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "control.sock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := ConfirmStop(t.Context(), root); !errors.As(err, &e) || e.Code != "REMOTE_STOP_UNCONFIRMED" {
		t.Errorf("successor: %v", err)
	}
}
