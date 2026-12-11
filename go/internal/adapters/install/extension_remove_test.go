//go:build darwin || linux

package install

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestDeactivateExtensionPreservesVerifiedRelease(t *testing.T) {
	const product, binary = "ops", "tmt-ops"
	if flavor.Trial {
		// A linked prefix would fail layout inspection if the trial gate came later.
		prefix := filepath.Join(t.TempDir(), "prefix")
		if err := os.Symlink("missing", prefix); err != nil {
			t.Fatal(err)
		}
		if changed, err := DeactivateExtension(t.Context(), product, prefix); changed || !errors.Is(err, ErrTrialInstallation) {
			t.Fatalf("trial deactivation = %v (%v)", changed, err)
		}
		return
	}
	world := t.TempDir()
	archive, manifest := writeExtensionInstallInputs(t, world, binary)
	absent := filepath.Join(world, "absent")
	if changed, err := DeactivateExtension(t.Context(), product, absent); changed || err != nil {
		t.Fatalf("absent prefix = %v (%v)", changed, err)
	}
	if _, err := os.Lstat(absent); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("absent prefix was created (%v)", err)
	}
	if err := os.Mkdir(filepath.Join(world, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(world, "bin", binary)
	if err := os.WriteFile(foreign, []byte("private unmanaged command"), 0700); err != nil {
		t.Fatal(err)
	}
	if changed, err := DeactivateExtension(t.Context(), product, world); changed || err == nil || !strings.Contains(err.Error(), "Unmanaged tmt-ops command") {
		t.Fatalf("unmanaged command without namespace = %v (%v)", changed, err)
	}

	empty := filepath.Join(world, "empty-prefix")
	if err := os.MkdirAll(filepath.Join(empty, "lib", binary), 0700); err != nil {
		t.Fatal(err)
	}
	beforeEmpty := snapshotExtensionPrefix(t, empty)
	if changed, err := DeactivateExtension(t.Context(), product, empty); changed || err != nil ||
		!reflect.DeepEqual(beforeEmpty, snapshotExtensionPrefix(t, empty)) {
		t.Fatalf("empty slot = %v (%v)", changed, err)
	}

	for _, tc := range []struct {
		name, refusal string
	}{
		{name: "active"},
		{name: "missing command"},
		{name: "foreign command", refusal: "Refusing to replace"},
		{name: "foreign current", refusal: "Native current pointer is not an owned release"},
		{name: "damaged payload", refusal: "Installed release file has changed"},
		{name: "contended lock", refusal: "another installer may be running"},
		{name: "missing lock", refusal: "install.lock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix := filepath.Join(world, tc.name, "prefix")
			if _, err := InstallLocalExtension(t.Context(), product, prefix, archive, manifest, release.NativeAlpha, "1.2.3", nil); err != nil {
				t.Fatal(err)
			}
			command := filepath.Join(prefix, "bin", binary)
			control := filepath.Join(prefix, "lib", binary)
			pointer := filepath.Join(control, "current")
			switch tc.name {
			case "missing command", "foreign command":
				if err := os.Remove(command); err != nil {
					t.Fatal(err)
				}
				if tc.name == "foreign command" {
					if err := os.WriteFile(command, []byte("private unmanaged command"), 0700); err != nil {
						t.Fatal(err)
					}
				}
			case "foreign current":
				if err := os.Remove(pointer); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("releases/foreign", pointer); err != nil {
					t.Fatal(err)
				}
			case "damaged payload":
				if err := os.WriteFile(filepath.Join(pointer, binary), []byte("damaged"), 0755); err != nil {
					t.Fatal(err)
				}
			case "contended lock":
				dir, err := os.Open(control)
				if err != nil {
					t.Fatal(err)
				}
				defer dir.Close()
				lock, err := lockNativeInstallation(dir, os.O_RDWR)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			case "missing lock":
				if err := os.Remove(filepath.Join(control, "install.lock")); err != nil {
					t.Fatal(err)
				}
			}
			before := snapshotExtensionPrefix(t, prefix)
			changed, err := DeactivateExtension(t.Context(), product, prefix)
			if tc.refusal != "" {
				if changed || err == nil || !strings.Contains(err.Error(), tc.refusal) || !reflect.DeepEqual(before, snapshotExtensionPrefix(t, prefix)) {
					t.Fatalf("deactivation refusal = %v (%v), want %q and unchanged prefix", changed, err, tc.refusal)
				}
				return
			}
			if !changed || err != nil {
				t.Fatalf("deactivation = %v (%v)", changed, err)
			}
			assertOnlyExtensionActivationRemoved(t, prefix, binary, before)
			after := snapshotExtensionPrefix(t, prefix)
			if changed, err := DeactivateExtension(t.Context(), product, prefix); changed || err != nil || !reflect.DeepEqual(after, snapshotExtensionPrefix(t, prefix)) {
				t.Fatalf("repeat deactivation = %v (%v)", changed, err)
			}
		})
	}
}

func TestUnlinkExtensionLinkRefusesReplacedEntries(t *testing.T) {
	for _, tc := range []struct {
		name, target, replacement string
	}{
		{name: "command replaced by same target link", target: "../lib/tmt-ops/current/tmt-ops", replacement: "../lib/tmt-ops/current/tmt-ops"},
		{name: "current replaced by different target", target: "releases/before", replacement: "releases/after"},
		{name: "command replaced by regular file", target: "../lib/tmt-ops/current/tmt-ops"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			dir, err := root.Open(".")
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			const leaf = "link"
			if err := root.Symlink(tc.target, leaf); err != nil {
				t.Fatal(err)
			}
			info, err := root.Lstat(leaf)
			if err != nil {
				t.Fatal(err)
			}
			// Keep the original inode allocated while replacing its name.
			if err := root.Rename(leaf, "held"); err != nil {
				t.Fatal(err)
			}
			if tc.replacement != "" {
				if err := root.Symlink(tc.replacement, leaf); err != nil {
					t.Fatal(err)
				}
			} else if err := root.WriteFile(leaf, []byte("private replacement"), 0600); err != nil {
				t.Fatal(err)
			}
			before := snapshotExtensionPrefix(t, root.Name())
			if err := unlinkExtensionLink(root, dir, leaf, tc.target, info); !errors.Is(err, errNativeReleaseChanged) ||
				!reflect.DeepEqual(before, snapshotExtensionPrefix(t, root.Name())) {
				t.Fatalf("substituted entry was not preserved (%v)", err)
			}
		})
	}
}

func TestDeactivateExtensionMatchesNative(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("no explicit native tmt parity executable")
	}
	const product, binary = "ops", "tmt-ops"
	world := t.TempDir()
	archive, manifest := writeExtensionInstallInputs(t, world, binary)
	prefix := filepath.Join(world, "native-prefix")
	spec := ports.ProcessSpec{
		Path: native, Dir: world, Timeout: 8 * time.Second, MaxOut: 32 << 10,
		Env: []string{"HOME=" + filepath.Join(world, "home"), "TMT_HOME=" + filepath.Join(world, "core"),
			"TMT_GO_HOME=" + filepath.Join(world, "go"), "TMUX_TMPDIR=" + filepath.Join(world, "tmux")},
	}
	spec.Args = []string{"extension", "install", product, "--prefix", prefix, "--archive", archive, "--manifest", manifest, "--yes", "--json"}
	out, err := clitest.RunSpec(t.Context(), spec)
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("install native removal fixture: %d %s %s (%v)", out.ExitCode, out.Stdout, out.Stderr, err)
	}
	before := snapshotExtensionPrefix(t, prefix)
	spec.Args = []string{"extension", "rm", product, "--prefix", prefix, "--yes", "--json"}
	for _, wantChanged := range []bool{true, false} {
		var report struct {
			Changed *bool
		}
		out, err := clitest.RunSpec(t.Context(), spec)
		if err != nil || out.ExitCode != 0 || json.Unmarshal(out.Stdout, &report) != nil || report.Changed == nil || *report.Changed != wantChanged {
			t.Fatalf("native remove, want changed=%v: %d %s %s (%v)", wantChanged, out.ExitCode, out.Stdout, out.Stderr, err)
		}
	}
	assertOnlyExtensionActivationRemoved(t, prefix, binary, before)
}

func assertOnlyExtensionActivationRemoved(t *testing.T, prefix, binary string, before map[string]extensionPrefixEntry) {
	t.Helper()
	bin, control := filepath.Join(prefix, "bin"), filepath.Join(prefix, "lib", binary)
	after := snapshotExtensionPrefix(t, prefix)
	for _, path := range []string{filepath.Join(bin, binary), filepath.Join(control, "current")} {
		if _, exists := after[path]; exists {
			t.Fatalf("activation entry remains at %s", path)
		}
		delete(before, path)
	}
	for _, directory := range []string{bin, control} {
		info := after[directory]
		info.modified = before[directory].modified
		after[directory] = info
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatal("deactivation changed retained prefix entries")
	}
}

func writeExtensionInstallInputs(t *testing.T, world, binary string, skillFiles ...extensionArchiveTestEntry) (string, string) {
	t.Helper()
	return writeExtensionArchiveInputs(t, world, binary, "#!/bin/sh\nexit 42\n", skillFiles...)
}

func writeExtensionArchiveInputs(t *testing.T, world, binary, executable string, skillFiles ...extensionArchiveTestEntry) (string, string) {
	t.Helper()
	return writeVersionedExtensionInputs(t, world, binary, "1.2.3-alpha.4", executable, skillFiles...)
}

func writeVersionedExtensionInputs(t *testing.T, world, binary, version, executable string, skillFiles ...extensionArchiveTestEntry) (string, string) {
	t.Helper()
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported removal fixture target")
	}
	root := binary + "-" + target
	var entries []extensionArchiveTestEntry
	var assets []map[string]string
	for _, leaf := range extensionRequiredFiles(binary) {
		entry := extensionArchiveTestEntry{name: leaf, body: "private fixture bytes", mode: 0644}
		if leaf == binary {
			entry.body, entry.mode = executable, 0755
		}
		entries = append(entries, entry)
		assets = append(assets, map[string]string{"path": leaf})
	}
	if len(skillFiles) != 0 {
		entries = append(entries, skillFiles...)
		assets = append(assets, map[string]string{"path": "skills"})
	}
	payload := writeExtensionArchiveFixture(t, root, entries)
	name := root + ".tar.gz"
	body, err := json.Marshal(map[string]any{
		"artifacts": map[string]any{name: map[string]any{"kind": "executable-zip", "name": name, "target_triples": []string{target},
			"checksums": map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(payload))}, "assets": assets}},
		"releases": []map[string]any{{"app_name": binary, "app_version": version, "artifacts": []string{name}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	archive, manifest := filepath.Join(world, name), filepath.Join(world, "manifest.json")
	for path, content := range map[string][]byte{archive: payload, manifest: body} {
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return archive, manifest
}
