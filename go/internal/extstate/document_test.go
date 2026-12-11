package extstate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func fixture(t *testing.T) (string, *Document) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	document, err := New(dir, filepath.Join(dir, "ops.toml"), 64, "Try the same change again.")
	if err != nil {
		t.Fatal(err)
	}
	return dir, document
}

func replace(body string) func([]byte) ([]byte, error) {
	return func([]byte) ([]byte, error) { return []byte(body), nil }
}

func TestUpdatePublishesKeepsPermissionsAndSkipsEqualBytes(t *testing.T) {
	dir, document := fixture(t)
	path := filepath.Join(dir, "ops.toml")
	if err := document.Update(t.Context(), func(current []byte) ([]byte, error) {
		if current != nil {
			t.Fatalf("absent document read as %q", current)
		}
		return []byte("a = 1\n"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0600 {
		t.Fatalf("new document mode %o", info.Mode().Perm())
	}
	os.Chmod(path, 0640)
	if err := document.Update(t.Context(), func(current []byte) ([]byte, error) {
		return append(current, "b = 2\n"...), nil
	}); err != nil {
		t.Fatal(err)
	}
	if body, _ := document.Read(); string(body) != "a = 1\nb = 2\n" {
		t.Fatalf("%q", body)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0640 {
		t.Fatalf("permissions not kept: %o", info.Mode().Perm())
	}
	before, _ := os.Stat(path)
	if err := document.Update(t.Context(), func(current []byte) ([]byte, error) { return current, nil }); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(path); !os.SameFile(before, after) {
		t.Fatal("equal bytes were republished")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("staging left behind: %v", entries)
	}
}

func TestChangeAndAdmitErrorsReturnUnwrappedAndChangeNothing(t *testing.T) {
	_, document := fixture(t)
	document.Update(t.Context(), replace("kept\n"))
	refused := errors.New("refused")
	if err := document.Update(t.Context(), func([]byte) ([]byte, error) { return nil, refused }); err != refused {
		t.Fatal(err)
	}
	document.Admit = func(*os.File) error { return refused }
	if err := document.Update(t.Context(), replace("x")); err != refused {
		t.Fatal(err)
	}
	document.Admit = nil
	err := document.Update(t.Context(), replace(strings.Repeat("x", 65)))
	if err == nil || !strings.HasSuffix(err.Error(), "/ops.toml: updated document exceeds its byte bound") {
		t.Fatal(err)
	}
	if body, _ := document.Read(); string(body) != "kept\n" {
		t.Fatalf("%q", body)
	}
}

func TestStagingIsRecoveredButNeverFollowed(t *testing.T) {
	dir, document := fixture(t)
	stage := filepath.Join(dir, ".ops.toml.tmt-staging")
	os.WriteFile(stage, []byte("interrupted"), 0600)
	if err := document.Update(t.Context(), replace("a\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("interrupted staging kept")
	}
	outside := filepath.Join(t.TempDir(), "foreign")
	os.WriteFile(outside, []byte("keep"), 0600)
	os.Symlink(outside, stage)
	err := document.Update(t.Context(), replace("b\n"))
	if err == nil || !strings.HasSuffix(err.Error(), "reserved document staging is not an owned regular file") {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(outside); string(body) != "keep" {
		t.Fatal("followed the staging link")
	}
	if _, err := New(dir, filepath.Join(dir, ".x.TMT-STAGING"), 1, "r"); err == nil {
		t.Fatal("reserved destination admitted")
	}
}

// The lock is the native one: <root>/document-locks/<dev>-<ino>.lock.
func TestAHeldNativeLockTimesOutWithTheNativeWording(t *testing.T) {
	dir, document := fixture(t)
	document.Update(t.Context(), replace("a\n"))
	parent, _ := os.Open(dir)
	info, _ := sys.FingerprintFile(parent)
	parent.Close()
	lock, err := os.OpenFile(filepath.Join(dir, "document-locks", fmt.Sprintf("%016x-%016x.lock", info.Device, info.Inode)), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if acquired, err := sys.TryLockExclusive(lock); !acquired || err != nil {
		t.Fatal(acquired, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err = document.Update(ctx, replace("b\n"))
	var state *Error
	if !errors.As(err, &state) || !state.Timeout || !strings.Contains(err.Error(), ": acquire write lock timed out: ") || !strings.HasSuffix(err.Error(), "; the change was not started. Retry: Try the same change again.") {
		t.Fatal(err)
	}
	if body, _ := document.Read(); string(body) != "a\n" {
		t.Fatalf("%q", body)
	}
}

func TestASiblingLockSerializesWithItsNativeWriter(t *testing.T) {
	dir, native := fixture(t)
	document, err := native.WithSiblingLock(".ops.toml.lock")
	if err != nil {
		t.Fatal(err)
	}
	if err := document.Update(t.Context(), replace("a\n")); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".ops.toml.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if info, _ := lock.Stat(); info.Mode().Perm() != 0600 {
		t.Fatalf("lock mode %o", info.Mode().Perm())
	}
	if acquired, err := sys.TryLockExclusive(lock); !acquired || err != nil {
		t.Fatal(acquired, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	var state *Error
	if err := document.Update(ctx, replace("b\n")); !errors.As(err, &state) || !state.Timeout {
		t.Fatal(err)
	}
	lock.Close()
	// A writer that skipped the lock between read and rename is refused.
	err = document.Update(t.Context(), func(current []byte) ([]byte, error) {
		os.WriteFile(filepath.Join(dir, "ops.toml"), []byte("other\n"), 0600)
		return []byte("mine\n"), nil
	})
	if err == nil || !strings.HasSuffix(err.Error(), "document changed during the edit; retry") {
		t.Fatal(err)
	}
	if body, _ := document.Read(); string(body) != "other\n" {
		t.Fatalf("%q", body)
	}
	if _, err := native.WithSiblingLock("../x"); err == nil {
		t.Fatal("path admitted as a lock name")
	}
}

func TestAFixedPublishModeReplacesTheCurrentMode(t *testing.T) {
	dir, document := fixture(t)
	path := filepath.Join(dir, "ops.toml")
	os.WriteFile(path, []byte("a\n"), 0o644)
	os.Chmod(path, 0o644)
	document.PublishMode = 0o600
	if err := document.Update(t.Context(), func(current []byte) ([]byte, error) { return current, nil }); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Fatalf("an unchanged document changed mode: %o", info.Mode().Perm())
	}
	if err := document.Update(t.Context(), replace("b\n")); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("published mode %o", info.Mode().Perm())
	}
}
