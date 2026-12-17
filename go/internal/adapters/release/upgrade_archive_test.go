//go:build releaseproof && nativecompat && !trial

package release_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	corehome "github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func checked[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func requireAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected absence of %s, got %v", path, err)
	}
}

func TestRealArchiveUpgrade(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Fatal("release acceptance requires hosted installation isolation")
	}
	ctx := t.Context()
	root := checked(filepath.EvalSymlinks(t.TempDir()))
	home, data, prefix := filepath.Join(root, "home"), filepath.Join(root, "state"), filepath.Join(root, "prefix")
	empty := filepath.Join(root, "empty")
	for _, dir := range []string{home, data, empty} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + home, "TMT_HOME=" + data, "TMUX_TMPDIR=" + root, "LANG=C", "PATH=" + empty}
	run := func(exe string, args ...string) []byte {
		t.Helper()
		result, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: exe, Args: args, Dir: root, Env: env, Timeout: 20 * time.Second, MaxOut: 4 << 20})
		if err != nil || result.ExitCode != 0 || result.Truncated {
			t.Fatalf("%v: %v status %d %s", args, err, result.ExitCode, result.Stderr)
		}
		return result.Stdout
	}
	target := os.Getenv("TMT_UPGRADE_TARGET")
	oldArchive, oldManifest := os.Getenv("TMT_UPGRADE_OLD_ARCHIVE"), os.Getenv("TMT_UPGRADE_OLD_MANIFEST")
	manifest := checked(os.ReadFile(os.Getenv("TMT_UPGRADE_NEW_MANIFEST")))
	archive := checked(os.ReadFile(os.Getenv("TMT_UPGRADE_NEW_ARCHIVE")))
	_, oldVersion, err := release.SelectNativeCLIArchive(checked(os.ReadFile(oldManifest)), target)
	if err != nil {
		t.Fatal(err)
	}
	_, version, err := release.SelectNativeCLIArchive(manifest, target)
	if err != nil {
		t.Fatal(err)
	}
	before, after := checked(release.ParseSemanticVersion(oldVersion)), checked(release.ParseSemanticVersion(version))
	channel := release.NativeAlpha
	if release.NativeStable.Accepts(before) {
		channel = release.NativeStable
	}
	if after.Precedence(before) <= 0 || !channel.Accepts(after) {
		t.Fatalf("invalid upgrade %s -> %s", oldVersion, version)
	}
	initial := checked(install.InstallOfflineCLI(ctx, oldArchive, oldManifest, prefix, target, channel, false, false))
	current := checked(install.ReadNativeInstallation(initial.Executable))
	old := current.Executable()
	checkVersion := func(exe, want string) {
		if got := strings.TrimSpace(string(run(exe, "--version"))); got != want {
			t.Fatalf("version %q, want %q", got, want)
		}
	}
	checkVersion(old, oldVersion)
	oldSkill := run(old, "learn", "--skill")
	oldName := archiveSkillName(t, oldSkill)
	roots := []string{filepath.Join(home, "first-skills"), filepath.Join(home, "second-skills")}
	for _, dir := range roots {
		run(old, "install", "--dir", dir)
		if !bytes.Equal(checked(os.ReadFile(filepath.Join(dir, oldName, "SKILL.md"))), oldSkill) {
			t.Fatal("initial skill bytes")
		}
	}
	selection := checked(release.SelectNativeUpgrade(current.State(), channel, version, false))
	source := release.ArchiveSource(t, version, target, manifest, archive)
	metadata := checked(source.Metadata(ctx, channel, version, target))
	candidate := checked(source.Acquire(ctx, metadata, nil))
	if bytes.Equal(checked(os.ReadFile(old)), candidate.Executable()) {
		t.Fatal("same executable across versions")
	}
	activation := checked(install.ActivateNativeHandoff(ctx, process.Runner{}, env, corehome.Root{}, current, selection, candidate, nil))
	active := checked(install.ReadNativeInstallation(initial.Executable))
	if !activation.Changed || activation.State.Version != version || active.State().Version != version || active.Target() != target || activation.ActiveExecutable != active.Executable() {
		t.Fatal("candidate not activated")
	}
	exe := active.Executable()
	checkVersion(exe, version)
	var receipt struct {
		Source struct {
			ID     uint64 `json:"release_id"`
			Digest string `json:"manifest_sha256"`
		} `json:"source"`
	}
	if err := json.Unmarshal(checked(os.ReadFile(filepath.Join(filepath.Dir(exe), "receipt.json"))), &receipt); err != nil || receipt.Source.ID != 9001 || receipt.Source.Digest != fmt.Sprintf("%x", sha256.Sum256(manifest)) {
		t.Fatalf("invalid active provenance %+v (%v)", receipt, err)
	}
	for _, entry := range checked(os.ReadDir(filepath.Join(prefix, "lib", "tmt"))) {
		if strings.HasPrefix(entry.Name(), ".download-") {
			t.Fatal("download residue")
		}
	}
	newSkill := run(exe, "learn", "--skill")
	if archiveSkillName(t, newSkill) != "tmt" || !bytes.Equal(checked(os.ReadFile(filepath.Join(roots[0], oldName, "SKILL.md"))), oldSkill) {
		t.Fatal("unexpected skill before refresh")
	}
	if oldName != "tmt" {
		run(exe, "install", "--dir", roots[1])
	}
	conflict := filepath.Join(roots[1], "tmt")
	if checked(os.Lstat(conflict)).Mode()&os.ModeSymlink == 0 {
		t.Fatal("expected managed link")
	}
	if err := os.Remove(conflict); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(conflict, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conflict, "SKILL.md"), append(bytes.Clone(oldSkill), []byte("\nuser conflict\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	var link string
	for pass := 0; pass < 2; pass++ {
		var doc struct {
			install.GuidanceRefresh
			Error any `json:"error"`
		}
		if err := json.Unmarshal(run(exe, "__native-refresh-skills", "--json"), &doc); err != nil || doc.Error != nil || doc.Conflicts == nil || len(doc.Conflicts) > 0 {
			t.Fatalf("skill refresh: %+v %v", doc, err)
		}
		seen := map[string]bool{}
		for _, row := range doc.Refreshed {
			if pass == 1 && row.Changed {
				t.Fatalf("non-idempotent refresh %s", row.Target)
			}
			seen[row.Target] = true
		}
		for _, dir := range roots {
			dst := filepath.Join(dir, "tmt")
			if link == "" {
				link = checked(os.Readlink(dst))
			}
			if !seen[dst] || checked(os.Readlink(dst)) != link || !bytes.Equal(checked(os.ReadFile(filepath.Join(dst, "SKILL.md"))), newSkill) {
				t.Fatalf("wrong skill at %s", dst)
			}
			if oldName != "tmt" {
				requireAbsent(t, filepath.Join(dir, oldName))
			}
		}
		requireAbsent(t, filepath.Join(home, ".tmt-skill-backups"))
		checkVersion(old, oldVersion)
	}
	for _, db := range []string{"tmt.db", "tmux-team.db"} {
		requireAbsent(t, filepath.Join(data, db))
	}
	if bytes.Equal(oldSkill, newSkill) {
		t.Log("skill-content transition: skipped (old and candidate text are identical); candidate-byte equality, bundled replacement and idempotence passed")
	} else {
		t.Log("skill-content transition: passed (old and candidate text differ)")
	}
}

func archiveSkillName(t *testing.T, body []byte) string {
	t.Helper()
	text, ok := strings.CutPrefix(string(body), "---\n")
	header, _, closed := strings.Cut(text, "\n---\n")
	if ok && closed {
		for _, line := range strings.Split(header, "\n") {
			if name, found := strings.CutPrefix(line, "name: "); found && (name == "tmt" || name == "tmux-team") {
				return name
			}
		}
	}
	t.Fatal("unexpected CLI skill header")
	return ""
}
