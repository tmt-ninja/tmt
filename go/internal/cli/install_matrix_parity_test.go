package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativeguidance"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// installMatrixProviders is native's registered provider order.
var installMatrixProviders = []string{"claude", "codex", "gemini", "agy", "pi", "opencode", "muse", "cursor-agent"}

// TestInstallProviderMatrixMatchesNative pairs the install command per
// provider, in human and in JSON form, each form in its own fresh world:
// install <provider>, its repeat (current), install <provider> --force, an
// unknown provider, a bare install, then an upper-case provider and an
// upper-case HERDR. Every row compares the status,
// stdout and stderr, and the provider tree written so far (paths, modes,
// bytes and link targets). Only the world root is masked. Pi's extension
// consent is unanswered (no --yes, no terminal), so both runtimes skip it.
// After each arm the real home's guidance targets must be unchanged: the
// isolation is proved, not assumed.
func TestInstallProviderMatrixMatchesNative(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	if !flavor.NativeCompatible {
		t.Skip("shared installation targets require merged nativecompat")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	before := realGuidanceSnapshot(realHome)
	type row struct{ label, status, stdout, stderr, tree string }
	type run func(args []string) (int, string, string)
	sequence := func(t *testing.T, world string, json bool, invoke run) []row {
		t.Helper()
		var rows []row
		step := func(args ...string) {
			if json {
				args = append(args, "--json")
			}
			status, stdout, stderr := invoke(args)
			mask := strings.NewReplacer(world, "<world>")
			rows = append(rows, row{strings.Join(args, " "), fmt.Sprint(status), mask.Replace(stdout),
				mask.Replace(stderr), installMatrixTree(t, world)})
		}
		for _, provider := range installMatrixProviders {
			step("install", provider)
			step("install", provider)
			step("install", provider, "--force")
		}
		step("install", "no-such-provider")
		step("install")
		// The operand keeps its typed case: a provider and "all" match without
		// case, and only the exact word herdr selects the back key.
		step("install", "CLAUDE")
		step("install", "HERDR")
		return rows
	}
	results := map[string]map[bool][]row{"go": {}, "native": {}}
	for _, json := range []bool{false, true} {
		world := t.TempDir()
		for name, value := range installProviderFixture(t, world) {
			t.Setenv(name, value)
		}
		t.Setenv(flavor.EnvHome, filepath.Join(world, "state"))
		t.Setenv("TMT_GO_HOME", filepath.Join(world, "state-go"))
		results["go"][json] = sequence(t, world, json, func(args []string) (int, string, string) {
			var stdout, stderr bytes.Buffer
			status := systemApplication().run(t.Context(), args, &stdout, &stderr)
			return status, stdout.String(), stderr.String()
		})
	}
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the Go arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		for _, item := range results["go"][false] {
			t.Logf("go: %s -> %s %q %q", item.label, item.status, item.stdout, item.stderr)
		}
		return
	}
	for _, json := range []bool{false, true} {
		world := t.TempDir()
		env := tmuxtest.GuardEnv()
		for name, value := range installProviderFixture(t, world) {
			env = append(env, name+"="+value)
		}
		env = append(env, "TMT_GO_HOME="+filepath.Join(world, "state-go"))
		results["native"][json] = sequence(t, world, json, func(args []string) (int, string, string) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, native, args...)
			cmd.Dir, cmd.Env = world, env
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := clitest.Run(cmd)
			status := 0
			if exit, ok := err.(*exec.ExitError); ok {
				status = exit.ExitCode()
			} else if err != nil {
				t.Fatalf("native %v: %v", args, err)
			}
			return status, stdout.String(), stderr.String()
		})
	}
	if after := realGuidanceSnapshot(realHome); after != before {
		t.Fatalf("the native arm changed the real home's guidance targets:\nbefore %s\nafter  %s", before, after)
	}
	guidance := nativeguidance.Replacer(t, native)
	for _, json := range []bool{false, true} {
		goRows, nativeRows := results["go"][json], results["native"][json]
		for i := range nativeRows {
			// The skills tree is the guidance's source of truth; the rest is native's.
			row := &nativeRows[i]
			row.stdout, row.stderr, row.tree = guidance.Replace(row.stdout), guidance.Replace(row.stderr), guidance.Replace(row.tree)
		}
		for i := range goRows {
			if goRows[i] != nativeRows[i] {
				t.Errorf("%s (json=%t) differs\n    go: %+v\nnative: %+v", goRows[i].label, json, goRows[i], nativeRows[i])
			}
		}
	}
}

// installMatrixTree lists every provider-side path in the world with its
// mode, a digest of its bytes or its link target. The data roots ("state",
// or "home/state" when the store must live in HOME) hold runtime-private
// store files and are left out.
func installMatrixTree(t *testing.T, world string, masks ...string) string {
	t.Helper()
	// Each install draws a random release id, the name of its directory
	// under a product's releases/ (kept after its current link goes). Only
	// those names are masked, in paths, link targets and contents, so any
	// other id still differs. The masks apply before sorting, so a masked
	// settings backup name sorts the same in both runtimes.
	masks = slices.Clone(masks)
	if err := filepath.WalkDir(world, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() || filepath.Base(filepath.Dir(path)) != "releases" ||
			filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path)))) != "lib" {
			return err
		}
		masks = append(masks, entry.Name(), "<release>")
		return filepath.SkipDir
	}); err != nil {
		t.Fatal(err)
	}
	mask := strings.NewReplacer(append(slices.Clone(masks), world, "<world>")...)
	var lines []string
	err := filepath.WalkDir(world, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(world, path)
		if relative == "state" || strings.HasPrefix(relative, "state-") || relative == "home/state" || strings.HasPrefix(relative, "home/state-") {
			return filepath.SkipDir
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		line := relative + " " + info.Mode().String()
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			line += " -> " + strings.ReplaceAll(target, world, "<world>")
		case info.Mode().IsRegular():
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			line += fmt.Sprintf(" %x", sha256.Sum256([]byte(mask.Replace(string(body)))))
		}
		lines = append(lines, settingsBackupName.ReplaceAllString(mask.Replace(line), "settings.tmt-backup-<id>.json"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// realGuidanceSnapshot records, by stat only (nothing is read), the real
// home's guidance targets and the entries two levels below them. A target
// that is absent must stay absent.
func realGuidanceSnapshot(home string) string {
	var lines []string
	for _, relative := range []string{".claude/skills", ".agents/skills", ".codex/skills", ".gemini/config/skills",
		".pi/agent/skills", ".config/opencode/skills", ".config/tmt/skills"} {
		root := filepath.Join(home, relative)
		info, err := os.Lstat(root)
		if err != nil {
			lines = append(lines, relative+" absent")
			continue
		}
		lines = append(lines, fmt.Sprintf("%s %d", relative, info.ModTime().UnixNano()))
		entries, _ := os.ReadDir(root)
		for _, entry := range entries {
			child := filepath.Join(root, entry.Name())
			if info, err := os.Lstat(child); err == nil {
				lines = append(lines, fmt.Sprintf("%s/%s %d", relative, entry.Name(), info.ModTime().UnixNano()))
			}
		}
	}
	return strings.Join(lines, "; ")
}
