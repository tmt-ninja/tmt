package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestRoleAndPreambleKeepIndependentIdentityContent(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv(flavor.EnvHome, storagetest.Seed(t, filepath.Join(world, "go")).Dir)
	run := func(want int, args ...string) map[string]any {
		t.Helper()
		var stdout, stderr bytes.Buffer
		app := application{}
		if status := app.run(t.Context(), append(args, "--json"), &stdout, &stderr); status != want || stderr.Len() != 0 {
			t.Fatalf("%q: exit %d, stdout %q, stderr %q", args, status, &stdout, &stderr)
		}
		var doc map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
			t.Fatalf("%q: %v", &stdout, err)
		}
		return doc
	}

	run(0, "identity", "create", "Worker")
	path := filepath.Join(world, "role.md")
	if err := os.WriteFile(path, []byte("\ufeffreview\r\nRust changes"), 0600); err != nil {
		t.Fatal(err)
	}
	role := run(0, "role", "--identity", "Worker", "set", "--file", path)["role"].(map[string]any)
	if role["content"] != "review\nRust changes" || role["updatedAt"] == "" {
		t.Fatalf("role: %v", role)
	}
	preamble := run(0, "preamble", "set", "Worker", "Be", "precise")
	if preamble["preamble"] != "Be precise" || preamble["status"] != "set" {
		t.Fatalf("preamble: %v", preamble)
	}
	rejected := run(1, "role", "set", "  ", "--identity", "Worker")
	if rejected["error"].(map[string]any)["code"] != "ROLE_INPUT_INVALID" {
		t.Fatalf("invalid content: %v", rejected)
	}
	run(0, "identity", "mv", "Worker", "Reviewer")
	role = run(0, "role", "show", "--identity", "Reviewer")["role"].(map[string]any)
	if role["content"] != "review\nRust changes" {
		t.Fatalf("role after rename or rejected write: %v", role)
	}
	rows := run(0, "preamble")["preambles"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["agent"] != "Reviewer" {
		t.Fatalf("preambles after rename: %v", rows)
	}
	if result := run(0, "preamble", "clear", "Reviewer"); result["status"] != "cleared" {
		t.Fatalf("first clear: %v", result)
	}
	if result := run(0, "preamble", "rm", "Reviewer"); result["status"] != "not_set" {
		t.Fatalf("second clear: %v", result)
	}
	if result := run(0, "role", "show", "--identity", "Reviewer"); result["role"] == nil {
		t.Fatalf("clearing preamble also cleared role: %v", result)
	}
	if result := run(0, "role", "rm", "--identity", "Reviewer"); result["role"] != nil {
		t.Fatalf("role after clear: %v", result)
	}
}

// TestRoleWithAnUnresolvedCallerRequiresAnIdentity: native
// identity_context::required (identity_context.rs:80-89) takes a caller pane
// the host cannot resolve as no pane, so a role without --identity is
// IDENTITY_REQUIRED before any storage is opened, for a stale, aliased or
// foreign caller alike. TypeScript caller-context 'rejects stale, aliased,
// and foreign caller evidence…' and 'rejects an outside implicit caller…'.
func TestRoleWithAnUnresolvedCallerRequiresAnIdentity(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	state := filepath.Join(world, "state")
	t.Setenv(home.EnvHome, state)
	t.Setenv("PATH", world)
	socket := filepath.Join(world, "tmux-socket")
	for _, caller := range []struct{ name, tmux, pane string }{
		{"stale pane", socket + ",4242,0", "%99999"},
		{"pane alias", socket + ",4242,0", "e2e:0.0"},
		{"foreign socket", socket + "-foreign,4242,0", "%1"},
		{"foreign server pid", socket + ",4243,0", "%1"},
	} {
		for _, args := range [][]string{{"role", "show"}, {"role", "set", "should not write"}, {"role", "clear"}} {
			t.Run(caller.name+" "+args[1], func(t *testing.T) {
				env := map[string]string{"TMUX": caller.tmux, "TMUX_PANE": caller.pane}
				app := application{caller: callerSelector{
					lookup: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
					discover: func(context.Context, string, uint64, string, int) (tmux.PaneSnapshot, error) {
						return tmux.PaneSnapshot{}, errors.New("no such caller pane")
					},
					probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
						return core.EndpointProbe{}, errors.New("no such caller pane")
					},
				}}
				var stdout, stderr bytes.Buffer
				code := app.run(t.Context(), append(slices.Clone(args), "--json"), &stdout, &stderr)
				const want = `{"error":{"code":"IDENTITY_REQUIRED","message":"An identity is required; use --identity or run from a verified bound pane."}}` + "\n"
				if code != 1 || stdout.String() != want || stderr.String() != "" {
					t.Fatalf("exit=%d stdout=%q stderr=%q, want 1 %q", code, stdout.String(), stderr.String(), want)
				}
				if _, err := os.Lstat(filepath.Join(state, "tmt.db")); !os.IsNotExist(err) {
					t.Fatalf("refused role touched storage: %v", err)
				}
			})
		}
	}
}
