package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestWorkspaceExplicitInventoryDoesNotCreateRoot(t *testing.T) {
	world := t.TempDir()
	root, socket := filepath.Join(world, "state"), filepath.Join(world, "unstarted.sock")
	t.Setenv("HOME", world)
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	app := systemApplication()
	call := func(status int, args ...string) *bytes.Buffer {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := app.run(t.Context(), args, &stdout, &stderr); got != status || stderr.Len() != 0 {
			t.Fatalf("%v exit %d, stdout %s stderr %s", args, got, &stdout, &stderr)
		}
		return &stdout
	}
	out := call(0, "workspace", "list", "--socket", socket, "--json")
	var report workspaceInventory
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Version != 1 ||
		report.Host != "tmux" || report.Socket != socket || report.Snapshots == nil || len(report.Snapshots) != 0 {
		t.Fatalf("native empty inventory: %s, %v", out, err)
	}
	out = call(0, "workspace", "ls", "--socket", socket)
	if out.String() != "Workspace snapshots on "+socket+":\n" {
		t.Fatalf("native empty inventory text: %q", out.String())
	}
	out = call(1, "workspace", "ls", "--socket", "relative.sock", "--json")
	var failure struct{ Error struct{ Code string } }
	if err := json.Unmarshal(out.Bytes(), &failure); err != nil || failure.Error.Code != "USAGE_ERROR" {
		t.Fatalf("relative socket refusal: %s, %v", out, err)
	}
	for _, test := range []struct {
		selector []string
		code     string
		exit     int
	}{
		{nil, "WORKSPACE_PLAN_UNAVAILABLE", 1},
		{[]string{"missing"}, "WORKSPACE_SNAPSHOT_NOT_FOUND", 3},
	} {
		args := append([]string{"workspace", "show", "--socket", socket, "--json"}, test.selector...)
		out := call(test.exit, args...)
		if err := json.Unmarshal(out.Bytes(), &failure); err != nil || failure.Error.Code != test.code {
			t.Fatalf("missing snapshot refusal = %s, %v; want %s", out, err, test.code)
		}
	}
	for _, path := range []string{root, socket} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("workspace inventory created %q: %v", path, err)
		}
	}
}
