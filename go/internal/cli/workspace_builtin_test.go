package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	var restored builtinRestoreReport
	raw = compare("workspace", "restore", "--host", "pty", "--fresh", "archive", "--json")
	if err := json.Unmarshal(raw, &restored); err != nil || !restored.Fresh || restored.Status != "partial" ||
		len(restored.Members) != 1 || restored.Members[0].Reason != "identity_missing" || restored.Report == nil {
		t.Fatalf("built-in restore = %s (%v)", raw, err)
	}
	if _, err := os.Stat(*restored.Report); err != nil {
		t.Fatalf("restore report not written: %v", err)
	}
	run(2, "workspace", "restore", "--fresh", "--json")
	run(2, "workspace", "restore", "--host", "pty", "--layout-only", "--json")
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
	check(goPath)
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
