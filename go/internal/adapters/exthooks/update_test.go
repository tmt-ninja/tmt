package exthooks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestConsentUpdateUsesNativeLockAndWithdrawsOnlyTheNamedHook(t *testing.T) {
	root, runner, bin := updateFixture(t)
	ctx := t.Context()
	if changed, err := Disable(ctx, root, "one"); changed || err != nil {
		t.Fatalf("disable absent hook = %t, %v", changed, err)
	}
	if _, err := os.Stat(root.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disable created the root: %v", err)
	}
	core := filepath.Join(bin, "core")
	results := make(chan error, 2)
	for _, name := range []string{"two", "one"} {
		go func() {
			_, err := Enable(ctx, runner, root, name, bin, core)
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	consents, err := List(root)
	if err != nil || len(consents) != 2 || consents[0].Name != "one" || consents[1].Name != "two" {
		t.Fatalf("concurrent enable inventory = %+v, %v", consents, err)
	}
	path := filepath.Join(root.Dir, consentName)
	lockPath := nativeConsentLockPath(t, root)
	lock, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if acquired, err := sys.TryLockExclusive(lock); !acquired || err != nil {
		t.Fatalf("acquire native document lock = %t, %v", acquired, err)
	}
	before := readUpdateFixture(t, path)
	waiting, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if changed, err := Disable(waiting, root, "one"); changed || err == nil {
		t.Fatalf("disable under native lock = %t, %v", changed, err)
	}
	if !bytes.Equal(readUpdateFixture(t, path), before) {
		t.Fatal("lock contention changed consent")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(root.Dir, consentStage)
	if err := os.WriteFile(stage, []byte("interrupted publication"), 0600); err != nil {
		t.Fatal(err)
	}
	if changed, err := Disable(ctx, root, "one"); !changed || err != nil {
		t.Fatalf("disable named hook = %t, %v", changed, err)
	}
	remaining, err := List(root)
	if err != nil || len(remaining) != 1 || remaining[0].Name != consents[1].Name ||
		!slices.Equal(remaining[0].Capabilities, consents[1].Capabilities) ||
		remaining[0].Fingerprint != consents[1].Fingerprint {
		t.Fatalf("neighbor consent changed: %+v, %v", remaining, err)
	}
	if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("native staging was not removed: %v", err)
	}
	unchanged := readUpdateFixture(t, path)
	if changed, err := Disable(ctx, root, "one"); changed || err != nil {
		t.Fatalf("disable already absent hook = %t, %v", changed, err)
	}
	if !bytes.Equal(readUpdateFixture(t, path), unchanged) {
		t.Fatal("no-op disable edited consent")
	}
	if changed, err := Disable(ctx, root, "two"); !changed || err != nil {
		t.Fatalf("disable last hook = %t, %v", changed, err)
	}
	if got := readUpdateFixture(t, path); string(got) != "{\n  \"version\": 1,\n  \"extensions\": []\n}" {
		t.Fatalf("empty native consent document = %q", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("consent mode = %o", info.Mode().Perm())
	}
}

func TestConsentUpdateRefusesWrongModeAndForeignStaging(t *testing.T) {
	root, runner, bin := updateFixture(t)
	if _, err := Enable(t.Context(), runner, root, "one", bin, filepath.Join(bin, "core")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root.Dir, consentName)
	before := readUpdateFixture(t, path)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if changed, err := Disable(t.Context(), root, "one"); changed || err == nil {
		t.Fatalf("disable with non-private consent = %t, %v", changed, err)
	}
	if !bytes.Equal(readUpdateFixture(t, path), before) {
		t.Fatal("refusal edited consent")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(bin, "foreign")
	if err := os.WriteFile(outside, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(root.Dir, consentStage)
	if err := os.Symlink(outside, stage); err != nil {
		t.Fatal(err)
	}
	if changed, err := Disable(t.Context(), root, "one"); changed || err == nil {
		t.Fatalf("disable with foreign staging = %t, %v", changed, err)
	}
	if link, err := os.Readlink(stage); err != nil || link != outside {
		t.Fatalf("foreign staging was replaced: %q, %v", link, err)
	}
	if string(readUpdateFixture(t, outside)) != "keep" || !bytes.Equal(readUpdateFixture(t, path), before) {
		t.Fatal("publication touched foreign staging or current consent")
	}
}

func updateFixture(t *testing.T) (home.Root, ports.Process, string) {
	t.Helper()
	bin := t.TempDir()
	root := home.Root{Dir: filepath.Join(t.TempDir(), "state")}
	for _, name := range []string{"one", "two"} {
		if err := os.WriteFile(filepath.Join(bin, "tmt-"+name), []byte(name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	runner := probeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{Stdout: []byte("TMT-HOOKS/1\nlifecycle_observations_v1\n")}, nil
	})
	return root, runner, bin
}

func nativeConsentLockPath(t *testing.T, root home.Root) string {
	t.Helper()
	info, err := sys.FingerprintPath(root.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root.Dir, "document-locks", fmt.Sprintf("%016x-%016x.lock", info.Device, info.Inode))
}

func readUpdateFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
