package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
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

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const builtinFixture = `{"version":1,"host":"pty","capturedAtMs":17,"members":[{"cwd":null,"identity":{"id":"worker","name":"Worker","lifetime":"saved","binding":"binding","harness":"codex","session":null,"mode":null,"channel":false}}]}`

func TestWorkspaceBuiltinManagementAndImplicitSelection(t *testing.T) {
	world := t.TempDir()
	root, nativeRoot := filepath.Join(world, "go"), filepath.Join(world, "native")
	t.Setenv("HOME", world)
	t.Setenv("TMT_HOME", nativeRoot)
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMUX", "")
	app := systemApplication()

	run := func(status int, args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := app.run(t.Context(), args, &stdout, &stderr); got != status || stderr.Len() != 0 {
			t.Fatalf("Go %v = %d, %s %s", args, got, &stdout, &stderr)
		}
		return stdout.Bytes()
	}
	if out := run(3, "workspace", "restore", "--layout-only", "--json"); !bytes.Contains(out, []byte("WORKSPACE_SNAPSHOT_NOT_FOUND")) {
		t.Fatalf("implicit restore: %s", out)
	}
	if empty := run(0, "workspace", "ls", "--json"); string(bytes.TrimSpace(empty)) != `{"version":1,"host":"pty","snapshots":[]}` {
		t.Fatalf("implicit empty store = %s", empty)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("empty built-in inventory created a store: %v", err)
	}

	socket := filepath.Join(world, "old,server.sock")
	socketStore := filepath.Join(root, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(socket))))
	if err := os.MkdirAll(socketStore, 0700); err != nil {
		t.Fatal(err)
	}
	snapshot := workspace.Snapshot{
		CapturedAtMs: 1, Server: workspace.SnapshotServer{Socket: socket,
			Process: core.ProcessIncarnation{PID: 10, StartIdentity: "test-start"}},
		Sessions: []workspace.SnapshotSession{{ID: "$0", Name: "fixture",
			Windows: []workspace.SnapshotLink{{Window: "@0", Active: true}}}},
		Windows: []workspace.SnapshotWindow{{ID: "@0", Name: "window", Width: 80, Height: 24,
			Layout: "captured", VisibleLayout: "captured", ActivePane: "%0"}},
		Panes: []workspace.SnapshotPane{{ID: "%0", Window: "@0", Cwd: world, Width: 80, Height: 24}},
	}
	socketData, err := workspace.EncodeSnapshot(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(socketStore, "latest.json"), socketData, 0600); err != nil {
		t.Fatal(err)
	}
	var hint workspaceInventory
	if raw := run(0, "workspace", "ls", "--json"); json.Unmarshal(raw, &hint) != nil ||
		hint.Host != "pty" || len(hint.SocketStores) != 1 || hint.SocketStores[0] != socket {
		t.Fatalf("implicit built-in advisory = %s", raw)
	}
	if explicit := run(0, "workspace", "ls", "--host", "pty", "--json"); bytes.Contains(explicit, []byte("socketStores")) {
		t.Fatalf("explicit built-in inventory found neighboring sockets: %s", explicit)
	}
	t.Setenv("TMUX", socket+",10,0")
	if implicit, explicit := run(0, "workspace", "list", "--json"), run(0, "workspace", "ls", "--socket", socket, "--json"); !bytes.Equal(implicit, explicit) {
		t.Fatalf("implicit selected different socket: %s vs %s", implicit, explicit)
	}
	t.Setenv("TMUX", "invalid")
	if refusal := run(1, "workspace", "ls", "--json"); !bytes.Contains(refusal, []byte("WORKSPACE_SELECTION_REQUIRED")) {
		t.Fatalf("malformed inherited socket fell back: %s", refusal)
	}
	t.Setenv("TMUX", "")
	for _, state := range []string{root, nativeRoot} {
		store := filepath.Join(state, "workspace", "pty")
		if err := os.MkdirAll(store, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(store, "latest.json"), []byte(builtinFixture+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	compare := func(args ...string) []byte {
		t.Helper()
		got := run(0, args...)
		if native == "" {
			return got
		}
		if !filepath.IsAbs(native) {
			t.Fatal("native oracle path must be absolute")
		}
		command := exec.CommandContext(t.Context(), native, args...)
		command.Dir = world
		command.Env = append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+nativeRoot,
			"PATH=/usr/bin:/bin", "XDG_CONFIG_HOME="+filepath.Join(world, "config"))
		want, err := clitest.CombinedOutput(command)
		if err != nil {
			t.Fatalf("native %v = %v, %s", args, err, want)
		}
		var a, b map[string]any
		if json.Unmarshal(got, &a) != nil || json.Unmarshal(want, &b) != nil {
			t.Fatalf("built-in %v returned invalid JSON\nGo: %s\nNative: %s", args, got, want)
		}
		if args[1] == "restore" {
			// Each private root owns a different diagnostic report.
			for _, result := range []map[string]any{a, b} {
				report, ok := result["report"].(string)
				if !ok || filepath.Base(report) != "restore-last-pty.json" {
					t.Fatalf("restore returned the wrong report: %v", result)
				}
				delete(result, "report")
			}
		}
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("built-in %v differs\nGo: %s\nNative: %s", args, got, want)
		}
		return got
	}
	compare("workspace", "ls", "--json")
	var preview workspace.BuiltinPreview
	raw := compare("workspace", "show", "--host", "pty", "--json")
	if err := json.Unmarshal(raw, &preview); err != nil || len(preview.Members) != 1 ||
		preview.Members[0].Action != "identity_missing" || preview.Members[0].Name != "Worker" {
		t.Fatalf("built-in preview = %s (%v)", raw, err)
	}
	compare("workspace", "save", "--host", "pty", "archive", "--json")
	named := filepath.Join(root, "workspace", "pty", "saved-archive.json")
	if got, err := os.ReadFile(named); err != nil || string(got) != builtinFixture+"\n" {
		t.Fatalf("built-in save did not preserve bytes: %s, %v", got, err)
	}
	compare("workspace", "show", "archive", "--json")
	compare("workspace", "restore", "--layout-only", "archive", "--json")
	var restored builtinRestoreReport
	raw = compare("workspace", "restore", "--host", "pty", "--fresh", "archive", "--json")
	if err := json.Unmarshal(raw, &restored); err != nil || !restored.Fresh || restored.Status != "partial" ||
		len(restored.Members) != 1 || restored.Members[0].Reason != "identity_missing" || restored.Report == nil {
		t.Fatalf("built-in restore = %s (%v)", raw, err)
	}
	if _, err := os.Stat(*restored.Report); err != nil {
		t.Fatalf("restore report not written: %v", err)
	}
	run(1, "workspace", "restore", "--fresh", "--json")
	if raw := run(1, "workspace", "restore", "--host", "pty", "--layout-only", "--json"); !bytes.Contains(raw, []byte("USAGE_ERROR")) {
		t.Fatalf("explicit host and layout conflict = %s", raw)
	}
	compare("workspace", "rm", "archive", "--json")
	if _, err := os.Lstat(named); !os.IsNotExist(err) {
		t.Fatalf("built-in rm left exact entry: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "workspace", "pty", "latest.json")); err != nil || string(got) != builtinFixture+"\n" {
		t.Fatalf("built-in rm changed latest: %s, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(root, flavor.DatabaseName)); !os.IsNotExist(err) {
		t.Fatalf("built-in management opened storage: %v", err)
	}
}

// Native binding_command.rs::Presentation::refresh removes an intentionally
// retired identity from the protected built-in baseline, even when offline.
func TestWorkspaceBuiltinProtectedBaselineFollowsIdentityRemoval(t *testing.T) {
	ctx := t.Context()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	a := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Alpha", CanonicalName: "alpha", Lifetime: core.LifetimeSaved}
	b := core.Identity{ID: "22222222-2222-4222-8222-222222222222", Name: "Bravo", CanonicalName: "bravo", Lifetime: core.LifetimeSaved}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(a, 1); err != nil {
			return err
		}
		return tx.Identities().Insert(b, 1)
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := workspace.BuiltinSnapshot{CapturedAtMs: 1}
	for _, identity := range []core.Identity{a, b} {
		snapshot.Members = append(snapshot.Members, workspace.BuiltinMember{
			Identity: workspace.SnapshotIdentity{ID: string(identity.ID), Name: string(identity.Name),
				Lifetime: "saved", Binding: "old-" + string(identity.ID), Harness: new("codex")},
		})
	}
	body, err := workspace.EncodeBuiltin(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	generation := "g:" + digest
	catalogue := fmt.Sprintf(`{"version":1,"protected":%q,"entries":[{"id":%q,"capturedAtMs":1,"panes":2,"agents":2,"shrink":false}]}`, generation, generation)
	seed := func(dir string) string {
		t.Helper()
		path := filepath.Join(dir, "workspace", "pty")
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string][]byte{
			"latest.json": body, "auto-" + digest + ".json": body, "generations.json": []byte(catalogue),
		} {
			if err := os.WriteFile(filepath.Join(path, name), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	check := func(path string) {
		t.Helper()
		current, err := os.ReadFile(filepath.Join(path, "latest.json"))
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := workspace.DecodeBuiltin(current)
		if err != nil || decoded.CapturedAtMs <= snapshot.CapturedAtMs ||
			!reflect.DeepEqual(decoded.Members, snapshot.Members[1:]) {
			t.Fatalf("updated baseline in %s: %s (%v)", path, current, err)
		}
		index, err := os.ReadFile(filepath.Join(path, "generations.json"))
		var next struct {
			Protected string
			Entries   []workspace.Generation
		}
		if err != nil || json.Unmarshal(index, &next) != nil || len(next.Entries) != 2 ||
			next.Entries[0].ID != generation || next.Protected != next.Entries[1].ID ||
			next.Entries[1].Shrink || next.Entries[1].Panes != 1 || next.Entries[1].Agents != 1 {
			t.Fatalf("protected index in %s: %s (%v)", path, index, err)
		}
		if old, err := os.ReadFile(filepath.Join(path, "auto-"+digest+".json")); err != nil || !bytes.Equal(old, body) {
			t.Fatalf("previous generation in %s: %s (%v)", path, old, err)
		}
	}
	goPath := seed(root.Dir)
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	nativeRoot := filepath.Join(world, "native")
	var nativePath string
	if native != "" {
		nativePath = seed(nativeRoot)
		fixture, err := os.ReadFile(root.Database)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nativeRoot, "tmt.db"), fixture, 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := systemApplication()
	invoke := func(status int, args ...string) []byte {
		t.Helper()
		var out, errOut bytes.Buffer
		if got := app.run(ctx, args, &out, &errOut); got != status {
			t.Fatalf("Go %v: %d %s %s", args, got, out.Bytes(), errOut.Bytes())
		}
		return out.Bytes()
	}
	invoke(5, "rm", string(a.ID), "--json")
	if current, err := os.ReadFile(filepath.Join(goPath, "generations.json")); err != nil || string(current) != catalogue {
		t.Fatalf("refusal changed the baseline: %s (%v)", current, err)
	}
	args := []string{"rm", string(a.ID), "--force", "--json"}
	got := invoke(0, args...)
	check(goPath) // A malformed protected index fails the native forget advisory.
	// The second forced removal still reports its committed identity result.
	index := filepath.Join(goPath, "generations.json")
	const damaged = "not a valid generation index"
	if err := os.WriteFile(index, []byte(damaged), 0600); err != nil {
		t.Fatal(err)
	}
	removed := invoke(0, "rm", string(b.ID), "--force", "--json")
	var outcome struct{ Removed bool }
	if err := json.Unmarshal(removed, &outcome); err != nil || !outcome.Removed {
		t.Fatalf("forget failure replaced the removal result: %s (%v)", removed, err)
	}
	if data, err := os.ReadFile(index); err != nil || string(data) != damaged {
		t.Fatalf("failed advisory changed the index: %s (%v)", data, err)
	}
	if native == "" {
		t.Log("native oracle not run: set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
		return
	}
	result, err := clitest.RunSpec(ctx, ports.ProcessSpec{
		Path: native, Args: args, Timeout: 8 * time.Second, MaxOut: 64 << 10,
		Env: append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+nativeRoot,
			"PATH=/usr/bin:/bin", "XDG_CONFIG_HOME="+filepath.Join(world, "config")),
	})
	var goOutput, nativeOutput any
	if err != nil || result.ExitCode != 0 || json.Unmarshal(result.Stdout, &nativeOutput) != nil ||
		json.Unmarshal(got, &goOutput) != nil || !reflect.DeepEqual(goOutput, nativeOutput) {
		t.Fatalf("native removal = %d %s %s (%v)\nGo removal = %s", result.ExitCode, result.Stdout, result.Stderr, err, got)
	}
	check(nativePath)
}

func TestWorkspaceBindingRefreshUsesExactCommittedServer(t *testing.T) {
	ctx := t.Context()
	selected, other := tmuxtest.Start(t), tmuxtest.Start(t)
	pane := strings.TrimSpace(selected.Run("display-message", "-p", "#{pane_id}"))
	otherPID := strings.TrimSpace(other.Run("display-message", "-p", "#{pid}"))
	otherPane := strings.TrimSpace(other.Run("display-message", "-p", "#{pane_id}"))
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	if err := os.WriteFile(root.Config, []byte(`{"ui":{"paneBadge":"off"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv(flavor.EnvHome, root.Dir)
	selectedPID := strings.TrimSpace(selected.Run("display-message", "-p", "#{pid}"))
	t.Setenv("TMUX", selected.Socket+","+selectedPID+",0")
	t.Setenv("TMUX_PANE", pane)
	app := systemApplication()
	run := func(status int, args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := app.run(ctx, append(args, "--json"), &stdout, &stderr); got != status || stderr.Len() != 0 {
			t.Fatalf("%v: exit %d, stdout %s, stderr %s", args, got, stdout.Bytes(), stderr.Bytes())
		}
		return stdout.Bytes()
	}
	capturePath := func(dir, socket string) string {
		return filepath.Join(dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(socket))), "latest.json")
	}
	observe := func(path, socket, name string, wantPanes int) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := workspace.DecodeSnapshot(data)
		if err != nil || decoded.Server.Socket != socket || decoded.Server.ID == nil || len(decoded.Panes) != wantPanes {
			t.Fatalf("capture %q = %+v (%v)", path, decoded, err)
		}
		var names []string
		for _, p := range decoded.Panes {
			if p.Identity != nil {
				names = append(names, p.Identity.Name)
			}
		}
		if name == "" && len(names) != 0 || name != "" && !reflect.DeepEqual(names, []string{name}) {
			t.Fatalf("capture names = %v, want %q", names, name)
		}
		return data
	}
	out := run(0, "add", pane, "Worker", "--save")
	var bound struct{ ID core.IdentityID }
	if err := json.Unmarshal(out, &bound); err != nil || bound.ID == "" {
		t.Fatalf("bound = %s (%v)", out, err)
	}
	path := capturePath(root.Dir, selected.Socket)
	first := observe(path, selected.Socket, "Worker", 1)
	if _, err := os.Lstat(filepath.Dir(capturePath(root.Dir, other.Socket))); !os.IsNotExist(err) {
		t.Fatalf("refreshed caller instead of exact bound server: %v", err)
	}
	// Identity-driven refresh must ignore another live caller socket.
	t.Setenv("TMUX", other.Socket+","+otherPID+",0")
	t.Setenv("TMUX_PANE", otherPane)
	selected.Run("new-window", "-d", "-t", "=t:", "-n", "changed")
	run(0, "mv", "Worker", "Worker")
	if got := observe(path, selected.Socket, "Worker", 1); !bytes.Equal(got, first) {
		t.Fatal("unchanged rename unnecessarily captured the changed topology")
	}
	run(0, "identity", "mv", "Worker", "Reviewer")
	observe(path, selected.Socket, "Reviewer", 2)
	client, err := app.tmux()
	if err != nil {
		t.Fatal(err)
	}
	probe, err := client.ProbeBinding(ctx, ports.PaneRef{Server: selected.Socket, PaneID: pane})
	if err != nil || probe.State != core.EndpointProbeLive {
		t.Fatalf("fixture binding = %+v (%v)", probe, err)
	}
	drift := probe.Server
	drift.StartTime += "1"
	prior := observe(path, selected.Socket, "Reviewer", 2)
	if published, err := workspace.CaptureTmuxEvent(ctx, root, drift, client); published || !errors.Is(err, workspace.ErrCaptureServerChanged) {
		t.Fatalf("drifted server = %v (%v)", published, err)
	}
	if after := observe(path, selected.Socket, "Reviewer", 2); !bytes.Equal(prior, after) {
		t.Fatal("stale evidence changed the published generation")
	}
	if _, err := os.Lstat(filepath.Dir(capturePath(root.Dir, other.Socket))); !os.IsNotExist(err) {
		t.Fatalf("rename refreshed caller instead of exact bound server: %v", err)
	}
	t.Setenv("TMUX", selected.Socket+","+selectedPID+",0")
	t.Setenv("TMUX_PANE", pane)
	run(0, "unbind")
	observe(path, selected.Socket, "", 2)

	t.Run("native", func(t *testing.T) {
		native := os.Getenv("TMT_GO_PARITY_NATIVE")
		if native == "" {
			t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
		}
		server := tmuxtest.Start(t)
		pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
		pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
		nativeRoot := filepath.Join(world, "native")
		nativeEnv := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
			"TMT_HOME="+nativeRoot, "PATH="+clitest.ToolPath, "TMUX="+server.Socket+","+pid+",0", "TMUX_PANE="+pane)
		call := func(args ...string) {
			t.Helper()
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: native, Args: append(args, "--json"),
				Env: nativeEnv, Timeout: 8 * time.Second, MaxOut: 64 << 10})
			if err != nil || result.ExitCode != 0 || !json.Valid(result.Stdout) {
				t.Fatalf("native %v: exit %d, stdout %s, stderr %s (%v)", args, result.ExitCode, result.Stdout, result.Stderr, err)
			}
		}
		call("add", pane, "Worker", "--save")
		nativePath := capturePath(nativeRoot, server.Socket)
		first := observe(nativePath, server.Socket, "Worker", 1)
		server.Run("new-window", "-d", "-t", "=t:", "-n", "changed")
		call("mv", "Worker", "Worker")
		if got := observe(nativePath, server.Socket, "Worker", 1); !bytes.Equal(got, first) {
			t.Fatal("native no-op rename published a generation")
		}
		call("identity", "mv", "Worker", "Reviewer")
		observe(nativePath, server.Socket, "Reviewer", 2)
	})
}

// Native run_command.rs captures again after the provider exits and storage
// closes. The provider changes the topology after the pre-launch refresh.
func TestWorkspacePostRunUsesCallerAncestry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	binary := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, binary, "../../cmd/tmt")
	for _, tc := range []struct{ name, binary, rootEnv string }{
		{"go", binary, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.binary == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			for _, proved := range []bool{true, false} {
				server := tmuxtest.Start(t)
				world := t.TempDir()
				root := filepath.Join(world, "state")
				if tc.name == "go" {
					storagetest.Seed(t, root)
				}
				provider := filepath.Join(world, "gemini")
				status := filepath.Join(world, "status")
				latest := filepath.Join(root, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(server.Socket))), "latest.json")
				env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
					tc.rootEnv+"="+root, "PATH="+clitest.ToolPath)
				body := "#!/bin/sh\n[ -s " + core.CommandWord(latest) + " ] || exit 32\n" +
					"tmux -S " + core.CommandWord(server.Socket) + " new-window -d -t '=t:' -n after || exit 33\nexit 31\n"
				if err := os.WriteFile(provider, []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
				if proved {
					script := core.CommandWord(tc.binary) + " run --save Worker " + core.CommandWord(provider) +
						" > " + core.CommandWord(status+".out") + " 2>&1; " +
						`printf '%s\n' "$?" > ` + core.CommandWord(status) + "; IFS= read -r ignored"
					args := append([]string{"new-window", "-d", "-t", "=t:", "-n", "caller"}, clitest.PaneEnvironment(t, env)...)
					server.Run(append(args, "/bin/sh -c "+core.CommandWord(script))...)
					waitForPrivateFake(t, ctx, func() (bool, error) {
						got, err := os.ReadFile(status)
						if os.IsNotExist(err) || err == nil && len(got) == 0 {
							return false, nil
						}
						if err == nil && string(got) != "31\n" {
							output, _ := os.ReadFile(status + ".out")
							t.Fatalf("foreground exit %q, output %q", got, output)
						}
						return err == nil, err
					})
				} else {
					pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
					pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
					env = append(env, "TMUX="+server.Socket+","+pid+",0", "TMUX_PANE="+pane)
					result, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: tc.binary, Args: []string{"run", "--save", "Worker", provider},
						Env: env, Timeout: 8 * time.Second, MaxOut: 64 << 10})
					if err != nil || result.ExitCode != 31 {
						t.Fatalf("unproved Go run: %+v (%v)", result, err)
					}
				}
				data, err := os.ReadFile(latest)
				if err != nil {
					t.Fatal(err)
				}
				snapshot, err := workspace.DecodeSnapshot(data)
				if err != nil {
					t.Fatal(err)
				}
				after := false
				for _, window := range snapshot.Windows {
					after = after || window.Name == "after"
				}
				if snapshot.Server.Socket != server.Socket || after != proved {
					t.Fatalf("proved=%v: wrong post-run topology: %+v", proved, snapshot)
				}
			}
		})
	}
}

// Native extension dispatch records the foreground process before exec and
// removes only that marker if exec returns an error.
func TestWorkspaceExtensionMarkerSurvivesExecAndClearsOnFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	world := t.TempDir()
	binary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, binary, "../../cmd/tmt")
	server := tmuxtest.Start(t)
	root := filepath.Join(world, "state")
	marker := filepath.Join(world, "marker")
	owner := filepath.Join(world, "owner")
	status := filepath.Join(world, "status")
	option := flavor.OptionNamespace + "workspace-command"
	fixture := "#!/bin/sh\nprintf '%s\n' \"$$\" > " + core.CommandWord(owner) + "\n" +
		"tmux -S " + core.CommandWord(server.Socket) + " show-options -pqv -t \"$TMUX_PANE\" " + option + " > " +
		core.CommandWord(marker+".tmp") + "\n/bin/mv " + core.CommandWord(marker+".tmp") + " " + core.CommandWord(marker) + "\nIFS= read -r ignored\n"
	if err := os.WriteFile(filepath.Join(world, "tmt-fixture"), []byte(fixture), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(world, "tmt-invalid"), []byte("not an executable format"), 0700); err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		flavor.EnvHome+"="+root, "PATH="+world+":"+clitest.ToolPath)
	launch := func(command string) string {
		t.Helper()
		options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"}, clitest.PaneEnvironment(t, env)...)
		script := "PATH=" + core.CommandWord(world+":"+clitest.ToolPath) + "; export PATH; " + command
		return strings.TrimSpace(server.Run(append(options, "/bin/sh -c "+core.CommandWord(script))...))
	}
	diagnostic := filepath.Join(world, "diagnostic")
	launch("exec " + core.CommandWord(binary) + " fixture 'literal value' 2>" + core.CommandWord(diagnostic))
	waitForPrivateFake(t, ctx, func() (bool, error) {
		if data, err := os.ReadFile(diagnostic); err == nil && len(data) != 0 {
			t.Fatalf("extension launch: %s", data)
		}
		_, err := os.Stat(marker)
		return err == nil, nil
	})
	wire, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(wire)))
	if err != nil {
		t.Fatal(err)
	}
	var command struct {
		Argv  []string
		Owner struct {
			PID   uint64
			Start string
		}
	}
	if err := json.Unmarshal(body, &command); err != nil {
		t.Fatalf("invalid marker %q: %v", body, err)
	}
	pid, err := os.ReadFile(owner)
	if err != nil || fmt.Sprint(command.Owner.PID) != strings.TrimSpace(string(pid)) || command.Owner.Start == "" ||
		!reflect.DeepEqual(command.Argv, []string{"tmt", "fixture", "literal value"}) {
		t.Fatalf("marker did not survive exec: %+v, PID %q (%v)", command, pid, err)
	}
	after := launch(core.CommandWord(binary) + " invalid >/dev/null 2>&1; " +
		`printf '%s\n' "$?" > ` + core.CommandWord(status) + "; IFS= read -r ignored")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		got, err := os.ReadFile(status)
		if os.IsNotExist(err) || err == nil && len(got) == 0 {
			return false, nil
		}
		if err == nil && string(got) != "1\n" {
			t.Fatalf("invalid extension exit = %q", got)
		}
		return err == nil, err
	})
	if got := server.Run("show-options", "-pqv", "-t", after, option); got != "" {
		t.Fatalf("failed exec left marker %q", got)
	}
	latest := filepath.Join(root, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(server.Socket))), "latest.json")
	if _, err := os.Stat(latest); err != nil {
		t.Fatalf("failed exec did not trigger caller capture: %v", err)
	}
}
