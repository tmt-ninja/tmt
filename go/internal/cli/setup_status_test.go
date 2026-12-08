package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestSetupStatusReadsNativeSettingsAndConsentWithoutWrites(t *testing.T) {
	type fixture struct {
		world, root string
		env         map[string]string
		files       map[string][]byte
	}
	prepare := func(t *testing.T, native bool) fixture {
		t.Helper()
		world := t.TempDir()
		env := installProviderFixture(t, world)
		root := filepath.Join(world, "go-state")
		if native {
			root = env["TMT_HOME"]
		}
		claude := filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json")
		codex := filepath.Join(env["CODEX_HOME"], "hooks.json")
		agy := filepath.Join(env["HOME"], ".gemini", "config", "hooks.json")
		actualAgy := filepath.Join(world, "owned-hooks.json")
		record := map[string]any{"version": 1, "hooks": []map[string]any{
			{"driver": "claude", "settings": claude, "launcher": "/private/fixture/tmt", "usage": false},
		}, "perLaunch": []map[string]any{{"driver": "pi", "usage": true}}}
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{
			claude:                                   []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/private/fixture/tmt' __hook claude","timeout":3}]}]}}`),
			codex:                                    []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/private/fixture/tmt' __hook codex","timeout":3}]}]}}`),
			actualAgy:                                []byte(`{"tmt":{"Stop":[{"type":"command","command":"'/private/fixture/tmt' __hook agy","timeout":3}]}}`),
			filepath.Join(root, "setup-record.json"): raw,
		}
		for file, body := range files {
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Dir(agy), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(actualAgy, agy); err != nil {
			t.Fatal(err)
		}
		return fixture{world, root, env, files}
	}
	installAllowanceFixture := func(t *testing.T, f fixture) {
		t.Helper()
		hash := sha256.New()
		mod := filepath.Join(f.env["CLAUDE_CONFIG_DIR"], "skills", "tmt-allowance")
		for _, name := range []string{".claude-plugin/plugin.json", "hooks/hooks.json", "hooks/register.mjs"} {
			source := filepath.Join("..", "..", "..", "drivers", "claude", "plugins", "tmt-allowance", name)
			body, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(hash, "%s\x00%d\x00", name, len(body))
			hash.Write(body)
			target := filepath.Join(mod, name)
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, body, 0600); err != nil {
				t.Fatal(err)
			}
			f.files[target] = body
		}
		markerPath := filepath.Join(mod, ".tmt-managed.json")
		marker := []byte(fmt.Sprintf(`{"owner":"tmt","digest":"%x"}`, hash.Sum(nil)))
		if err := os.WriteFile(markerPath, marker, 0600); err != nil {
			t.Fatal(err)
		}
		f.files[markerPath] = marker
		recordPath := filepath.Join(f.root, "setup-record.json")
		enabled := bytes.Replace(f.files[recordPath], []byte(`"usage":false`), []byte(`"usage":true`), 1)
		if err := os.WriteFile(recordPath, enabled, 0600); err != nil {
			t.Fatal(err)
		}
		f.files[recordPath] = enabled
	}
	observeAllowance := func(t *testing.T, f fixture) {
		t.Helper()
		metadata := filepath.Join(f.env["CLAUDE_CONFIG_DIR"], ".claude.json")
		allowance := filepath.Join(f.root, "claude", "allowance.json")
		for path, body := range map[string]string{
			metadata:  `{"oauthAccount":{"accountUuid":"fixture-account"}}`,
			allowance: `{"version":2,"accounts":{"fixture-account":{"provider":"claude","observedAtMs":1,"windows":[]}}}`,
		} {
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			f.files[path] = []byte(body)
		}
	}
	goFixture := prepare(t, false)
	for name, value := range goFixture.env {
		t.Setenv(name, value)
	}
	t.Setenv(flavor.EnvHome, goFixture.root)

	run := func(t *testing.T, f fixture, executable string, want int, args ...string) []byte {
		t.Helper()
		if executable == "" {
			var stdout, stderr bytes.Buffer
			if got := systemApplication().run(t.Context(), args, &stdout, &stderr); got != want || stderr.Len() != 0 {
				t.Fatalf("Go %v: %d %s %s", args, got, &stdout, &stderr)
			}
			return stdout.Bytes()
		}
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = f.world
		cmd.Env = tmuxtest.GuardEnv()
		for key, value := range f.env {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		body, err := clitest.Output(cmd)
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != want {
				t.Fatalf("native %v = %v %s", args, err, body)
			}
		} else if want != 0 {
			t.Fatalf("native %v unexpectedly passed: %s", args, body)
		}
		return body
	}
	decode := func(t *testing.T, f fixture, body []byte) setupStatusReport {
		t.Helper()
		var report setupStatusReport
		if err := json.Unmarshal(body, &report); err != nil || len(report.Integrations) == 0 {
			t.Fatalf("status report = %s (%v)", body, err)
		}
		for i, row := range report.Integrations {
			if row.SettingsPath != "" {
				rel, err := filepath.Rel(f.world, row.SettingsPath)
				if err != nil || strings.HasPrefix(rel, "../") {
					t.Fatalf("settings path outside fixture: %s (%v)", row.SettingsPath, err)
				}
				report.Integrations[i].SettingsPath = rel
			}
			report.Integrations[i].Diagnostic = strings.ReplaceAll(row.Diagnostic, flavor.Binary+" setup ", "tmt setup ")
		}
		return report
	}
	checkFiles := func(t *testing.T, f fixture) {
		t.Helper()
		for path, before := range f.files {
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
				t.Fatalf("status changed %s: %q (%v)", path, after, err)
			}
		}
		for _, database := range []string{"tmt.db", "tmt-go.db"} {
			if _, err := os.Lstat(filepath.Join(f.root, database)); !os.IsNotExist(err) {
				t.Fatalf("status opened %s: %v", database, err)
			}
		}
	}
	full := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "--status", "--json"))
	if len(full.Integrations) != 4 || full.Integrations[0].Provider != "claude" || full.Integrations[0].Usage ||
		full.Integrations[0].Mod == nil || full.Integrations[0].Mod.State != "absent" ||
		full.Integrations[1].Provider != "codex" || !full.Integrations[1].Usage ||
		full.Integrations[2].Provider != "agy" || !full.Integrations[2].Usage ||
		full.Integrations[3].Provider != "pi" || !full.Integrations[3].PerLaunch || !full.Integrations[3].Usage {
		t.Fatalf("combined status = %+v", full)
	}
	single := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "pi", "--status", "--json"))
	if len(single.Integrations) != 1 || !reflect.DeepEqual(single.Integrations[0], full.Integrations[3]) {
		t.Fatalf("explicit Pi status = %+v", single)
	}
	t.Run("provider settings write admission", func(t *testing.T) {
		// This is the consented settings writer. The status calls above
		// and below still require full read-only reports in both flavors.
		blocked := run(t, goFixture, "", 1, "setup", "claude", "--usage", "--yes", "--json")
		if flavor.NativeCompatible {
			if !bytes.Contains(blocked, []byte("launcher on PATH before setup")) {
				t.Fatalf("missing launcher refusal = %s", blocked)
			}
		} else {
			const refusal = `{"error":{"code":"ISOLATED_INSTALLATION_REFUSED","message":"This command changes shared installation state. Use the merged tmt build."}}` + "\n"
			if string(blocked) != refusal {
				t.Fatalf("isolated provider write refusal = %s", blocked)
			}
		}
	})
	checkFiles(t, goFixture)

	installAllowanceFixture(t, goFixture)
	allowance := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "claude", "--status", "--json"))
	row := allowance.Integrations[0]
	if !row.Usage || row.Mod == nil || row.Mod.State != "current" || !row.Mod.WaitingForFirstSession {
		t.Fatalf("native-shaped allowance fixture = %+v", row)
	}
	checkFiles(t, goFixture)

	observeAllowance(t, goFixture)
	observed := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "claude", "--status", "--json"))
	if observed.Integrations[0].Mod == nil || observed.Integrations[0].Mod.WaitingForFirstSession {
		t.Fatalf("observed allowance fixture = %+v", observed)
	}

	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native != "" {
		nativeFixture := prepare(t, true)
		for _, variant := range []struct {
			provider []string
			want     setupStatusReport
		}{{nil, full}, {[]string{"pi"}, single}} {
			args := append([]string{"setup", "--status", "--json"}, variant.provider...)
			if nativeReport := decode(t, nativeFixture, run(t, nativeFixture, native, 0, args...)); !reflect.DeepEqual(nativeReport, variant.want) {
				t.Fatalf("native status %+v, Go %+v", nativeReport, variant.want)
			}
		}
		checkFiles(t, nativeFixture)
		installAllowanceFixture(t, nativeFixture)
		if nativeAllowance := decode(t, nativeFixture, run(t, nativeFixture, native, 0, "setup", "claude", "--status", "--json")); !reflect.DeepEqual(nativeAllowance, allowance) {
			t.Fatalf("native allowance %+v, Go %+v", nativeAllowance, allowance)
		}
		observeAllowance(t, nativeFixture)
		if nativeObserved := decode(t, nativeFixture, run(t, nativeFixture, native, 0, "setup", "claude", "--status", "--json")); !reflect.DeepEqual(nativeObserved, observed) {
			t.Fatalf("native observed allowance %+v, Go %+v", nativeObserved, observed)
		}
		checkFiles(t, nativeFixture)
	}
	checkFiles(t, goFixture)

	codex := filepath.Join(goFixture.env["CODEX_HOME"], "hooks.json")
	if err := os.WriteFile(codex, []byte(`{"hooks":{"SessionStart":{}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	errorBody := run(t, goFixture, "", 1, "setup", "codex", "--status", "--json")
	if !bytes.Contains(errorBody, []byte("SETUP_ERROR")) {
		t.Fatalf("selected malformed status = %s", errorBody)
	}
	rows := decode(t, goFixture, run(t, goFixture, "", 0, "setup", "--status", "--json")).Integrations
	if rows[1].Usage || !strings.HasPrefix(rows[1].Diagnostic, "codex: Provider settings must be valid JSON") {
		t.Fatalf("aggregate malformed status = %+v", rows)
	}
}

// Exercise the consented setup command and its native record on disposable
// provider homes. Compare native setup/mod.rs and setup/record.rs publication.
func TestCodexSetupWritesOnlyConsentedNativeSettings(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (setup): they write provider or installation state, so they run only in GitHub Actions")
	}
	requireConsentedNativeSetup(t, "codex")
}

func TestAgySetupKeepsItsNativeSettingsLink(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (setup): they write provider or installation state, so they run only in GitHub Actions")
	}
	requireConsentedNativeSetup(t, "agy")
}

func TestClaudeSetupPublishesOnlyOwnedAllowance(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (setup): they write provider or installation state, so they run only in GitHub Actions")
	}
	requireConsentedNativeSetup(t, "claude")
}

func requireConsentedNativeSetup(t *testing.T, provider string) {
	t.Helper()
	if !flavor.NativeCompatible {
		t.Skip("provider file setup requires the merged nativecompat build")
	}
	type snapshot struct {
		settings, record, allowance string
	}
	runFixture := func(t *testing.T, native string) []snapshot {
		world, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		env := installProviderFixture(t, world)
		state := env["TMT_HOME"]
		if !flavor.NativeCompatible {
			state = filepath.Join(world, "go-state")
			env[flavor.EnvHome] = state
		}
		for key, value := range env {
			t.Setenv(key, value)
		}
		launcher := filepath.Join(env["PATH"], flavor.Binary)
		if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
			t.Fatal(err)
		}
		settings := filepath.Join(env["CODEX_HOME"], "hooks.json")
		if provider == "agy" {
			settings = filepath.Join(env["HOME"], ".gemini", "config", "hooks.json")
		}
		allowance := filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills", "tmt-allowance")
		if provider == "claude" {
			settings = filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json")
		}
		record := filepath.Join(state, "setup-record.json")
		if err := os.MkdirAll(filepath.Dir(settings), 0700); err != nil {
			t.Fatal(err)
		}
		sibling := filepath.Join(filepath.Dir(allowance), "personal-skill", "SKILL.md")
		if provider == "claude" {
			if err := os.MkdirAll(filepath.Dir(sibling), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(sibling, []byte("private sibling"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		const original = "{\n  \"unrelated\": { \"keep\": [1, 2] }\n}\n"
		target := settings
		if provider == "agy" {
			target = filepath.Join(world, "linked-setup-target.json")
			if err := os.Symlink(target, settings); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(target, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		read := func(path string) string {
			t.Helper()
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		call := func(want int, flags ...string) []byte {
			t.Helper()
			args := append([]string{"setup", provider, "--json"}, flags...)
			return runSetupFixtureCommand(t, world, env, native, want, args...)
		}
		if result := call(1); !bytes.Contains(result, []byte(`"code":"SETUP_CONSENT_REQUIRED"`)) {
			t.Fatalf("unapproved result = %s", result)
		}
		if _, err := os.Lstat(record); !errors.Is(err, os.ErrNotExist) || read(settings) != original {
			t.Fatalf("unapproved setup altered settings or created record: %v", err)
		}

		var snapshots []snapshot
		var current = original
		for i, step := range []struct {
			flags                   []string
			changed, removed, usage bool
		}{
			{nil, true, false, true},
			{nil, false, false, true},
			{[]string{"--no-usage"}, false, false, false},
			{nil, false, false, false},
			{[]string{"--usage"}, false, false, true},
			{[]string{"--remove"}, true, true, false},
			{[]string{"--remove"}, false, true, false},
		} {
			var wantMod string
			if provider == "claude" {
				switch i {
				case 0, 4:
					wantMod = "installed"
				case 1:
					if err := os.WriteFile(filepath.Join(allowance, "hooks", "register.mjs"), []byte("stale fixture"), 0600); err != nil {
						t.Fatal(err)
					}
					wantMod = "refreshed"
				case 2, 5:
					wantMod = "removed"
				}
			}
			result := call(0, append([]string{"--yes"}, step.flags...)...)
			var change install.SetupChange
			decoder := json.NewDecoder(bytes.NewReader(result))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&change); err != nil {
				t.Fatalf("setup result %s: %v", result, err)
			}
			if change.Provider != provider || change.Launcher != launcher || change.SettingsPath != settings ||
				change.Changed != step.changed || change.Removed != step.removed || change.Usage != step.usage ||
				(change.Backup != nil) != step.changed || (change.Diagnostic == "") != step.usage {
				t.Fatalf("setup flags %v report = %+v, want %+v", step.flags, change, step)
			}
			if change.Backup != nil {
				if filepath.Dir(*change.Backup) != filepath.Join(filepath.Dir(settings), ".tmt-setup-backups") ||
					read(*change.Backup) != current {
					t.Fatalf("setup backup did not preserve exact prior bytes: %v", change.Backup)
				}
			}
			next := read(settings)
			if step.changed == (next == current) || step.removed && next != original ||
				!step.removed && !strings.Contains(next, ` __hook `+provider+`"`) {
				t.Fatalf("setup settings %v = %q", step.flags, next)
			}
			if provider == "agy" {
				if link, err := os.Readlink(settings); err != nil || link != target {
					t.Fatalf("Agy settings link = %q, %v; want %q", link, err, target)
				}
			}
			var moduleBytes string
			if provider == "claude" {
				if wantMod == "" {
					if change.Mod != nil {
						t.Fatalf("unexpected allowance change %+v", change.Mod)
					}
				} else if change.Mod == nil || change.Mod.Status != wantMod || change.Mod.Path != allowance {
					t.Fatalf("allowance = %+v, want %s at %s", change.Mod, wantMod, allowance)
				}
				if step.usage {
					for _, file := range []string{".tmt-managed.json", ".claude-plugin/plugin.json", "hooks/hooks.json", "hooks/register.mjs"} {
						moduleBytes += read(filepath.Join(allowance, file)) + "\x00"
					}
				} else if _, err := os.Lstat(allowance); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("allowance directory remains after removal: %v", err)
				}
			}
			current = next
			snapshots = append(snapshots, snapshot{
				strings.ReplaceAll(next, world, "/PRIVATE"),
				strings.ReplaceAll(read(record), world, "/PRIVATE"),
				moduleBytes,
			})
		}

		if provider == "claude" {
			if read(sibling) != "private sibling" {
				t.Fatal("setup changed a neighboring skill")
			}
			// Ben's decision of 12-08, held against native as well: what is
			// at the mod's path and is not TMT's is left as it is, the hooks
			// and the record are written as usual and setup says so; a
			// configuration directory that is a link is followed. Before the
			// decision this test held Go's two refusals here, exit 1 with
			// "unowned Claude allowance" and "linked Claude setup path".
			decode := func(result []byte) install.SetupChange {
				t.Helper()
				var change install.SetupChange
				decoder := json.NewDecoder(bytes.NewReader(result))
				decoder.DisallowUnknownFields()
				if err := decoder.Decode(&change); err != nil {
					t.Fatalf("setup result %s: %v", result, err)
				}
				return change
			}
			// What the record says about this provider: whether it is named
			// and with which usage choice.
			recorded := func() (named, usage bool) {
				t.Helper()
				var document struct {
					Hooks []struct {
						Driver string `json:"driver"`
						Usage  *bool  `json:"usage"`
					} `json:"hooks"`
				}
				if err := json.Unmarshal([]byte(read(record)), &document); err != nil {
					t.Fatalf("setup record %q: %v", read(record), err)
				}
				for _, hook := range document.Hooks {
					if hook.Driver == provider {
						return true, hook.Usage != nil && *hook.Usage
					}
				}
				return false, false
			}
			blocked := func(name string) {
				t.Helper()
				// The refusals this row replaces held the record untouched.
				// A blocked setup writes it, and --remove puts it back.
				recordBefore := read(record)
				human := string(runSetupFixtureCommand(t, world, env, native, 0, "setup", provider, "--yes"))
				for _, sentence := range []string{
					"Leaves " + allowance + " as it is: it is not TMT's, so the claude mod is not installed.",
					"Left " + allowance + " as it is: it is not TMT's, so the claude mod was not installed",
				} {
					if !strings.Contains(human, sentence) {
						t.Fatalf("%s: setup output lacks %q: %s", name, sentence, human)
					}
				}
				if !strings.Contains(read(settings), ` __hook `+provider+`"`) {
					t.Fatalf("%s: the hooks were not written: %q", name, read(settings))
				}
				if named, usage := recorded(); !named || !usage {
					t.Fatalf("%s: the record after a blocked setup names the provider %v with usage %v: %q", name, named, usage, read(record))
				}
				change := decode(call(0, "--yes"))
				if change.Changed || change.Removed || !change.Usage || change.Mod == nil ||
					change.Mod.Status != install.SetupModBlocked || change.Mod.Path != allowance || change.Mod.Note != "" {
					t.Fatalf("%s: setup over a path that is not TMT's = %+v, mod %+v", name, change, change.Mod)
				}
				change = decode(call(0, "--yes", "--remove"))
				if !change.Changed || !change.Removed || change.Mod != nil || read(settings) != original {
					t.Fatalf("%s: removal beside a path that is not TMT's = %+v, mod %+v", name, change, change.Mod)
				}
				if after := read(record); after != recordBefore {
					t.Fatalf("%s: the record after --remove = %q, want it as before the row %q", name, after, recordBefore)
				}
				if read(sibling) != "private sibling" {
					t.Fatalf("%s: setup changed a neighboring skill", name)
				}
			}
			if err := os.Mkdir(allowance, 0700); err != nil {
				t.Fatal(err)
			}
			foreign := filepath.Join(allowance, "foreign")
			if err := os.WriteFile(foreign, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			blocked("foreign directory")
			if entries, err := os.ReadDir(allowance); err != nil || len(entries) != 1 || read(foreign) != "untouched" {
				t.Fatalf("foreign directory changed: %v %v", entries, err)
			}
			if err := os.Remove(foreign); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(allowance); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(world, "foreign-dir")
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, allowance); err != nil {
				t.Fatal(err)
			}
			blocked("linked mod path")
			if link, err := os.Readlink(allowance); err != nil || link != target {
				t.Fatalf("linked mod path = %q, %v", link, err)
			}
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
				t.Fatalf("linked target changed: %v %v", entries, err)
			}
			if err := os.Remove(allowance); err != nil {
				t.Fatal(err)
			}
			if native != "" {
				return snapshots
			}
			// Go only from here. A configuration directory that is a link is
			// followed, as native follows it by reading
			// (setup/publication.rs apply :139). It cannot be held against
			// native through this harness: clitest refuses to start a
			// command whose CLAUDE_CONFIG_DIR crosses a link ("temporary
			// path crosses a symlink or non-directory", run 48009438653).
			config := filepath.Dir(settings)
			dotfiles := filepath.Join(world, "dotfiles-claude")
			if err := os.Rename(config, dotfiles); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dotfiles, config); err != nil {
				t.Fatal(err)
			}
			change := decode(call(0, "--yes"))
			if !change.Changed || change.Removed || change.Mod == nil || change.Mod.Status != "installed" || change.Mod.Path != allowance ||
				!strings.Contains(read(filepath.Join(dotfiles, "settings.json")), ` __hook `+provider+`"`) {
				t.Fatalf("setup through a linked configuration directory = %+v, mod %+v", change, change.Mod)
			}
			if _, err := os.Lstat(filepath.Join(dotfiles, "skills", "tmt-allowance", ".tmt-managed.json")); err != nil {
				t.Fatalf("the mod was not installed through the link: %v", err)
			}
			change = decode(call(0, "--yes", "--remove"))
			if !change.Changed || !change.Removed || change.Mod == nil || change.Mod.Status != "removed" ||
				read(filepath.Join(dotfiles, "settings.json")) != original {
				t.Fatalf("removal through a linked configuration directory = %+v, mod %+v", change, change.Mod)
			}
			if _, err := os.Lstat(filepath.Join(dotfiles, "skills", "tmt-allowance")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the mod remains behind the link: %v", err)
			}
			if link, err := os.Readlink(config); err != nil || link != dotfiles || read(sibling) != "private sibling" {
				t.Fatalf("the linked configuration directory changed: %q, %v", link, err)
			}
			if err := os.Remove(config); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(dotfiles, config); err != nil {
				t.Fatal(err)
			}
			// A linked or unowned entry INSIDE TMT's own
			// copy is still an error (labelled in PORTING).
			before := read(record)
			if err := os.Mkdir(allowance, 0700); err != nil {
				t.Fatal(err)
			}
			marker, _, _ := strings.Cut(snapshots[0].allowance, "\x00")
			if err := os.WriteFile(filepath.Join(allowance, ".tmt-managed.json"), []byte(marker), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(allowance, "hooks")); err != nil {
				t.Fatal(err)
			}
			if result := call(1, "--yes", "--remove"); !bytes.Contains(result, []byte("linked or unowned Claude allowance entry")) ||
				read(settings) != original || read(record) != before || read(sibling) != "private sibling" {
				t.Fatalf("linked descendant refusal = %s", result)
			}
			return snapshots
		}
		if provider == "agy" {
			return snapshots
		}
		target = filepath.Join(world, "foreign-settings.json")
		if err := os.WriteFile(target, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(settings); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, settings); err != nil {
			t.Fatal(err)
		}
		if result := call(1, "--yes"); !bytes.Contains(result, []byte(`"code":"SETUP_ERROR"`)) {
			t.Fatalf("symlink setup result = %s", result)
		}
		if link, err := os.Readlink(settings); err != nil || link != target || read(target) != original {
			t.Fatalf("setup touched refused symlink or target: %q, %v", link, err)
		}
		return snapshots
	}

	var goSnapshots []snapshot
	t.Run("Go", func(t *testing.T) { goSnapshots = runFixture(t, "") })
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		t.Run("native", func(t *testing.T) {
			nativeSnapshots := runFixture(t, native)
			if !reflect.DeepEqual(goSnapshots, nativeSnapshots) {
				t.Fatalf("native settings and record differ:\nGo %q\nnative %q", goSnapshots, nativeSnapshots)
			}
		})
	}
}

func runSetupFixtureCommand(t *testing.T, world string, env map[string]string, native string, want int, args ...string) []byte {
	t.Helper()
	var stdout, stderr bytes.Buffer
	status := 0
	if native == "" {
		status = systemApplication().run(t.Context(), args, &stdout, &stderr)
	} else {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, native, args...)
		cmd.Dir = world
		cmd.Env = tmuxtest.GuardEnv()
		for key, value := range env {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
		cmd.Stderr = &stderr
		data, err := clitest.Output(cmd)
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatal(err)
			}
			status = exit.ExitCode()
		}
		stdout.Write(data)
	}
	if status != want || stderr.Len() != 0 {
		t.Fatalf("%v = %d %q %q, want status %d", args, status, &stdout, &stderr, want)
	}
	return stdout.Bytes()
}

// Native setup_command.rs::run_per_launch owns only the consent record.
func TestPiSetupOnlyPublishesPerLaunchConsent(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (setup): they write provider or installation state, so they run only in GitHub Actions")
	}
	runFixture := func(t *testing.T, native string) []string {
		world := t.TempDir()
		env := installProviderFixture(t, world)
		state := env["TMT_HOME"]
		if !flavor.NativeCompatible {
			state = filepath.Join(world, "go-state")
			env[flavor.EnvHome] = state
		}
		for key, value := range env {
			t.Setenv(key, value)
		}
		if err := os.MkdirAll(state, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(env["PI_CODING_AGENT_DIR"], 0700); err != nil {
			t.Fatal(err)
		}
		// Per-launch setup never changes the provider's settings directory.
		const sentinel = "private provider fixture"
		providerSettings := filepath.Join(env["PI_CODING_AGENT_DIR"], "settings.json")
		if err := os.WriteFile(providerSettings, []byte(sentinel), 0600); err != nil {
			t.Fatal(err)
		}
		hooks := filepath.Join(state, "setup-record.json")
		const prior = `{"version":1,"hooks":[{"driver":"codex","settings":"/fixture/hooks.json","launcher":"/fixture/tmt","usage":false}],"perLaunch":[{"driver":"other","usage":true}]}`
		if err := os.WriteFile(hooks, []byte(prior), 0600); err != nil {
			t.Fatal(err)
		}
		call := func(want int, flags ...string) []byte {
			t.Helper()
			return runSetupFixtureCommand(t, world, env, native, want, append([]string{"setup", "pi", "--json"}, flags...)...)
		}
		if denied := call(1); !bytes.Contains(denied, []byte(`"code":"SETUP_CONSENT_REQUIRED"`)) {
			t.Fatalf("Pi consent refusal = %s", denied)
		}
		if body, err := os.ReadFile(hooks); err != nil || string(body) != prior {
			t.Fatalf("missing consent altered the setup record: %v", err)
		}
		var records []string
		var previous os.FileInfo
		for _, step := range []struct {
			flags                   []string
			changed, removed, usage bool
		}{
			{nil, true, false, true},
			{nil, false, false, true},
			{[]string{"--no-usage"}, true, false, false},
			{nil, false, false, false},
			{[]string{"--usage"}, true, false, true},
			{[]string{"--remove"}, true, true, false},
			{[]string{"--remove"}, false, true, false},
		} {
			result := call(0, append([]string{"--yes"}, step.flags...)...)
			want := map[string]any{"provider": "pi", "changed": step.changed,
				"removed": step.removed, "perLaunch": true, "usage": step.usage}
			if !step.usage {
				want["diagnostic"] = "pi: consumption collection is off; enable it with: " + flavor.Binary + " setup pi --usage"
			}
			var got map[string]any
			if err := json.Unmarshal(result, &got); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("Pi %v report = %s, %v; want %v", step.flags, result, err, want)
			}
			record, err := os.ReadFile(hooks)
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(hooks)
			if err != nil {
				t.Fatal(err)
			}
			if !step.changed && (!os.SameFile(info, previous) || string(record) != records[len(records)-1]) {
				t.Fatalf("idempotent Pi step %v rewrote the setup record", step.flags)
			}
			previous = info
			records = append(records, string(record))
		}
		if body, err := os.ReadFile(providerSettings); err != nil || string(body) != sentinel {
			t.Fatalf("Pi setup altered the provider fixture: %v", err)
		}
		if entries, err := os.ReadDir(env["PI_CODING_AGENT_DIR"]); err != nil || len(entries) != 1 || entries[0].Name() != "settings.json" {
			t.Fatalf("Pi setup created provider files: %v, %v", entries, err)
		}
		return records
	}

	var goRecords []string
	t.Run("Go", func(t *testing.T) { goRecords = runFixture(t, "") })
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		t.Run("native", func(t *testing.T) {
			if nativeRecords := runFixture(t, native); !reflect.DeepEqual(goRecords, nativeRecords) {
				t.Fatalf("Pi setup record differs from native: Go %q, native %q", goRecords, nativeRecords)
			}
		})
	}
}
