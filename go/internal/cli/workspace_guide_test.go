package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestGuideTakesEnterANumberOrStops(t *testing.T) {
	for typed, want := range map[string]int{"\n": 1, "3\n": 2, "nine\n0\n4\n1\n": 0} {
		var out bytes.Buffer
		got, err := guide{in: strings.NewReader(typed), out: &out}.choose("Which one?", 3, 1)
		if err != nil || got != want {
			t.Errorf("%q chose %d, %v; want %d\n%s", typed, got, err, want, &out)
		}
	}
	for _, typed := range []string{"", "q\n", "no\n", "12"} {
		if got, err := (guide{in: strings.NewReader(typed), out: &bytes.Buffer{}}).choose("Which one?", 3, 1); !errors.Is(err, errGuideStopped) {
			t.Errorf("%q chose %d, %v; want a stop", typed, got, err)
		}
	}
}

func TestNamedWorkspaceKeepsHeadlessUnlessAHostIsChosen(t *testing.T) {
	world := t.TempDir()
	root := filepath.Join(world, "state")
	t.Setenv("HOME", world)
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	dir := filepath.Join(root, "workspace", "pty")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	fixture := strings.Replace(builtinFixture, `"channel":false`, `"channel":false,"headless":true`, 1)
	if err := os.WriteFile(filepath.Join(dir, "latest.json"), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		var out, diagnostic bytes.Buffer
		if status := systemApplication().run(t.Context(), append(args, "--json"), &out, &diagnostic); status != 0 || diagnostic.Len() != 0 {
			t.Fatalf("%v: %d %s %s", args, status, &out, &diagnostic)
		}
		return out.String()
	}
	run("workspace", "save", "--host", "pty", "trial")
	for _, test := range []struct {
		args     []string
		headless bool
	}{
		{[]string{"show", "trial"}, true},
		{[]string{"restore"}, true},
		{[]string{"restore", "trial"}, true},
		{[]string{"restore", "--host", "pty"}, false},
		{[]string{"restore", "trial", "--host", "pty"}, false},
	} {
		body := run(append([]string{"workspace"}, test.args...)...)
		if !strings.Contains(body, `"name":"Worker"`) || strings.Contains(body, `"headless":true`) != test.headless {
			t.Fatalf("%v: %s", test.args, body)
		}
	}
}

func TestRestoreWithoutATerminalAsksNothing(t *testing.T) {
	world := t.TempDir()
	root := filepath.Join(world, "state")
	t.Setenv("HOME", world)
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMUX", "")
	run := func(status int, code string, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		app := systemApplication()
		if got := app.run(t.Context(), append(args, "--json"), &stdout, &stderr); got != status || !strings.Contains(stdout.String(), code) {
			t.Fatalf("%v = %d %s %s, want %d %s", args, got, &stdout, &stderr, status, code)
		}
		return stdout.String()
	}
	run(3, "WORKSPACE_SNAPSHOT_NOT_FOUND", "workspace", "restore")
	store := filepath.Join(root, "workspace", "pty")
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "latest.json"), []byte(builtinFixture+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// The host that saved it is where it goes back to. The only member is not
	// known here, so nobody starts and the answer names who is missing.
	if restored := run(0, `"host":"pty"`, "workspace", "restore"); !strings.Contains(restored, `"others":[],"missing":[{"identityId":"worker","name":"Worker","host":"pty","reason":"identity_missing"`) {
		t.Fatalf("the plain restore does not name the missing member: %s", restored)
	}
	if refused := run(1, "WORKSPACE_HOST_UNSUPPORTED", "workspace", "restore", "--host", "rex"); !strings.Contains(refused, "driver install rex") ||
		!strings.Contains(refused, "Nothing was restored") || !strings.Contains(refused, "workspace restore --json --host pty") {
		t.Fatalf("the refusal does not say why and what to run: %s", refused)
	}
	if refused := run(3, "WORKSPACE_SNAPSHOT_NOT_FOUND", "workspace", "restore", "absent", "--host", "pty"); !strings.Contains(refused, "called absent") {
		t.Fatalf("the refusal does not name what is missing: %s", refused)
	}
	// Only tmux has layouts, so this must not start the built-in members instead.
	run(3, "WORKSPACE_SNAPSHOT_NOT_FOUND", "workspace", "restore", "--layout-only")
	// A relative path is as good as the absolute one.
	t.Chdir(world)
	physical, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if listed := run(0, `"host":"tmux"`, "workspace", "ls", "--socket", "server.sock"); !strings.Contains(listed, filepath.Join(physical, "server.sock")) {
		t.Fatalf("the relative socket was not resolved: %s", listed)
	}
	if _, err := os.Stat(filepath.Join(root, "restore-last-rex.json")); !os.IsNotExist(err) {
		t.Fatalf("a refused open left a report: %v", err)
	}
}
