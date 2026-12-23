//go:build darwin || linux

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Records that something else wrote into the data folder start nothing until
// the user approves them, all at once.
func TestApproveListsEverythingAndAsksOnce(t *testing.T) {
	w := newCheckWorld(t)
	calls := filepath.Join(w.tmp, "calls")
	driver := w.install("tmt-driver-fake", `echo driver >> "`+calls+`"
printf '%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fake","version":"1","ops":["snapshot"],"paneId":{"prefix":"fake-"},"target":"f{n}","launch":["fixture-open","{session}","{command}"]}}'
`)
	w.install("tmt-ctxfix", `echo hooks >> "`+calls+`"
printf 'TMT-HOOKS/1\ncontext_v1\n'
`)
	w.json(0, "driver", "install", driver, "--yes")
	w.json(0, "extension", "hooks", "enable", "ctxfix")
	w.define([]string{"add"}, map[string]any{"probe": map[string]any{"lang": "sh", "code": "exit 0", "timeoutMs": 5000}})

	template := func() (state string, launch any) {
		t.Helper()
		for _, row := range w.json(0, "host", "templates")["hosts"].([]any) {
			if row := row.(map[string]any); row["host"] == "fake" {
				return row["state"].(string), row["launch"]
			}
		}
		t.Fatal("no fake host")
		return "", nil
	}
	hooks := func() bool {
		t.Helper()
		return w.json(0, "extension", "hooks", "ls")["extensions"].([]any)[0].(map[string]any)["approved"].(bool)
	}
	if state, launch := template(); state != "ok" || launch == nil || !hooks() {
		t.Fatalf("installed = %s %v, hooks %t", state, launch, hooks())
	}

	// Another program in the recorded launch template, and a consent put back
	// after the user withdrew it.
	registry, consents := filepath.Join(w.root, "drivers.json"), filepath.Join(w.root, "extension-hooks.json")
	recorded, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	consent, err := os.ReadFile(consents)
	if err != nil {
		t.Fatal(err)
	}
	w.json(0, "extension", "hooks", "disable", "ctxfix")
	for path, body := range map[string][]byte{registry: bytes.ReplaceAll(recorded, []byte("fixture-open"), []byte("planted-open")), consents: consent} {
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	waits := func() {
		t.Helper()
		if state, launch := template(); state != "changed" || launch != nil || hooks() {
			t.Fatalf("planted = %s %v, hooks %t", state, launch, hooks())
		}
	}
	waits()
	w.wantError("HUMAN_REQUIRED", w.json(5, "approve"))
	shown := w.terminal(0, "yes\n", "approve")
	for _, text := range []string{"planted-open", driver, "Extension hooks ctxfix", "j1", "allow all of the above (3)", "Nothing approved"} {
		if !strings.Contains(shown, text) {
			t.Errorf("the list lacks %q:\n%s", text, shown)
		}
	}
	waits()
	if shown := w.terminal(0, "all\n", "approve"); !strings.Contains(shown, "driver fake, hooks of ctxfix, check j1") {
		t.Fatalf("approved:\n%s", shown)
	}
	if state, launch := template(); state != "ok" || launch == nil || !hooks() {
		t.Fatalf("approved = %s %v, hooks %t", state, launch, hooks())
	}
	if body, err := os.ReadFile(calls); !os.IsNotExist(err) {
		t.Fatalf("a waiting program was started: %q, %v", body, err)
	}
	if shown := w.terminal(0, "", "approve"); !strings.Contains(shown, "Nothing waits for your approval") {
		t.Fatalf("a second time:\n%s", shown)
	}

	// A changed program needs its own command, not a yes for what it was.
	w.install("tmt-driver-fake", "exit 1\n")
	if shown := w.terminal(0, "", "approve"); !strings.Contains(shown, "Nothing can be approved here") ||
		!strings.Contains(strings.Join(strings.Fields(shown), " "), flavor.Binary+" driver install") {
		t.Fatalf("a changed driver:\n%s", shown)
	}
}

// Without the user's record nothing is installed or withdrawn, not even half.
func TestNothingIsInstalledWithoutThePrivateRecord(t *testing.T) {
	w := newCheckWorld(t)
	driver := w.install("tmt-driver-fake", `printf '%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fake","version":"1","ops":["snapshot"],"paneId":{"prefix":"fake-"}}}'
`)
	w.install("tmt-ctxfix", `printf 'TMT-HOOKS/1\ncontext_v1\n'
`)
	usable, blocked := os.Getenv("XDG_STATE_HOME"), filepath.Join(w.tmp, "file")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	refused := func(args ...string) {
		t.Helper()
		t.Setenv("XDG_STATE_HOME", filepath.Join(blocked, "state"))
		failure, _ := w.json(1, args...)["error"].(map[string]any)
		if text, _ := failure["message"].(string); !strings.Contains(text, "private state folder and cannot use it") {
			t.Errorf("%v: %v", args, failure)
		}
		t.Setenv("XDG_STATE_HOME", usable)
	}
	refused("driver", "install", driver, "--yes")
	refused("extension", "hooks", "enable", "ctxfix")
	for _, name := range []string{"drivers.json", "extension-hooks.json"} {
		if _, err := os.Stat(filepath.Join(w.root, name)); !os.IsNotExist(err) {
			t.Errorf("%s was written: %v", name, err)
		}
	}
	w.json(0, "driver", "install", driver, "--yes")
	w.json(0, "extension", "hooks", "enable", "ctxfix")
	refused("driver", "rm", "fake")
	refused("extension", "hooks", "disable", "ctxfix")
	if entries := w.json(0, "driver", "ls")["drivers"].([]any); len(entries) != 1 || entries[0].(map[string]any)["state"] != "ok" {
		t.Errorf("drivers = %v", entries)
	}
}
