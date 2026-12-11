//go:build darwin || linux

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestClaudeChannelPreflightPreservesCommandAndKeepsUntestedAdvisory(t *testing.T) {
	root := shortClaudeChannelRoot(t)
	bin := t.TempDir()
	for _, tc := range []struct {
		name, version, note, code string
	}{
		{name: "tested", version: "2.1.285 (Claude Code)"},
		{name: "untested", version: "2.1.286 (Claude Code)", note: "has not been tested with message channels"},
		{name: "unsupported", version: "2.1.284 (Claude Code)", code: "CHANNEL_PROVIDER_UNSUPPORTED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executable := filepath.Join(bin, tc.name)
			source := "#!/bin/sh\n[ \"$#\" = 1 ] && [ \"$1\" = --version ] || exit 42\nprintf '%s\\n' '" + tc.version + "'\n"
			if err := os.WriteFile(executable+".tmp", []byte(source), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(executable+".tmp", executable); err != nil {
				t.Fatal(err)
			}
			command := ports.ProcessSpec{
				Path: executable, Dir: bin, Args: []string{"--model", "sonnet"}, Env: []string{"HOME=" + t.TempDir(), "FIXTURE=1"},
			}
			got, note, failure := preflightClaudeLaunch(t.Context(), root, command)
			if tc.code != "" {
				if failure == nil || failure.Code != tc.code || got.Path != "" || note != "" {
					t.Fatalf("unsupported preflight = %+v, %q, %+v", got, note, failure)
				}
				return
			}
			if failure != nil || !reflect.DeepEqual(got, command) ||
				tc.note == "" && note != "" || tc.note != "" && !strings.Contains(note, tc.note) {
				t.Fatalf("Claude preflight = %+v, %q, %+v", got, note, failure)
			}
		})
	}
	if _, err := os.Lstat(channel.ClaudeDirectory(root)); !os.IsNotExist(err) {
		t.Fatalf("preflight created enrollment state: %v", err)
	}
}

func TestClaudeChannelEnrollmentAndServerRefuseUnscopedRequests(t *testing.T) {
	root := shortClaudeChannelRoot(t)
	ctx := t.Context()
	id := core.IdentityID("60000000-0000-4000-8000-000000000001")
	bindingID := core.BindingID("60000000-0000-4000-8000-000000000002")
	entry := bindingEntry{identity: &core.Identity{ID: id}, binding: &core.Binding{ID: bindingID, IdentityID: id}}
	moved := *entry.binding
	moved.PaneID = "%90"
	for _, intent := range []*hookLaunchIntent{
		nil,
		{Driver: core.DriverCodex, Expected: *entry.binding},
		{Driver: core.DriverClaude, Expected: core.Binding{IdentityID: id}},
		{Driver: core.DriverClaude, Expected: moved},
	} {
		if lease, err := enrollClaudeLaunch(ctx, nil, root, entry, core.EndpointProbe{}, intent, ports.ProcessSpec{}); lease != nil || !errors.Is(err, channel.ErrEnrollment) {
			t.Fatalf("unscoped enrollment = %v, %v", lease, err)
		}
	}
	input, err := os.CreateTemp(root.Dir, "channel-input")
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	out, err := os.CreateTemp(root.Dir, "channel-output")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	app := application{stdin: input}
	args := []string{"claude", string(bindingID), "60000000-0000-4000-8000-000000000003", filepath.Join(root.Dir, "wrong")}
	if status := app.serveClaudeChannel(ctx, root, args, out); status != 1 {
		t.Fatalf("wrong scope = exit %d", status)
	}
	if status := app.serveClaudeChannel(ctx, root, args, &bytes.Buffer{}); status != 1 {
		t.Fatalf("non-descriptor stdout = exit %d", status)
	}
	if info, err := out.Stat(); err != nil || info.Size() != 0 {
		t.Fatalf("refused server wrote protocol output: %v, %v", info, err)
	}
	if _, err := os.Lstat(channel.ClaudeDirectory(root)); !os.IsNotExist(err) {
		t.Fatalf("refused request created enrollment state: %v", err)
	}
}

func TestClaudeChannelEnrollmentPassesInlineConfigFromSelectedRoot(t *testing.T) {
	root := shortClaudeChannelRoot(t)
	provider := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", provider)
	const settings = `{"theme":"dark"}`
	const mcp = `{"mcpServers":{"other":{"command":"other"}}}`
	for name, data := range map[string]string{"settings.json": settings, ".mcp.json": mcp} {
		if err := os.WriteFile(filepath.Join(provider, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	runner := process.Runner{}
	owner, err := (runtime.Observer{Process: runner}).Observe(ctx, os.Getpid())
	if err != nil || owner.State != runtime.Alive || !owner.Incarnation.Valid() {
		t.Fatalf("fixture launch owner = %+v, %v", owner, err)
	}
	start := owner.Incarnation.Start
	identity := core.Identity{ID: "60000000-0000-4000-8000-000000000001", Name: "fixture", CanonicalName: "fixture"}
	binding := core.Binding{
		ID: "60000000-0000-4000-8000-000000000002", IdentityID: identity.ID,
		Server: core.ServerEvidence{Host: "tmux", ID: "fixture-server", Socket: filepath.Join(root.Dir, "not-started.sock"), PID: 7, StartTime: "100"},
		PaneID: "%1", PanePID: 8, PaneIncarnation: &start,
	}
	marker := binding.Marker(identity)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: &start, Marker: &marker}}}
	command := ports.ProcessSpec{Path: filepath.Join(provider, "fake-claude"),
		Args: []string{"--model", "sonnet"}, Env: []string{"CLAUDE_CONFIG_DIR=" + provider}}
	intent := &hookLaunchIntent{Driver: core.DriverClaude, Expected: binding,
		Owner: core.ProcessIncarnation{PID: uint64(owner.Incarnation.PID), StartIdentity: start}}
	lease, err := enrollClaudeLaunch(ctx, runner, root, bindingEntry{identity: &identity, binding: &binding}, probe, intent, command)
	if err != nil {
		t.Fatal(err)
	}
	got := lease.Command()
	if len(got.Args) != 6 || !slices.Equal(got.Args[:2], command.Args) ||
		got.Args[2] != "--mcp-config" || got.Args[4] != "--dangerously-load-development-channels" ||
		got.Args[5] != "server:tmt" || !slices.Equal(got.Env, command.Env) {
		t.Fatalf("Claude inline launch = %+v", got)
	}
	var inline struct {
		Servers map[string]struct {
			Command string
			Args    []string
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(got.Args[3]), &inline); err != nil {
		t.Fatal(err)
	}
	server := inline.Servers["tmt"]
	executable, err := os.Executable()
	if err != nil || len(inline.Servers) != 1 || server.Command != executable {
		t.Fatalf("inline server = %+v, %v", inline, err)
	}
	if len(server.Args) != 5 || server.Args[0] != "__channel-server" {
		t.Fatalf("inline server arguments = %q", server.Args)
	}
	request, err := channel.ParseClaudeServeRequest(root, server.Args[1:], Version)
	if err != nil || request.Root != root || request.BindingID != string(binding.ID) {
		t.Fatalf("inline server request = %+v, %v", request, err)
	}
	files, err := os.ReadDir(provider)
	if err != nil || len(files) != 2 {
		t.Fatalf("provider directory changed: %v, %v", files, err)
	}
	for name, data := range map[string]string{"settings.json": settings, ".mcp.json": mcp} {
		if got, err := os.ReadFile(filepath.Join(provider, name)); err != nil || string(got) != data {
			t.Fatalf("provider file %s changed: %q, %v", name, got, err)
		}
	}
	if err := lease.Withdraw(ctx); err != nil {
		t.Fatal(err)
	}
}

func shortClaudeChannelRoot(t *testing.T) home.Root {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "tmt-go-claude-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return home.Root{Dir: dir}
}

// Native drivers/claude/channel.rs:402 check_provider: a socket path that
// cannot fit refuses a fresh `run --channel` as ChannelError::PathTooLong
// (CHANNEL_UNAVAILABLE, its exact text) before running the provider.
func TestClaudeChannelPathTooLongMatchesNative(t *testing.T) {
	world := t.TempDir()
	long := filepath.Join(world, strings.Repeat("d", 120))
	if err := os.MkdirAll(long, 0700); err != nil {
		t.Fatal(err)
	}
	root := home.Root{Dir: long, Config: filepath.Join(long, "config.json")}
	t.Chdir(world)
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(world, "claude")
	called := filepath.Join(world, "called")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n: > "+core.CommandWord(called)+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	inv, failure := parse([]string{"run", "--channel", "Worker", fake})
	if failure != nil {
		t.Fatal(failure)
	}
	_, failure = prepareRun(t.Context(), root, inv, runCallerHosts{}, providerconfig.Config{})
	if failure == nil || failure.Code != "CHANNEL_UNAVAILABLE" || failure.Message != "The channel socket path is too long for a Unix socket." {
		t.Fatalf("long channel path = %+v", failure)
	}
	if _, err := os.Stat(called); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused channel ran the provider: %v", err)
	}
}
