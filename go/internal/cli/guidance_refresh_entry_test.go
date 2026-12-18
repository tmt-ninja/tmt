package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/nativeguidance"
)

func TestGuidanceRefreshWorkerOnPrivateHome(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("native compatibility flavor only")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, dir)
	for key, value := range env {
		t.Setenv(key, value)
	}
	run := func(args ...string) []byte {
		t.Helper()
		return runSetupFixtureCommand(t, dir, env, "", 0, args...)
	}
	// changed runs the worker and returns the targets it rewrote.
	changed := func() []string {
		t.Helper()
		var report install.GuidanceRefresh
		if body := run("__native-refresh-skills", "--json"); json.Unmarshal(body, &report) != nil || len(report.Conflicts) != 0 {
			t.Fatalf("refresh document = %s", body)
		}
		var targets []string
		for _, row := range report.Refreshed {
			if row.Changed {
				targets = append(targets, row.Target)
			}
		}
		return targets
	}
	if targets := changed(); len(targets) != 0 {
		t.Fatalf("empty refresh changed %q", targets)
	}
	if _, err := os.Lstat(env[home.EnvHome]); !os.IsNotExist(err) {
		t.Fatalf("empty refresh provisioned state: %v", err)
	}
	parent := filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills")
	run("install", "--dir", parent, "--json")
	target := filepath.Join(parent, "tmt")
	current, err := os.Readlink(target)
	if err != nil {
		t.Fatal(err)
	}
	priorBody := []byte("older bundled guide")
	prior := filepath.Join(env[home.EnvHome], "skill-assets", fmt.Sprintf("%x", sha256.Sum256(priorBody)), "tmt")
	if err := os.MkdirAll(prior, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prior, "SKILL.md"), priorBody, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{target, filepath.Join(parent, "tmt-inbox")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(prior, target); err != nil {
		t.Fatal(err)
	}
	if targets := changed(); !slices.Equal(targets, []string{target}) {
		t.Fatalf("refresh changed %q, want only %q", targets, target)
	}
	if got, err := os.Readlink(target); err != nil || got != current {
		t.Fatalf("active bundled source = %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(parent, "tmt-inbox")); !os.IsNotExist(err) {
		t.Fatalf("refresh installed a missing target: %v", err)
	}
	if targets := changed(); len(targets) != 0 {
		t.Fatalf("repeated refresh changed %q", targets)
	}
}

func TestUpgradeSkillsValidatesTheBoundedActivatedWorker(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	active := filepath.Join(root.Dir, "active")
	for _, tc := range []struct {
		name, body, status string
		code               int
		stderr             string
	}{
		{"current", `{"refreshed":[{"target":"/fixture","changed":true}],"skipped":[],"conflicts":[]}`, "current", 0, ""},
		{"conflict", `{"refreshed":[],"skipped":[],"conflicts":["/fixture"],"error":{"code":"SKILL_REFRESH_FAILED","message":"kept"}}`, "warning", 1, ""},
		{"invalid boolean", `{"refreshed":[{"target":"/fixture","changed":null}],"skipped":[],"conflicts":[]}`, "warning", 0, ""},
		{"stderr", `{"refreshed":[],"skipped":[],"conflicts":[]}`, "warning", 0, "extra"},
		{"unproved conflict", `{"refreshed":[],"skipped":[],"conflicts":["/fixture"]}`, "warning", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worker := upgradeCompactionWorker(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path != active || !slices.Equal(spec.Args, []string{"__native-refresh-skills", "--managed", "--json"}) ||
					spec.Timeout != 30*time.Second || spec.MaxOut != 4<<20 || !slices.Contains(spec.Env, home.EnvHome+"="+root.Dir) {
					t.Fatalf("refresh spec = %+v", spec)
				}
				return ports.Bounded{Stdout: []byte(tc.body), Stderr: []byte(tc.stderr), ExitCode: tc.code}, nil
			})
			report := runUpgradeSkills(t.Context(), worker, root, active, home.CompanionEnv(os.Environ(), root))
			if report.Status != tc.status {
				t.Fatalf("refresh report = %+v", report)
			}
			if tc.name == "conflict" && (!slices.Equal(report.Conflicts, []string{"/fixture"}) ||
				!strings.Contains(report.Warning["message"], "kept")) {
				t.Fatalf("refused report lost worker evidence: %+v", report)
			}
		})
	}
}

func TestGuidanceRefreshWorkerLinkedProviderPathFollowsTheFlavor(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	if !flavor.NativeCompatible {
		env[home.EnvHome] = filepath.Join(world, "go-state")
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	parent := filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills")
	runSetupFixtureCommand(t, world, env, "", 0, "install", "--dir", parent, "--json")
	moved := filepath.Join(world, "moved")
	if err := os.Rename(parent, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, parent); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(moved, "tmt")
	before, err := os.Readlink(target)
	if err != nil {
		t.Fatal(err)
	}
	if !flavor.Trial {
		// The merged build resolves the recorded parent like native
		// entry_location: the current links are confirmed, not refused.
		result := runSetupFixtureCommand(t, world, env, "", 0, "__native-refresh-skills", "--json")
		want := fmt.Sprintf(`{"refreshed":[{"target":%q,"changed":false},{"target":%q,"changed":false}],"skipped":[],"conflicts":[]}`,
			filepath.Join(parent, "tmt"), filepath.Join(parent, "tmt-inbox"))
		if string(result) != want+"\n" {
			t.Fatalf("refresh through a linked parent = %s, want %s", result, want)
		}
	} else {
		result := runSetupFixtureCommand(t, world, env, "", 1, "__native-refresh-skills", "--json")
		if !bytes.Contains(result, []byte(`"code":"SKILL_REFRESH_FAILED"`)) ||
			!bytes.Contains(result, []byte(filepath.Join(parent, "tmt"))) {
			t.Fatalf("linked path refusal = %s", result)
		}
	}
	if after, err := os.Readlink(target); err != nil || after != before {
		t.Fatalf("refresh changed the linked provider: %q %v", after, err)
	}
}

// The trial refuses the refresh worker at dispatch, before any effect (cli.go;
// TestTrialUpgradePreservesEveryPrivateInstallEntry pins the whole refused
// set). Named so the trial step of go.yml selects it.
func TestGuidanceRefreshWorkerIsRefusedUnderTrial(t *testing.T) {
	if !flavor.Trial {
		t.Skip("the merged build runs the worker: TestGuidanceRefreshWorkerKeepsOnlyManagedPiAndHerdr")
	}
	world := t.TempDir()
	for key, value := range installProviderFixture(t, world) {
		t.Setenv(key, value)
	}
	// In process: no inherited host tmux server in this arm's environment.
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	before := snapshotInstallFixture(t, world)
	for _, args := range [][]string{{"__native-refresh-skills", "--json"}, {"__native-refresh-skills", "--managed", "--json"}} {
		var stdout, stderr bytes.Buffer
		status := (application{}).run(t.Context(), args, &stdout, &stderr)
		if status != 1 || !strings.Contains(stdout.String(), `"code":"NATIVE_UPGRADE_TRIAL_REFUSED"`) || stderr.Len() != 0 ||
			!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatalf("%v = %d, stdout %q, stderr %q", args, status, &stdout, &stderr)
		}
	}
}

func TestGuidanceRefreshWorkerKeepsOnlyManagedPiAndHerdr(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	if flavor.Trial {
		t.Skip("the trial refuses this worker: TestGuidanceRefreshWorkerIsRefusedUnderTrial")
	}
	runFixture := func(t *testing.T, native string) []string {
		t.Helper()
		world, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		env := installProviderFixture(t, world)
		setPairedInstallFixtureRoot(env, env["TMT_HOME"], native != "")
		bin := env["PATH"]
		piParent := filepath.Join(env["PI_CODING_AGENT_DIR"], "extensions")
		pi := filepath.Join(piParent, "tmt")
		entry := filepath.Join(pi, "index.js")
		link := filepath.Join(world, "herdr.toml")
		config := filepath.Join(world, "dotfiles", "config.toml")
		env["HERDR_CONFIG_PATH"] = link
		write := func(path, body string, mode os.FileMode) {
			t.Helper()
			if err := os.WriteFile(path, []byte(body), mode); err != nil {
				t.Fatal(err)
			}
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		write(filepath.Join(bin, "pi"), "#!/bin/sh\n[ \"$*\" = --version ] || exit 99\nprintf '1.5.2\\n'\n", 0700)
		write(filepath.Join(bin, "herdr"), `#!/bin/sh
[ "$*" = 'config check' ] || exit 99
case "$HERDR_CONFIG_PATH" in
  */dotfiles/.config.toml.tmt-*) ;;
  *) exit 99 ;;
esac
[ -f "$HERDR_CONFIG_PATH" ] || exit 99
[ "$TMT_TEST_HERDR_REFUSE" != 1 ]
`, 0700)
		launcher := filepath.Join(bin, "tmt")
		// Both runtimes name the first executable tmt on PATH (native detect_launcher).
		write(launcher, "#!/bin/sh\nexit 99\n", 0700)
		run := func(want int) []byte {
			t.Helper()
			if native == "" {
				for _, key := range []string{"HERDR_CONFIG_PATH", "TMT_TEST_HERDR_REFUSE"} {
					t.Setenv(key, env[key])
				}
			}
			return runSetupFixtureCommand(t, world, env, native, want, "__native-refresh-skills", "--json")
		}
		if native == "" {
			for key, value := range env {
				t.Setenv(key, value)
			}
		}
		wantReport := func(body []byte, want string) string {
			t.Helper()
			normalized := strings.ReplaceAll(string(body), world, "<fixture>")
			if normalized != want+"\n" {
				t.Fatalf("worker document = %s, want %s", normalized, want)
			}
			return normalized
		}
		const empty = `{"refreshed":[],"skipped":[],"conflicts":[]}`
		before := snapshotInstallFixture(t, world)
		reports := []string{wantReport(run(0), empty)}
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("empty refresh created an integration")
		}

		must(os.MkdirAll(pi, 0700))
		write(entry, "user Pi extension", 0600)
		must(os.MkdirAll(filepath.Dir(config), 0700))
		must(os.Symlink(config, link))
		const user = "theme = 'my-theme'\n"
		write(config, user, 0600)
		before = snapshotInstallFixture(t, world)
		reports = append(reports, wantReport(run(0), empty))
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("refresh changed a foreign integration")
		}
		write(filepath.Join(pi, ".tmt-managed.json"), `{"owner":"tmt","digest":"prior"}`, 0600)
		const oldBlock = "# BEGIN tmt herdr keys (managed by tmt install herdr)\nold launcher\n# END tmt herdr keys\n"
		write(config, oldBlock+user, 0600)
		const piRow = `{"target":"<fixture>/pi/extensions/tmt/index.js","changed":`
		const herdrRow = `{"target":"<fixture>/herdr.toml","changed":`
		reports = append(reports, wantReport(run(0), `{"refreshed":[`+piRow+`true},`+herdrRow+`true}],"skipped":[],"conflicts":[]}`))
		wantEntry, err := install.RenderPiExtension(launcher, true)
		must(err)
		if body, err := os.ReadFile(entry); err != nil || !bytes.Equal(body, wantEntry) {
			t.Fatalf("Pi entry did not match the built-in bridge for %q (%v)", launcher, err)
		}
		if body, err := os.ReadFile(config); err != nil || !strings.Contains(string(body), launcher) ||
			!strings.HasSuffix(string(body), user) || strings.Contains(string(body), "old launcher") {
			t.Fatalf("Herdr config did not change only the managed block: %q (%v)", body, err)
		}
		if resolved, err := os.Readlink(link); err != nil || resolved != config {
			t.Fatalf("Herdr config link changed: %q (%v)", resolved, err)
		}
		before = snapshotInstallFixture(t, world)
		reports = append(reports, wantReport(run(0), `{"refreshed":[`+piRow+`false},`+herdrRow+`false}],"skipped":[],"conflicts":[]}`))
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("current refresh changed the namespace")
		}

		write(config, oldBlock+user, 0600)
		env["TMT_TEST_HERDR_REFUSE"] = "1"
		before = snapshotInstallFixture(t, world)
		reports = append(reports, wantReport(run(0), `{"refreshed":[`+piRow+`false}],"skipped":["<fixture>/herdr.toml"],"conflicts":[]}`))
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("Herdr validator refusal changed the namespace")
		}

		must(os.Rename(piParent, filepath.Join(world, "retained")))
		write(piParent, "not an extension directory", 0600)
		env["TMT_TEST_HERDR_REFUSE"] = ""
		before = snapshotInstallFixture(t, world)
		body := run(1)
		var failure struct {
			install.GuidanceRefresh
			Error struct {
				Code string
			}
		}
		if err := json.Unmarshal(body, &failure); err != nil || failure.Error.Code != "SKILL_REFRESH_FAILED" ||
			len(failure.Refreshed) != 0 || len(failure.Skipped) != 0 {
			t.Fatalf("failed Pi observation did not stop Herdr: %s (%v)", body, err)
		}
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("failed Pi observation allowed another refresh")
		}
		return reports
	}
	got := runFixture(t, "")
	t.Run("native", func(t *testing.T) {
		native := os.Getenv("TMT_GO_PARITY_NATIVE")
		if native == "" {
			t.Skip("set TMT_GO_PARITY_NATIVE to the main-derived Rust binary")
		}
		// The skills tree is the guidance's source of truth; the rest is native's.
		guidance := nativeguidance.Replacer(t, native)
		want := runFixture(t, native)
		for i := range want {
			want[i] = guidance.Replace(want[i])
		}
		if !slices.Equal(got, want) {
			t.Fatalf("worker documents differ\nGo: %q\nRust: %q", got, want)
		}
	})
}

func TestGuidanceRefreshWorkerConvertsRecordedFormerSkill(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	for _, scenario := range []string{"verified", "missing", "edited", "occupied"} {
		t.Run(scenario, func(t *testing.T) {
			runFixture := func(t *testing.T, native string) []string {
				t.Helper()
				world, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				env := installProviderFixture(t, world)
				root := env["TMT_HOME"]
				setPairedInstallFixtureRoot(env, root, native != "")
				if native == "" {
					for key, value := range env {
						t.Setenv(key, value)
					}
				}
				dir := filepath.Join(world, "skills")
				former := filepath.Join(dir, "tmux-team")
				main := filepath.Join(dir, "tmt")
				registry := filepath.Join(root, "skill-installations.json")
				old := []byte("private former guide")
				source := filepath.Join(root, "skill-assets", fmt.Sprintf("%x", sha256.Sum256(old)), "tmux-team")
				must := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				must(os.MkdirAll(dir, 0700))
				must(os.MkdirAll(source, 0700))
				if scenario == "edited" {
					old = []byte("private edits")
				}
				must(os.WriteFile(filepath.Join(source, "SKILL.md"), old, 0600))
				originalIntent := fmt.Appendf(nil, `{"version":1,"targets":[%q]}`, former)
				must(os.WriteFile(registry, originalIntent, 0600))
				if scenario != "missing" {
					must(os.Symlink(source, former))
				}
				if scenario == "occupied" {
					must(os.Mkdir(main, 0700))
					must(os.WriteFile(filepath.Join(main, "SKILL.md"), []byte("user owned"), 0600))
				}
				status := 0
				if scenario == "edited" || scenario == "occupied" {
					status = 1
				}
				run := func(want int) string {
					t.Helper()
					body := runSetupFixtureCommand(t, world, env, native, want, "__native-refresh-skills", "--json")
					return strings.ReplaceAll(string(body), world, "<fixture>")
				}
				report := run(status)
				expectedIntent := originalIntent
				switch scenario {
				case "verified":
					// Native retired.rs remembers the successor and forgets only
					// the former target.
					expectedIntent = fmt.Appendf(nil, `{"version":1,"targets":[%q]}`, main)
					if !strings.Contains(report, `"target":"<fixture>/skills/tmt","changed":true`) {
						t.Fatalf("conversion report = %s", report)
					}
					if _, err := os.Lstat(former); !os.IsNotExist(err) {
						t.Fatalf("former link survived conversion: %v", err)
					}
					if body, err := os.ReadFile(filepath.Join(main, "SKILL.md")); err != nil || len(body) == 0 {
						t.Fatalf("successor guidance not published: %v", err)
					}
				case "missing":
					if !strings.Contains(report, `"skipped":["<fixture>/skills/tmux-team"]`) {
						t.Fatalf("missing former report = %s", report)
					}
					if _, err := os.Lstat(main); !os.IsNotExist(err) {
						t.Fatalf("missing former grew a successor: %v", err)
					}
				case "edited", "occupied":
					conflict := "tmux-team"
					if scenario == "occupied" {
						conflict = "tmt"
						if body, err := os.ReadFile(filepath.Join(main, "SKILL.md")); err != nil || string(body) != "user owned" {
							t.Fatalf("foreign successor changed: %q (%v)", body, err)
						}
					}
					if !strings.Contains(report, `"conflicts":["<fixture>/skills/`+conflict+`"]`) {
						t.Fatalf("protected former report = %s", report)
					}
					if link, err := os.Readlink(former); err != nil || link != source {
						t.Fatalf("protected former link changed: %q (%v)", link, err)
					}
				}
				if body, err := os.ReadFile(registry); err != nil || !bytes.Equal(body, expectedIntent) {
					t.Fatalf("skill intent = %q (%v)", body, err)
				}
				if body, err := os.ReadFile(filepath.Join(source, "SKILL.md")); err != nil || !bytes.Equal(body, old) {
					t.Fatalf("former generation bytes changed: %q (%v)", body, err)
				}
				reports := []string{report}
				if scenario == "verified" {
					before := snapshotInstallFixture(t, world)
					reports = append(reports, run(0))
					if !strings.Contains(reports[1], `"target":"<fixture>/skills/tmt","changed":false`) ||
						!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
						t.Fatalf("current successor did not replay read-only: %s", reports[1])
					}
				}
				return reports
			}
			got := runFixture(t, "")
			t.Run("native", func(t *testing.T) {
				native := os.Getenv("TMT_GO_PARITY_NATIVE")
				if native == "" {
					t.Skip("set TMT_GO_PARITY_NATIVE to the main-derived Rust binary")
				}
				// The skills tree is the guidance's source of truth; the rest is native's.
				guidance := nativeguidance.Replacer(t, native)
				want := runFixture(t, native)
				for i := range want {
					want[i] = guidance.Replace(want[i])
				}
				if !slices.Equal(got, want) {
					t.Fatalf("retirement reports differ\nGo: %q\nRust: %q", got, want)
				}
			})
		})
	}
}

// TestGuidanceRefreshWorkerRepublishesOccupiedTargetsLikeNative pairs native
// refresh.rs over recorded targets that hold something else: a regular file,
// a directory of the user, a link to a foreign directory, a link to an
// earlier generation, a target under a linked parent, two spellings of one
// entry and a missing target are refreshed, dropped or skipped with status
// 0; a recorded name outside the current bundle is then the one conflict.
// Each worker document and the tree it leaves are compared.
func TestGuidanceRefreshWorkerRepublishesOccupiedTargetsLikeNative(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("only the merged build publishes over an occupied skill target")
	}
	runFixture := func(t *testing.T, native string) []string {
		t.Helper()
		world, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		env := installProviderFixture(t, world)
		root := env["TMT_HOME"]
		setPairedInstallFixtureRoot(env, root, native != "")
		if native == "" {
			for key, value := range env {
				t.Setenv(key, value)
			}
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		write := func(path, body string) {
			t.Helper()
			must(os.MkdirAll(filepath.Dir(path), 0700))
			must(os.WriteFile(path, []byte(body), 0600))
		}
		old := "private earlier guide"
		earlier := filepath.Join(root, "skill-assets", fmt.Sprintf("%x", sha256.Sum256([]byte(old))), "tmt")
		write(filepath.Join(earlier, "SKILL.md"), old)
		target := func(name string) string { return filepath.Join(world, name, "tmt") }
		write(target("a-file"), "a file of the user")
		write(filepath.Join(target("b-directory"), "SKILL.md"), "a skill of the user")
		write(filepath.Join(world, "foreign", "SKILL.md"), "a foreign skill")
		must(os.Mkdir(filepath.Dir(target("c-foreign-link")), 0700))
		must(os.Symlink(filepath.Join(world, "foreign"), target("c-foreign-link")))
		must(os.Mkdir(filepath.Dir(target("d-earlier-link")), 0700))
		must(os.Symlink(earlier, target("d-earlier-link")))
		must(os.Mkdir(filepath.Join(world, "linked-to"), 0700))
		must(os.Symlink(earlier, filepath.Join(world, "linked-to", "tmt")))
		must(os.Symlink(filepath.Join(world, "linked-to"), filepath.Join(world, "e-linked-parent")))
		// linked-to/tmt is the same entry as e-linked-parent/tmt: the second
		// recorded spelling is dropped.
		targets := []string{
			target("a-file"), target("b-directory"), target("c-foreign-link"), target("d-earlier-link"),
			target("e-linked-parent"), target("g-missing"), target("linked-to"),
		}
		registry := filepath.Join(root, "skill-installations.json")
		record := func() {
			t.Helper()
			quoted := make([]string, len(targets))
			for i, path := range targets {
				quoted[i] = fmt.Sprintf("%q", path)
			}
			must(os.WriteFile(registry, []byte(`{"version":1,"targets":[`+strings.Join(quoted, ",")+`]}`), 0600))
		}
		record()
		run := func(want int) string {
			t.Helper()
			body := runSetupFixtureCommand(t, world, env, native, want, "__native-refresh-skills", "--json")
			return strings.ReplaceAll(string(body), world, "<fixture>") + installMatrixTree(t, world)
		}
		reports := []string{run(0), run(0)}
		if body, err := os.ReadFile(filepath.Join(world, "foreign", "SKILL.md")); err != nil || string(body) != "a foreign skill" {
			t.Fatalf("a link's destination was written through: %q (%v)", body, err)
		}
		write(filepath.Join(world, "h-other-name", "not-bundled", "SKILL.md"), "another skill")
		targets = append(targets, filepath.Join(world, "h-other-name", "not-bundled"))
		record()
		return append(reports, run(1))
	}
	got := runFixture(t, "")
	for _, want := range []string{`"conflicts":[]`, `<fixture>/a-file/tmt","changed":true`, `<fixture>/b-directory/tmt","changed":true`,
		`<fixture>/e-linked-parent/tmt","changed":true}],"skipped":["<fixture>/g-missing/tmt"]`} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("first refresh lacks %s: %s", want, got[0])
		}
	}
	if !strings.Contains(got[2], `"conflicts":["<fixture>/h-other-name/not-bundled"]`) {
		t.Fatalf("a name outside the bundle was not the conflict: %s", got[2])
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Logf("go: %q", got)
		return
	}
	// The skills tree is the guidance's source of truth; the rest is native's.
	guidance := nativeguidance.Replacer(t, native)
	want := runFixture(t, native)
	for i := range want {
		want[i] = guidance.Replace(want[i])
	}
	if !slices.Equal(got, want) {
		t.Fatalf("worker documents or trees differ\n    go: %q\nnative: %q", got, want)
	}
}
