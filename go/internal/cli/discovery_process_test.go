package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (w *cliProcessWorld) requireHint(text, hint string, args ...string) string {
	w.t.Helper()
	got := w.run(args...)
	if got.ExitCode != 0 || !strings.Contains(string(got.Stdout), text) || string(got.Stderr) != hint {
		w.t.Fatalf("%q: exit %d stdout %q stderr %q", args, got.ExitCode, got.Stdout, got.Stderr)
	}
	return string(got.Stdout)
}

func TestSavedIdentityHintProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		w.requireHint("Created saved identity 'Team Lead'", "hint: receive work for this saved identity with "+w.binary+" x listen --identity='Team Lead'\n", "identity", "create", "Team Lead")
		w.requireHint("Saved identity 'Team Lead' already exists", "", "identity", "create", "Team Lead")
		got := w.run("--json", "identity", "create", "Machine")
		if got.ExitCode != 0 || len(got.Stderr) != 0 || jsonValue(t, got.Stdout).(map[string]any)["created"] != true {
			t.Fatalf("JSON create: %q %q", got.Stdout, got.Stderr)
		}
		w.env["TMT_HINTS"] = "off"
		w.requireHint("Created saved identity 'No Hint'", "", "identity", "create", "No Hint")
		failed := w.run("identity", "create", "   ")
		if failed.ExitCode == 0 || strings.Contains(string(failed.Stderr), "hint: receive work") {
			t.Fatalf("invalid name: exit %d, %q", failed.ExitCode, failed.Stderr)
		}
	})
}

func TestOfflineInboxHintProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		const name = "Team's Lead"
		if got := w.run("identity", "create", name); got.ExitCode != 0 {
			t.Fatalf("create: %q", got.Stderr)
		}
		w.env["TMT_HINTS"] = "off"
		queued := w.requireHint("for "+name+" without a live endpoint", "", "talk", name, "do not deliver", "--detach")
		if !strings.Contains(queued, w.binary+" inbox --identity") || !strings.Contains(queued, w.binary+" x show") || strings.Contains(queued, w.binary+" resume") {
			t.Fatalf("offline receipt %q", queued)
		}
		unknown := w.run("talk", "Missing", "do not deliver")
		if unknown.ExitCode != 3 || strings.Contains(string(unknown.Stderr), "--inbox") {
			t.Fatalf("missing: exit %d %q", unknown.ExitCode, unknown.Stderr)
		}
	})
}

func TestRetiredOfficeProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		for _, args := range [][]string{{"office"}, {"office", "status"}} {
			got := w.run(args...)
			if got.ExitCode != 1 || !strings.Contains(string(got.Stderr), "unrecognized subcommand 'office'") {
				t.Fatalf("%q: exit %d %q", args, got.ExitCode, got.Stderr)
			}
			w.commandError(1, "USAGE_ERROR", append([]string{"--json"}, args...)...)
		}
		w.requireNoDatabase()
		requireAbsentPath(t, filepath.Join(w.root, "office"))
	})
}

func TestTemporaryBindingHintProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, _ := w.paneCaller()
		hint := "hint: this temporary identity ends with its pane; keep it with " + w.binary + " identity create -- 'First Agent'; use -s when binding\n"
		first := caller.requireHint("Bound temporary identity 'First Agent'", hint, "name", "First Agent")
		if repeated := caller.requireHint("", "", "name", "First Agent"); repeated != first {
			t.Fatalf("repeat %q, first %q", repeated, first)
		}
		caller.requireHint("Bound saved identity 'First Agent'", "", "name", "First Agent", "-s")
		who := caller.jsonCommand("whoami")
		if who["bound"] != true || who["lifetime"] != "saved" {
			t.Fatalf("promoted caller %v", who)
		}
	})
}

func TestSavedBindingHintProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		caller, _ := w.paneCaller()
		caller.requireHint("Bound saved identity 'Saved Agent'", "hint: receive work for this saved identity with "+w.binary+" x listen --identity='Saved Agent'\n", "name", "-s", "Saved Agent")
		caller.requireHint("", "", "name", "-s", "Saved Agent")
	})
}

func TestDiscoverySourceProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		check := func(host, status string, truncated bool, args ...string) {
			t.Helper()
			doc := w.jsonCommand(append([]string{"discover"}, args...)...)
			sources := doc["sources"].([]any)
			if doc["version"] != float64(1) || len(sources) != 1 || doc["truncated"] != truncated || len(doc["candidates"].([]any)) != 0 {
				t.Fatalf("discovery %v", doc)
			}
			source := sources[0].(map[string]any)
			if source["host"] != host || source["status"] != status {
				t.Fatalf("source %v", source)
			}
			w.requireNoDatabase()
		}
		check("herdr", "unsupported", false, "--host", "herdr")
		w.requireNoTmux()
		raw, err := os.ReadFile("../../../contracts/discovery-v1.json")
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range jsonValue(t, raw).(map[string]any)["states"].([]any) {
			state := item.(map[string]any)
			if state["host"] == "tmux" && state["source"] == "offline" {
				check(state["host"].(string), state["source"].(string), true, "--socket", filepath.Join(w.sandbox, "absent.sock"))
				if log, err := os.ReadFile(w.tripwire); err != nil || len(log) == 0 {
					t.Fatalf("expected tmux probe: %q (%v)", log, err)
				}
				return
			}
		}
		t.Fatal("missing offline tmux state in discovery contract")
	})
}

func TestAddSelectorPreflightProcess(t *testing.T) {
	t.Parallel()
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		unchanged := w.unchangedSandbox()
		got := w.run("add", "worker", "%99", "--json")
		if got.ExitCode != 1 || len(got.Stderr) != 0 {
			t.Fatalf("legacy order: exit %d stderr %q", got.ExitCode, got.Stderr)
		}
		requireJSONEqual(t, "legacy order", jsonValue(t, got.Stdout), map[string]any{"error": map[string]any{"code": "LEGACY_ADD_ORDER", "message": "The v4 add argument order is no longer supported.", "suggestion": "Use: " + w.binary + " add %99 worker"}})
		unchanged()
		for _, args := range [][]string{{"add", "%1", "worker", "--expect", "bad"}, {"add", "%1", "--identity", "worker", "--expect", strings.Repeat("a", 64)}, {"add", "%1", "worker", "--socket", "/tmp/not-used"}} {
			w.preflightError(1, "USAGE_ERROR", args...)
			unchanged()
		}
	})
}

func TestPaneBeforeConfigProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		if err := os.Mkdir(w.root, 0700); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{w.config: "{ malformed global config", filepath.Join(w.sandbox, w.binary+".json"): "{ malformed local config"}
		for path, body := range files {
			publishFixtureFile(t, path, []byte(body))
		}
		w.calibrateTripwire()
		for _, args := range [][]string{{"name", "bad\x7f"}, {"this", "bad\x7f"}, {"add", "%99", "bad\x7f"}, {"whoami"}, {"unbind"}} {
			w.preflightError(3, "PANE_NOT_FOUND", args...)
			w.requireNoDatabase()
			for path, want := range files {
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Fatalf("%s after %q: %q %v", path, args, got, err)
				}
			}
		}
		if log, err := os.ReadFile(w.tripwire); err != nil || len(log) == 0 {
			t.Fatalf("expected tmux probe: %q (%v)", log, err)
		}
	})
}
