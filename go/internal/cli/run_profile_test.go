//go:build darwin || linux

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

type profileWorld struct {
	root      home.Root
	providers providerconfig.Config
}

func newProfileWorld(t *testing.T) profileWorld {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	userHome, bin, state := filepath.Join(base, "home"), filepath.Join(base, "bin"), filepath.Join(base, "state")
	for _, dir := range []string{userHome, bin, state} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"claude", "codex", "agy", "pi", flavor.Binary} {
		script := `#!/bin/sh
case "$(basename "$0") $*" in
*--version | "codex login status") exit 0 ;;
"claude auth status") cat "$HOME/claude-status" ;;
*"login --status") echo "Signed in as normal" ;;
*) exit 1 ;;
esac
`
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	own := `{"loggedIn":true,"authMethod":"claude.ai","storedClaudeAiLogin":true}`
	if err := os.WriteFile(filepath.Join(userHome, "claude-status"), []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	file := "[claude]\ncommand = ['claude', '--from-file']\nenv = { FROM_FILE = 'set' }\n"
	if err := os.WriteFile(filepath.Join(state, providerconfig.FileName), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", userHome)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("TMT_EXECUTABLE", filepath.Join(bin, flavor.Binary))
	if resolved, err := invoke.HomeDir(); err != nil || resolved != userHome {
		t.Fatalf("the test would reach a home other than its own: %q %v", resolved, err)
	}
	world := profileWorld{root: home.Root{Dir: state, Config: filepath.Join(state, "config.json")}}
	providers, refused := readLaunchProviders(world.root)
	if refused != nil {
		t.Fatal(refused)
	}
	world.providers = providers
	return world
}

func (w profileWorld) dir(name, provider string) string {
	return filepath.Join(w.root.Dir, "profiles", name, provider)
}

func (w profileWorld) plan(t *testing.T, args ...string) runPlan {
	t.Helper()
	inv, failure := parse(append([]string{"run"}, args...))
	if failure != nil {
		t.Fatalf("%v: %+v", args, failure)
	}
	plan, failure := prepareRun(t.Context(), w.root, inv, runCallerHosts{}, w.providers)
	if failure != nil {
		t.Fatalf("%v: %+v", args, failure)
	}
	return plan
}

func TestRunSelectsAnIsolatedProfile(t *testing.T) {
	w := newProfileWorld(t)
	isolated := w.plan(t, "--isolated", "Reviewer", "claude", "--own")
	if isolated.profile != "reviewer" || isolated.profileReport == nil ||
		!slices.Contains(isolated.command.Env, "CLAUDE_CONFIG_DIR="+w.dir("reviewer", "claude")) ||
		!slices.Contains(isolated.command.Args, "--own") {
		t.Fatalf("isolated = %q %v", isolated.profile, isolated.command)
	}
	if isolated.fileSettings || slices.Contains(isolated.command.Args, "--from-file") || slices.Contains(isolated.command.Env, "FROM_FILE=set") {
		t.Fatalf("a profile launch took the person's launch defaults: %v", isolated.command.Args)
	}
	shared := w.plan(t, "--profile", "team", "Reviewer", "agy")
	if shared.profile != "team" || !slices.Contains(shared.command.Args, "--gemini_dir="+w.dir("team", "agy")) {
		t.Fatalf("named = %q %v", shared.profile, shared.command.Args)
	}
	// A launch from inside a profile goes back to the person's own setup.
	t.Setenv("CLAUDE_CONFIG_DIR", w.dir("team", "claude"))
	plain := w.plan(t, "Reviewer", "claude")
	if plain.profile != "" || slices.ContainsFunc(plain.command.Env, func(entry string) bool { return strings.HasPrefix(entry, "CLAUDE_CONFIG_DIR=") }) ||
		!slices.Contains(plain.command.Env, "FROM_FILE=set") {
		t.Fatalf("plain = %q %v", plain.profile, plain.command.Env)
	}
}

func TestRunProfileRefusals(t *testing.T) {
	w := newProfileWorld(t)
	for _, row := range []struct {
		want string
		args []string
	}{
		{"cannot be used with", []string{"--isolated", "--profile", "x", "A", "claude"}},
		{"cannot be used with", []string{"--isolated", "--channel", "A", "claude"}},
		{"cannot be used with", []string{"--profile", "x", "--resume", "A"}},
		{"--dry-run needs --isolated", []string{"--dry-run", "A", "claude"}},
		{"choose a profile with --profile", []string{"--isolated", "claude"}},
		{"A profile name uses", []string{"--profile", "../x", "A", "claude"}},
	} {
		if _, failure := parse(append([]string{"run"}, row.args...)); failure == nil || !strings.Contains(failure.Message, row.want) {
			t.Errorf("%v: %+v", row.args, failure)
		}
	}
	for _, row := range []struct {
		code string
		args []string
	}{
		{"PROFILE_NAME_INVALID", []string{"--isolated", "Two Words", "claude"}},
		{"PROFILE_UNSUPPORTED", []string{"--isolated", "A", "pi"}},
	} {
		inv, failure := parse(append([]string{"run"}, row.args...))
		if failure != nil {
			t.Fatal(failure)
		}
		if _, refused := prepareRun(t.Context(), w.root, inv, runCallerHosts{}, w.providers); refused == nil || refused.Code != row.code {
			t.Errorf("%v: %+v", row.args, refused)
		}
	}
	if _, err := os.Lstat(filepath.Join(w.root.Dir, "profiles")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused launch left a profile: %v", err)
	}
}

func TestRunDryRunReportsAndCreatesNothing(t *testing.T) {
	w := newProfileWorld(t)
	inv, failure := parse([]string{"run", "--isolated", "--dry-run", "--json", "Worker", "codex"})
	if failure != nil {
		t.Fatal(failure)
	}
	var stdout, stderr bytes.Buffer
	if code := publish(&stdout, &stderr, profileDryRun(t.Context(), w.root, inv), true); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var report struct {
		Profile, Root string
		Exists        bool
		Skills        []string
		SignIn        struct{ State, Command string }
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Profile != "worker" || report.Root != w.dir("worker", "codex") || report.Exists || len(report.Skills) != 2 ||
		report.SignIn.State != "unknown" || !strings.Contains(report.SignIn.Command, "codex login") {
		t.Fatalf("report = %+v", report)
	}
	if _, err := os.Lstat(filepath.Join(w.root.Dir, "profiles")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a dry run created a profile: %v", err)
	}
	if _, failure := parse([]string{"run", "--json", "Worker", "codex"}); failure == nil || failure.Code != "JSON_UNSUPPORTED" {
		t.Fatalf("a launch accepted --json: %+v", failure)
	}
}

func TestResumeKeepsTheProfile(t *testing.T) {
	w := newProfileWorld(t)
	t.Chdir(w.root.Dir)
	driver := core.DriverClaude
	claude := filepath.Join(filepath.Dir(w.root.Dir), "bin", "claude")
	preset := &core.ResumeLaunchPreset{Executable: claude, Profile: "team", Associated: true}
	snapshot := core.ResumeSnapshot{
		Identity:        core.Identity{Name: "Worker"},
		Selected:        &core.ResumeSession{Driver: driver, ProviderSession: "11111111-1111-4111-8111-111111111111", Mode: "default"},
		PreferredDriver: &driver, LaunchPreset: preset, ReplayPreset: preset,
	}
	check := func(name string, plan runPlan) {
		t.Helper()
		if plan.profile != "team" || !slices.Contains(plan.command.Env, "CLAUDE_CONFIG_DIR="+w.dir("team", "claude")) ||
			slices.Contains(plan.command.Env, "FROM_FILE=set") {
			t.Errorf("%s: profile %q env %v", name, plan.profile, plan.command.Env)
		}
	}
	var stderr bytes.Buffer
	exact, failure := prepareExactResume(t.Context(), w.root, invocation{}, &snapshot, core.ResumePlan{}, &stderr, w.providers, &startOptionsPlan{})
	if failure != nil {
		t.Fatal(failure)
	}
	check("exact", exact)
	if !strings.Contains(stderr.String(), "Profile team for claude") {
		t.Errorf("resume did not report its profile: %q", stderr.String())
	}
	app := systemApplication()
	app.providers = w.providers
	inv, failure := parse([]string{"resume", "--new", "--", "Worker"})
	if failure != nil {
		t.Fatal(failure)
	}
	fresh, _, failure := app.prepareFreshResume(t.Context(), w.root, nil, inv, &snapshot, io.Discard)
	if failure != nil {
		t.Fatal(failure)
	}
	check("new", fresh)
	inv, failure = parse([]string{"resume", "--driver", "claude", "--", "Worker"})
	if failure != nil {
		t.Fatal(failure)
	}
	switched, failure := app.prepareSwitchRelaunch(t.Context(), w.root, inv, bindingCLI{}, &snapshot, switchRequest{}, "claude", io.Discard)
	if failure != nil {
		t.Fatal(failure)
	}
	check("switch", switched)

	// A preset whose session was never confirmed still names the profile.
	snapshot.ReplayPreset = nil
	exact, failure = prepareExactResume(t.Context(), w.root, invocation{}, &snapshot, core.ResumePlan{}, io.Discard, w.providers, &startOptionsPlan{})
	if failure != nil {
		t.Fatal(failure)
	}
	check("unassociated", exact)
	inv, _ = parse([]string{"resume", "--new", "--", "Worker"})
	if fresh, _, failure = app.prepareFreshResume(t.Context(), w.root, nil, inv, &snapshot, io.Discard); failure != nil {
		t.Fatal(failure)
	}
	check("unassociated new", fresh)

	// The session is looked up in the profile, not in the caller's own root.
	lookup := func(key string) (string, bool) { return "/mine", key == "CLAUDE_CONFIG_DIR" }
	if entries := resumeProbeEntries(w.root, &snapshot, w.providers, lookup); !slices.Contains(entries, "CLAUDE_CONFIG_DIR="+w.dir("team", "claude")) {
		t.Errorf("probe = %q", entries)
	}
	snapshot.LaunchPreset = nil
	inherited := func(key string) (string, bool) { return w.dir("team", "claude"), key == "CLAUDE_CONFIG_DIR" }
	if entries := resumeProbeEntries(w.root, &snapshot, w.providers, inherited); !slices.Contains(entries, "CLAUDE_CONFIG_DIR=") {
		t.Errorf("an inherited profile stays selected: %q", entries)
	}
}

// Claude finds a Console sign-in outside the profile by itself. A launch must
// not spend from it.
func TestRunRefusesAProfileWithoutItsOwnSignIn(t *testing.T) {
	w := newProfileWorld(t)
	for _, key := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}
	inv, failure := parse([]string{"run", "--isolated", "Worker", "claude"})
	if failure != nil {
		t.Fatal(failure)
	}
	for status, want := range map[string]string{
		`{"loggedIn":true,"authMethod":"oauth_token"}`: "an Anthropic Console organization instead, which may bill another account",
		`{"loggedIn":false}`:                           "has no sign-in.",
		`unclear`:                                      "could not confirm",
	} {
		if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "claude-status"), []byte(status), 0o600); err != nil {
			t.Fatal(err)
		}
		_, refused := prepareRun(t.Context(), w.root, inv, runCallerHosts{}, w.providers)
		if refused == nil || refused.Code != "PROFILE_SIGN_IN_REQUIRED" || !strings.Contains(refused.Message, want) ||
			!strings.HasSuffix(refused.Suggestion, "CLAUDE_CONFIG_DIR='"+w.dir("worker", "claude")+"' claude auth login") {
			t.Errorf("%s: %+v", status, refused)
		}
		var stderr bytes.Buffer
		if refused := announcePTYProfile(t.Context(), w.root, inv, &stderr); refused == nil || refused.Code != "PROFILE_SIGN_IN_REQUIRED" || stderr.Len() != 0 {
			t.Errorf("built-in host %s: %+v %q", status, refused, stderr.String())
		}
	}
}
