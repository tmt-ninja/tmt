//go:build darwin || linux

package profile

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// world is a private home with the person's own provider setup, a private
// data root and one stand-in executable for each provider.
type world struct {
	home string
	root home.Root
	bin  string
}

const standIn = `#!/bin/sh
case "$(basename "$0") $*" in
"claude auth status") cat "$CLAUDE_CONFIG_DIR/status" 2>/dev/null || printf '{"loggedIn":false}' ;;
"codex login status") [ -e "$CODEX_HOME/signed" ] || { echo "Not logged in" >&2; exit 1; } ;;
"agy "*" --version") [ ! -e "$(dirname "$0")/old-agy" ] || { echo "flags provided but not defined: -gemini_dir" >&2; exit 2; } ;;
"agy "*"login --status" | "agy login --status")
	[ -e "$(dirname "$0")/agy-signed" ] || { echo "Error: not signed in" >&2; exit 1; }
	case "$*" in --gemini_dir=*) cat "$(dirname "$0")/agy-signed" ;; *) echo "Signed in as normal" ;; esac ;;
*) exit 97 ;;
esac
`

func newWorld(t *testing.T) world {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := world{home: filepath.Join(base, "home"), root: home.Root{Dir: filepath.Join(base, "state")}, bin: filepath.Join(base, "bin")}
	for path, body := range map[string]string{
		".claude/CLAUDE.md": "mine", ".claude/settings.json": `{"hooks":{}}`, ".claude/skills/mine/SKILL.md": "mine",
		".codex/config.toml": "model = 'mine'", ".codex/auth.json": "never read", ".codex/skills/mine/SKILL.md": "mine",
		".gemini/config/hooks.json": `{"mine":{}}`, ".agents/skills/mine/SKILL.md": "mine",
	} {
		writeFile(t, filepath.Join(w.home, path), body, 0o600)
	}
	for _, name := range []string{"claude", "codex", "agy", flavor.Binary} {
		writeFile(t, filepath.Join(w.bin, name), standIn, 0o700)
	}
	t.Setenv("HOME", w.home)
	t.Setenv("PATH", w.bin+":/usr/bin:/bin")
	t.Setenv("TMT_EXECUTABLE", filepath.Join(w.bin, flavor.Binary))
	if resolved, err := invoke.HomeDir(); err != nil || resolved != w.home {
		t.Fatalf("the test would reach a home other than its own: %q %v", resolved, err)
	}
	return w
}

func (w world) executable(provider string) string { return filepath.Join(w.bin, provider) }

func writeFile(t *testing.T, path, body string, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func treeDigest(t *testing.T, dir string) string {
	t.Helper()
	hash := sha256.New()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintln(hash, path, info.Mode(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			body, err := os.ReadFile(path)
			fmt.Fprintln(hash, len(body), string(body))
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func (w world) prepare(t *testing.T, name, provider string) Profile {
	t.Helper()
	p, err := Prepare(t.Context(), w.root, name, provider, w.executable(provider))
	if err != nil {
		t.Fatalf("%s: %v", provider, err)
	}
	return p
}

func TestPrepareHoldsOnlyWhatTMTInstalls(t *testing.T) {
	w := newWorld(t)
	before := treeDigest(t, w.home)
	for _, row := range []struct {
		provider, skills, history, command string
		env                                []string
	}{
		{"claude", "skills", "projects", "CLAUDE_CONFIG_DIR='%s' claude auth login",
			[]string{"CLAUDE_CONFIG_DIR=%s", "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "ENABLE_CLAUDEAI_MCP_SERVERS=false"}},
		{"codex", "skills", "sessions", "CODEX_HOME='%s' codex login", []string{"CODEX_HOME=%s", "CODEX_SQLITE_HOME=%s"}},
		{"agy", "config/skills", "antigravity-cli/brain", "agy --gemini_dir='%s' login",
			[]string{"ANTIGRAVITY_APP_DATA_DIR=%s/antigravity-cli"}},
	} {
		p := w.prepare(t, "worker", row.provider)
		root := filepath.Join(w.root.Dir, "profiles", "worker", row.provider)
		for i := range row.env {
			row.env[i] = strings.ReplaceAll(row.env[i], "%s", root)
		}
		if p.Root != root || !p.Exists || !slices.Equal(p.Env, row.env) || !slices.Equal(p.Skills, []string{"tmt", "tmt-inbox"}) ||
			len(p.Additions) != 0 || len(p.Hooks) == 0 || p.History != (History{filepath.Join(root, row.history), true}) ||
			p.SignIn != (SignIn{State: SignInNone, Command: fmt.Sprintf(row.command, root)}) {
			t.Errorf("%s profile = %+v", row.provider, p)
		}
		if info, err := os.Stat(root); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s root mode: %v %v", row.provider, info, err)
		}
		if names, err := skillNames(filepath.Join(root, row.skills)); err != nil || !slices.Equal(names, p.Skills) {
			t.Errorf("%s skills on disk = %v, %v", row.provider, names, err)
		}
	}
	if treeDigest(t, w.home) != before {
		t.Error("preparing a profile changed the person's own home")
	}
}

func TestInspectCreatesNothing(t *testing.T) {
	w := newWorld(t)
	before := treeDigest(t, w.home)
	for _, provider := range []string{"claude", "codex", "agy"} {
		p, err := Inspect(t.Context(), w.root, "worker", provider, w.executable(provider))
		if err != nil || p.Exists || p.SignIn.State != SignInUnknown || !slices.Equal(p.Skills, []string{"tmt", "tmt-inbox"}) {
			t.Errorf("%s report = %+v, %v", provider, p, err)
		}
	}
	if _, err := os.Lstat(w.root.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a report created the data root: %v", err)
	}
	if treeDigest(t, w.home) != before {
		t.Error("a report changed the person's own home")
	}
}

// Codex loads ~/.agents/skills under any CODEX_HOME, and matches a disabled
// skill by its resolved file.
func TestCodexTurnsOffSharedSkillsAtEachLaunch(t *testing.T) {
	w := newWorld(t)
	shared := filepath.Join(w.home, ".agents", "skills")
	off := func(p Profile) string {
		if len(p.Args) == 0 {
			return ""
		}
		if len(p.Args) != 2 || p.Args[0] != "-c" || !strings.HasPrefix(p.Args[1], "skills.config=[") {
			t.Fatalf("args = %q", p.Args)
		}
		return p.Args[1]
	}
	entry := func(path string) string { return `{path="` + path + `",enabled=false}` }
	first := off(w.prepare(t, "worker", "codex"))
	if first != "skills.config=["+entry(filepath.Join(shared, "mine", "SKILL.md"))+"]" {
		t.Fatalf("first launch: %s", first)
	}
	elsewhere := filepath.Join(w.home, "work", "later")
	writeFile(t, filepath.Join(elsewhere, "nested", "SKILL.md"), "later", 0o600)
	own, err := filepath.EvalSymlinks(filepath.Join(w.root.Dir, "profiles", "worker", "codex", "skills", "tmt"))
	if err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"later": elsewhere, "tmt": own, "loop": shared, "gone": filepath.Join(w.home, "gone")} {
		if err := os.Symlink(target, filepath.Join(shared, name)); err != nil {
			t.Fatal(err)
		}
	}
	second := off(w.prepare(t, "worker", "codex"))
	if !strings.Contains(second, entry(filepath.Join(elsewhere, "nested", "SKILL.md"))) ||
		!strings.Contains(second, entry(filepath.Join(shared, "mine", "SKILL.md"))) || strings.Contains(second, own) {
		t.Fatalf("second launch: %s", second)
	}
}

func TestApplySelectsTheRootForEachCommandShape(t *testing.T) {
	codex := Profile{Provider: "codex", Env: []string{"CODEX_HOME=/p"}, Args: []string{"-c", "skills.config=[]"}}
	command := ports.ProcessSpec{Args: []string{"resume", "id"}, Env: []string{"CODEX_HOME=/mine", "KEEP=1"}}
	resumed := codex.Apply(command)
	if !slices.Equal(resumed.Args, []string{"resume", "-c", "skills.config=[]", "id"}) ||
		!slices.Contains(resumed.Env, "CODEX_HOME=/p") || slices.Contains(resumed.Env, "CODEX_HOME=/mine") || !slices.Contains(resumed.Env, "KEEP=1") {
		t.Fatalf("resume = %+v", resumed)
	}
	if !slices.Equal(command.Args, []string{"resume", "id"}) {
		t.Fatalf("the caller's command changed: %q", command.Args)
	}
	fresh := Profile{Provider: "agy", Args: agyRootArgs("/p")}.Apply(ports.ProcessSpec{Args: []string{"--conversation", "id"}})
	if !slices.Equal(fresh.Args, []string{"--gemini_dir=/p", "--no-server", "--conversation", "id"}) {
		t.Fatalf("agy = %q", fresh.Args)
	}
}

func TestAgyWithoutTheRootFlagIsRefusedBeforeAnythingIsCreated(t *testing.T) {
	w := newWorld(t)
	writeFile(t, filepath.Join(w.bin, "old-agy"), "", 0o600)
	if _, err := Prepare(t.Context(), w.root, "worker", "agy", w.executable("agy")); !errors.Is(err, ErrAgyRoot) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(w.root.Dir, "profiles")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused launch left a profile: %v", err)
	}
}

func TestProfileKeepsItsOwnSettingsAndReportsAdditions(t *testing.T) {
	w := newWorld(t)
	claude := w.prepare(t, "worker", "claude").Root
	settings := filepath.Join(claude, "settings.json")
	body, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	published := func(body []byte) map[string]any {
		t.Helper()
		var got map[string]any
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("settings = %s, %v", body, err)
		}
		return got
	}
	want := map[string]any{
		"claudeMdExcludes":   []any{w.home + "/.claude/**"},
		"syncClaudeAiSkills": false, "syncClaudeAiPlugins": false,
	}
	if got := published(body); !reflect.DeepEqual(got, want) {
		t.Fatalf("settings = %v, want %v", got, want)
	}
	// A profile from an older TMT gets the settings it does not name.
	writeFile(t, settings, `{"claudeMdExcludes":[],"syncClaudeAiSkills":true}`, 0o600)
	w.prepare(t, "worker", "claude")
	body, err = os.ReadFile(settings)
	want["claudeMdExcludes"], want["syncClaudeAiSkills"] = []any{}, true
	if got := published(body); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("older settings = %v, %v, want %v", got, err, want)
	}
	const chosen = `{"claudeMdExcludes":[],"syncClaudeAiSkills":true,"syncClaudeAiPlugins":true,"hooks":{"Stop":[]},"model":"opus"}`
	writeFile(t, settings, chosen, 0o600)
	writeFile(t, filepath.Join(claude, "CLAUDE.md"), "added", 0o600)
	writeFile(t, filepath.Join(claude, "skills", "extra", "SKILL.md"), "added", 0o600)
	writeFile(t, filepath.Join(claude, "status"), `{"loggedIn":true,"authMethod":"claude.ai","storedClaudeAiLogin":true}`, 0o600)
	p := w.prepare(t, "worker", "claude")
	if body, _ := os.ReadFile(settings); string(body) != chosen {
		t.Errorf("a choice made in the profile changed: %s", body)
	}
	if !slices.Equal(p.Additions, []string{"CLAUDE.md", "settings.json: hooks"}) || !slices.Contains(p.Skills, "extra") || p.SignIn.State != SignInOwn {
		t.Errorf("claude = %+v", p)
	}

	codex := w.prepare(t, "worker", "codex").Root
	writeFile(t, filepath.Join(codex, "config.toml"), "[hooks.state.x]\ntrusted = true\n", 0o600)
	if p := w.prepare(t, "worker", "codex"); len(p.Additions) != 0 {
		t.Errorf("a hook approval counted as an addition: %v", p.Additions)
	}
	writeFile(t, filepath.Join(codex, "config.toml"), "[mcp_servers.x]\ncommand = 'x'\n", 0o600)
	writeFile(t, filepath.Join(codex, "sessions", "one"), "", 0o600)
	if p := w.prepare(t, "worker", "codex"); !slices.Equal(p.Additions, []string{"config.toml: mcp_servers"}) || p.History.Empty {
		t.Errorf("codex = %+v", p)
	}

	agy := w.prepare(t, "worker", "agy").Root
	hooks := filepath.Join(agy, "config", "hooks.json")
	body, err = os.ReadFile(hooks)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, hooks, strings.Replace(string(body), "{", `{"extra":{"Stop":[]},`, 1), 0o600)
	if p := w.prepare(t, "worker", "agy"); !slices.Equal(p.Additions, []string{"config/hooks.json: extra"}) {
		t.Errorf("agy = %+v", p)
	}
}

func TestSeatsPrepareOneProfileAtOnce(t *testing.T) {
	w := newWorld(t)
	for _, provider := range []string{"claude", "agy"} {
		var group sync.WaitGroup
		failures := make([]error, 6)
		for i := range failures {
			group.Go(func() { _, failures[i] = Prepare(t.Context(), w.root, "shared", provider, w.executable(provider)) })
		}
		group.Wait()
		if err := errors.Join(failures...); err != nil {
			t.Errorf("%s: %v", provider, err)
		}
		w.prepare(t, "shared", provider)
	}
}

func TestPrepareStaysInsideTheDataRoot(t *testing.T) {
	w := newWorld(t)
	outside := filepath.Join(w.home, "outside")
	for _, dir := range []string{outside, w.root.Dir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(w.root.Dir, "profiles")); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(t.Context(), w.root, "worker", "claude", w.executable("claude")); err == nil {
		t.Fatal("a linked profiles directory was followed")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside = %v, %v", entries, err)
	}
	for _, name := range []string{"", ".", "..", "a/b", "Upper", "-x", strings.Repeat("a", 65)} {
		if _, err := Inspect(t.Context(), w.root, name, "claude", w.executable("claude")); !errors.Is(err, ErrName) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	if _, err := Inspect(t.Context(), w.root, "worker", "pi", w.executable("pi")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("pi: %v", err)
	}
}

func TestWithoutProfileDropsOnlyInheritedProfileRoots(t *testing.T) {
	root := home.Root{Dir: "/state"}
	inherited := Environment(root, "other", "codex")
	env := append([]string{"PATH=/bin", "CLAUDE_CONFIG_DIR=/mine", "NOTE=/state/profiles/x"}, inherited...)
	got := WithoutProfile(root, env)
	if len(inherited) != 2 || slices.ContainsFunc(got, func(entry string) bool { return strings.HasPrefix(entry, "CODEX_HOME=") }) ||
		!slices.Contains(got, "CLAUDE_CONFIG_DIR=/mine") || !slices.Contains(got, "NOTE=/state/profiles/x") {
		t.Fatalf("env = %q", got)
	}
	// The switches set beside a profile go with it; the person's own stay.
	if got := WithoutProfile(root, append([]string{"PATH=/bin"}, Environment(root, "other", "claude")...)); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Fatalf("claude env = %q", got)
	}
	if own := append([]string{"CLAUDE_CONFIG_DIR=/mine"}, claudeSwitches...); !slices.Equal(WithoutProfile(root, own), own) {
		t.Fatalf("own env = %q", WithoutProfile(root, own))
	}
}

// Only the profile's own sign-in, or one shown to be the person's normal one,
// is ready for a launch.
func TestSignInSaysWhoseItIs(t *testing.T) {
	w := newWorld(t)
	for _, key := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}
	signIn := func(provider string) SignIn {
		found := w.prepare(t, "worker", provider).SignIn
		found.Command = ""
		return found
	}
	claude := filepath.Join(w.prepare(t, "worker", "claude").Root, "status")
	const console = `{"loggedIn":true,"authMethod":"oauth_token"}`
	for body, want := range map[string]SignIn{
		console: {State: SignInOther, Source: "an Anthropic Console organization"},
		`{"loggedIn":true,"authMethod":"claude.ai","storedClaudeAiLogin":true}`: {State: SignInOwn},
		`{"loggedIn":true,"authMethod":"api_key","storedClaudeAiLogin":true}`:   {State: SignInOther, Source: "another credential"},
		`{"loggedIn":false,"authMethod":"none"}`:                                {State: SignInNone},
		`not a report`:                                                          {State: SignInUnknown},
	} {
		writeFile(t, claude, body, 0o600)
		if got := signIn("claude"); got != want || got.Ready() != (want.State == SignInOwn) {
			t.Errorf("claude %s = %+v, want %+v", body, got, want)
		}
	}
	writeFile(t, claude, console, 0o600)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "fixture")
	if got := signIn("claude"); got != (SignIn{State: SignInOther, Source: "a token in the environment"}) {
		t.Errorf("claude with a token = %+v", got)
	}
	writeFile(t, filepath.Join(w.prepare(t, "worker", "codex").Root, "signed"), "", 0o600)
	if got := signIn("codex"); got != (SignIn{State: SignInOwn}) {
		t.Errorf("codex = %+v", got)
	}
	for account, want := range map[string]SignInState{"normal": SignInShared, "someone else": SignInUnknown} {
		writeFile(t, filepath.Join(w.bin, "agy-signed"), "Signed in as "+account+"\n", 0o600)
		if got := signIn("agy"); got != (SignIn{State: want}) {
			t.Errorf("agy as %s = %+v", account, got)
		}
	}
}

func TestCheckDirectoryRefusesTheHomeAsAProject(t *testing.T) {
	w := newWorld(t)
	repository, plain := filepath.Join(w.home, "dev", "repo", "sub"), filepath.Join(w.home, "notes", "sub")
	outside := t.TempDir()
	for _, dir := range []string{repository, plain} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A linked worktree has a .git file.
	writeFile(t, filepath.Join(filepath.Dir(repository), ".git"), "gitdir: /elsewhere", 0o600)
	check := func(dir string, want map[string]error) {
		t.Helper()
		for _, provider := range []string{"claude", "codex", "agy"} {
			if err := CheckDirectory(provider, dir); !errors.Is(err, want[provider]) {
				t.Errorf("%s in %s: %v, want %v", provider, dir, err, want[provider])
			}
		}
	}
	all := map[string]error{"claude": ErrHomeDirectory, "codex": ErrHomeDirectory, "agy": ErrHomeDirectory}
	check(w.home, all)
	check(repository, nil)
	check(outside, nil)
	check(plain, map[string]error{"claude": ErrHomeDirectory})
	if err := os.Mkdir(filepath.Join(w.home, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	check(plain, all)
	check(repository, nil)
}
