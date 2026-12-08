package install

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// stageUninstallRelease writes one verified CLI release under namespace and
// selects it, as an installer left it.
func stageUninstallRelease(t *testing.T, prefix, namespace, id string) {
	t.Helper()
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("no native target for this platform")
	}
	directory := filepath.Join(prefix, "lib", namespace, "releases", id)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	receipt := nativeInstallReceipt{
		SchemaVersion: 1, ReleaseID: id, Prefix: prefix, Version: "1.2.3-alpha.4", Channel: release.NativeAlpha,
		Archive: "tmt-cli-" + target + ".tar.gz", ArchiveSHA256: strings.Repeat("0", 64),
		Target: target, FileSHA256: map[string]string{}, Source: []byte(`"local-archive"`), PinnedVersion: []byte("null"),
	}
	for name, mode := range map[string]os.FileMode{"tmt": 0755, "LICENSE": 0644, "NATIVE-INSTALL.md": 0644, "THIRD-PARTY-NOTICES.txt": 0644} {
		body := []byte("fixture " + name)
		if name == "tmt" && namespace == "tmt" {
			// The current layout's reader admits only a Go executable.
			buildNativeManagedFixture(t, filepath.Join(directory, name), receipt.Version)
			built, err := os.ReadFile(filepath.Join(directory, name))
			if err != nil {
				t.Fatal(err)
			}
			body = built
		} else if err := os.WriteFile(filepath.Join(directory, name), body, mode); err != nil {
			t.Fatal(err)
		}
		receipt.FileSHA256[name] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, nativeReceiptName), body, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", id), filepath.Join(prefix, "lib", namespace, "current")); err != nil {
		t.Fatal(err)
	}
}

// Native's uninstall of the CLI (native_install/remove.rs): a command link
// is TMT's when it is the managed target or the former one (:131-137),
// whether or not the installation behind it is still there (:169-171), and a
// verified former installation under lib/tmux-team is removed too (:9-58,
// listed after the current one). A lib/tmux-team that is not a verified
// installation refuses the whole uninstall (Layout::existing_former and
// "Former product has no verified activation."): nothing is listed.
func TestNativeUninstallPlanCoversTheFormerLayoutAsNative(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("the merged build owns the shared prefix")
	}
	const current, former = "b28484aa-b05d-45ed-a4da-915f7d943cc6", "0c3d2a54-7e0f-4c0b-9d6e-0d2a4f6f1b11"
	managedTarget, formerTarget := nativeManagedLinkTarget(), nativeFormerLinkTarget()
	type entry = NativeUninstallEntry
	for _, row := range []struct {
		name     string
		stage    func(t *testing.T, prefix string)
		links    map[string]string
		want     func(prefix string) []entry
		refused  bool
		sentence string
	}{
		{name: "only the former installation",
			stage: func(t *testing.T, prefix string) { stageUninstallRelease(t, prefix, "tmux-team", former) },
			links: map[string]string{"tmt": formerTarget, "tmux-team": formerTarget},
			want: func(prefix string) []entry {
				return []entry{{filepath.Join(prefix, "bin", "tmt"), "command"}, {filepath.Join(prefix, "bin", "tmux-team"), "command"},
					{filepath.Join(prefix, "lib", "tmux-team"), "files"}}
			}},
		{name: "a moved installation with its former one retained",
			stage: func(t *testing.T, prefix string) {
				stageUninstallRelease(t, prefix, "tmt", current)
				stageUninstallRelease(t, prefix, "tmux-team", former)
			},
			links: map[string]string{"tmt": managedTarget, "tmux-team": managedTarget},
			want: func(prefix string) []entry {
				return []entry{{filepath.Join(prefix, "bin", "tmt"), "command"}, {filepath.Join(prefix, "bin", "tmux-team"), "command"},
					{filepath.Join(prefix, "lib", "tmt"), "files"}, {filepath.Join(prefix, "lib", "tmux-team"), "files"}}
			}},
		{name: "managed links whose installation is gone",
			stage: func(t *testing.T, prefix string) {},
			links: map[string]string{"tmt": managedTarget, "tmux-team": formerTarget},
			want: func(prefix string) []entry {
				return []entry{{filepath.Join(prefix, "bin", "tmt"), "command"}, {filepath.Join(prefix, "bin", "tmux-team"), "command"}}
			}},
		{name: "a lib/tmux-team that only has the name",
			stage: func(t *testing.T, prefix string) {
				if err := os.MkdirAll(filepath.Join(prefix, "lib", "tmux-team"), 0700); err != nil {
					t.Fatal(err)
				}
			},
			links: map[string]string{}, refused: true, sentence: "No such file or directory (os error 2)"},
		{name: "a lib/tmux-team with releases and no activation",
			stage: func(t *testing.T, prefix string) {
				if err := os.MkdirAll(filepath.Join(prefix, "lib", "tmux-team", "releases"), 0700); err != nil {
					t.Fatal(err)
				}
			},
			links: map[string]string{}, refused: true, sentence: "Former product has no verified activation."},
		{name: "a current that is not a link",
			stage: func(t *testing.T, prefix string) {
				root := filepath.Join(prefix, "lib", "tmux-team")
				if err := os.MkdirAll(filepath.Join(root, "releases"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(root, "current"), 0700); err != nil {
					t.Fatal(err)
				}
			},
			links: map[string]string{}, refused: true, sentence: "Invalid argument (os error 22)"},
		{name: "a current that points outside releases",
			stage: func(t *testing.T, prefix string) {
				root := filepath.Join(prefix, "lib", "tmux-team")
				if err := os.MkdirAll(filepath.Join(root, "releases"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("elsewhere", filepath.Join(root, "current")); err != nil {
					t.Fatal(err)
				}
			},
			links: map[string]string{}, refused: true, sentence: "Native current pointer is not an owned release."},
		{name: "a current whose release is gone",
			stage: func(t *testing.T, prefix string) {
				root := filepath.Join(prefix, "lib", "tmux-team")
				if err := os.MkdirAll(filepath.Join(root, "releases"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join("releases", former), filepath.Join(root, "current")); err != nil {
					t.Fatal(err)
				}
			},
			links: map[string]string{}, refused: true, sentence: "No such file or directory (os error 2)"},
		{name: "a current whose release is a file",
			stage: func(t *testing.T, prefix string) {
				root := filepath.Join(prefix, "lib", "tmux-team")
				if err := os.MkdirAll(filepath.Join(root, "releases"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "releases", former), nil, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join("releases", former), filepath.Join(root, "current")); err != nil {
					t.Fatal(err)
				}
			},
			links: map[string]string{}, refused: true, sentence: "Native current release is not a real directory."},
		{name: "a lib/tmux-team that links to another prefix's verified former installation",
			stage: func(t *testing.T, prefix string) {
				other, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(other, "bin"), 0700); err != nil {
					t.Fatal(err)
				}
				stageUninstallRelease(t, other, "tmux-team", former)
				if err := os.MkdirAll(filepath.Join(prefix, "lib"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(other, "lib", "tmux-team"), filepath.Join(prefix, "lib", "tmux-team")); err != nil {
					t.Fatal(err)
				}
			},
			links: map[string]string{}, refused: true, sentence: "Native installation directory is occupied by another entry."},
	} {
		t.Run(row.name, func(t *testing.T) {
			prefix, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0700); err != nil {
				t.Fatal(err)
			}
			row.stage(t, prefix)
			for name, target := range row.links {
				if err := os.Symlink(target, filepath.Join(prefix, "bin", name)); err != nil {
					t.Fatal(err)
				}
			}
			before := snapshotNativeInspection(t, prefix)
			plan, err := PlanNativeUninstall(filepath.Join(prefix, "absent"), prefix, t.TempDir(), home.Root{Dir: filepath.Join(t.TempDir(), "tmt")}, false)
			// Native's plan takes the former namespace's install lock, which
			// creates install.lock there; nothing else may change.
			after := snapshotNativeInspection(t, prefix)
			delete(after, filepath.Join(prefix, "lib", "tmux-team", "install.lock"))
			delete(after, filepath.Join("lib", "tmux-team", "install.lock"))
			if len(after) != len(before) {
				t.Fatalf("planning changed the prefix: %d entries, then %d", len(before), len(after))
			}
			if row.refused {
				if err == nil || err.Error() != row.sentence || len(plan.Entries) != 0 {
					t.Fatalf("an unverified former directory: %v, want %q; entries %+v", err, row.sentence, plan.Entries)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []entry
			for _, item := range plan.Entries {
				if strings.HasPrefix(item.Path, prefix+string(filepath.Separator)) {
					got = append(got, item)
				}
			}
			want := row.want(prefix)
			if len(got) != len(want) {
				t.Fatalf("entries = %+v\nwant %+v\nkept %+v", got, want, plan.Kept)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("entries = %+v\nwant %+v", got, want)
				}
			}
			for _, kept := range plan.Kept {
				if strings.HasPrefix(kept.Path, prefix) {
					t.Fatalf("kept %+v", kept)
				}
			}
		})
	}
}
