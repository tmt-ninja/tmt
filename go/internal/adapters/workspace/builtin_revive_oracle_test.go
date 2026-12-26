package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestWorkspaceBuiltinRevivesPrivateSavedMember(t *testing.T) {
	buildDir := t.TempDir()
	executable := filepath.Join(buildDir, flavor.Binary)
	var flags []string
	if flavor.NativeCompatible {
		flags = append(flags, "-tags=nativecompat")
	}
	if err := clitest.CopyBuild(t.Context(), executable, "../../../cmd/tmt", flags...); err != nil {
		t.Fatal(err)
	}
	const fake = `package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("codex-cli 0.110.0")
		return
	}
	cwd, err := os.Getwd()
	if err != nil { panic(err) }
	path := os.Getenv("RESTORE_PROOF")
	if err := os.WriteFile(path+".tmp", []byte(strings.Join(append([]string{cwd}, os.Args[1:]...), "\n")+"\n"), 0600); err != nil { panic(err) }
	if err := os.Rename(path+".tmp", path); err != nil { panic(err) }
	if owner := os.Getenv("RESTORE_OWNER_PROOF"); owner != "" {
		if err := os.WriteFile(owner+".tmp", []byte(fmt.Sprint(os.Getppid())), 0600); err != nil { panic(err) }
		if err := os.Rename(owner+".tmp", owner); err != nil { panic(err) }
	}
	fmt.Println("› Ask Codex to do anything")
	fmt.Println("← for agents · ? for shortcuts")
	for console := bufio.NewScanner(os.Stdin); console.Scan(); {
		if console.Text() == "__fixture_exit__" { return }
	}
}
`
	source := filepath.Join(buildDir, "fake.go")
	if err := os.WriteFile(source, []byte(fake), 0600); err != nil {
		t.Fatal(err)
	}
	fakeBinary := filepath.Join(buildDir, "codex")
	build := clitest.FixtureBuild(t.Context(), "-o", fakeBinary, source)
	if body, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build private fake Codex: %v\n%s", err, body)
	}
	fakeBytes, err := os.ReadFile(fakeBinary)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, executable, envHome string
	}{{"go", executable, flavor.EnvHome}} {
		for _, fresh := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/fresh=%t", tc.name, fresh), func(t *testing.T) {
				verifyBuiltinRevival(t, tc.executable, tc.envHome, fakeBytes, fresh)
			})
		}
		t.Run(tc.name+"/tmux-saved", func(t *testing.T) {
			verifyTmuxRevival(t, tc.executable, tc.envHome, fakeBytes)
		})
	}
}

func verifyBuiltinRevival(t *testing.T, executable, envHome string, fake []byte, fresh bool) {
	t.Helper()
	world, err := os.MkdirTemp("", "g4-wsr-")
	if err != nil {
		t.Fatal(err)
	}
	userHome, folder, bin := filepath.Join(world, "home"), filepath.Join(world, "work"), filepath.Join(world, "bin")
	root, err := home.Resolve(func(key string) (string, bool) {
		return filepath.Join(world, "state"), key == flavor.EnvHome
	}, userHome)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		sockets, err := filepath.Glob(filepath.Join(root.Dir, "pty", "pty_*.sock"))
		for _, path := range sockets {
			err = errors.Join(err, closeBuiltinSupervisor(path))
		}
		if err != nil {
			t.Errorf("private restore cleanup unconfirmed, retained %s: %v", world, err)
			return
		}
		if err := os.RemoveAll(world); err != nil {
			t.Error(err)
		}
	}()
	// Keep the socket path short even when the test's TMPDIR is long.
	// The process-wide migration is fixture setup, outside the restore deadline.
	seed := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(root.Dir, os.DirFS(seed.Dir)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, dir := range []string{userHome, folder, bin, filepath.Join(world, "codex-home"), filepath.Join(world, "claude-home"), filepath.Join(world, "gemini-home")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	proof := filepath.Join(world, "argv")
	if err := os.WriteFile(filepath.Join(bin, "codex"), fake, 0700); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"claude", "gemini"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// No discovery of host providers or a default socket is possible.
	env := append(tmuxtest.GuardEnv(), "HOME="+userHome, envHome+"="+root.Dir, "PATH="+bin+":/usr/bin:/bin",
		"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "CODEX_HOME="+filepath.Join(world, "codex-home"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-home"), "GEMINI_CLI_HOME="+filepath.Join(world, "gemini-home"),
		"RESTORE_PROOF="+proof)
	id := core.IdentityID("60000000-0000-4000-8000-000000000010")
	const providerSession = "ed3e0815-19b0-468f-897d-c4217150d2df"
	database := root.Database
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: id, Name: "Recovered", CanonicalName: "recovered", Lifetime: core.LifetimeSaved}, 1000)
	})
	if err := errors.Join(writeErr, store.Close()); err != nil {
		t.Fatal(err)
	}
	seedBuiltinRevival(t, ctx, root, database, id, providerSession, folder)

	run := func() BuiltinRestoreRow {
		t.Helper()
		args := []string{"workspace", "restore", "--host", "pty", "--json"}
		if fresh {
			args = append(args, "--fresh")
		}
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir, cmd.Env = world, env
		body, err := clitest.CombinedOutput(cmd)
		var report struct {
			Status  string
			Members []BuiltinRestoreRow
		}
		if decodeErr := json.Unmarshal(body, &report); err != nil || decodeErr != nil || report.Status != "completed" ||
			len(report.Members) != 1 || report.Members[0].IdentityID != id {
			if contents, err := os.ReadFile(proof); err == nil {
				t.Logf("private fake argv: %s", contents)
			}
			logs, _ := filepath.Glob(filepath.Join(root.Dir, "pty", "*.startup.log"))
			for _, path := range logs {
				if contents, err := os.ReadFile(path); err == nil {
					t.Logf("%s: %s", filepath.Base(path), contents)
				}
			}
			t.Fatalf("restore %q: %v, decode %v\n%s", args, err, decodeErr, body)
		}
		return report.Members[0]
	}
	wantReason := "resume_requested"
	if fresh {
		wantReason = "fresh"
	}
	if row := run(); row.Status != "started" || row.Reason != wantReason {
		t.Fatalf("first restore = %+v", row)
	}
	// The fake publishes its exact cwd and argv before it reads the console.
	// Re-observe the committed binding and peer only after that fixture signal.
	raw := readBuiltinRevivalProof(t, ctx, proof)
	identity, binding := readBuiltinRevivalBinding(t, ctx, root.Database, id)
	observed, err := pty.ReadTerminalState(ctx, root, identity, binding)
	if err != nil || observed.Ended != nil || observed.Shell {
		t.Fatalf("read exact restored member: %+v (%v)", observed, err)
	}
	actual := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	resolved, err := filepath.EvalSymlinks(actual[0])
	expected, wantErr := filepath.EvalSymlinks(folder)
	if err != nil || wantErr != nil || resolved != expected {
		t.Fatalf("fake started in %q, want %q (%v, %v)", actual[0], folder, err, wantErr)
	}
	if slices.Contains(actual[1:], "resume") == fresh || slices.Contains(actual[1:], providerSession) == fresh {
		t.Fatalf("fresh=%t, provider argv = %q", fresh, actual[1:])
	}
	if row := run(); row.Status != "skipped" || row.Reason != "live" {
		t.Fatalf("repeat restore = %+v", row)
	}
	_, next := readBuiltinRevivalBinding(t, ctx, root.Database, id)
	if next.ID != binding.ID {
		t.Fatalf("repeat restore replaced live binding: %s -> %s", binding.ID, next.ID)
	}
	if !fresh {
		return
	}
	// The member's record holds the new conversation now, so the command that
	// the restore kept is what opens the one before.
	command := earlierCommands(t, root)["Recovered"]
	stop := exec.CommandContext(ctx, executable, "stop", "--close", "Recovered")
	stop.Dir, stop.Env = world, env
	if body, err := clitest.CombinedOutput(stop); err != nil {
		t.Fatalf("stop: %v\n%s", err, body)
	}
	if err := os.Remove(proof); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(bin, flavor.Binary)); err != nil {
		t.Fatal(err)
	}
	pasted := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	pasted.Dir, pasted.Env = world, env
	body, runErr := clitest.CombinedOutput(pasted)
	if _, err := os.Stat(proof); err != nil {
		t.Fatalf("%s: %v\n%s", command, runErr, body)
	}
	actual = strings.Split(strings.TrimSuffix(string(readBuiltinRevivalProof(t, ctx, proof)), "\n"), "\n")
	if resolved, err := filepath.EvalSymlinks(actual[0]); err != nil || resolved != expected ||
		!slices.Contains(actual[1:], "resume") || !slices.Contains(actual[1:], providerSession) {
		t.Fatalf("%s started the provider with %q (%v)", command, actual, err)
	}
}

// earlierCommands reads what a restore with new conversations kept.
func earlierCommands(t *testing.T, root home.Root) map[string]string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root.Dir, earlierFile))
	var kept struct{ Conversations []EarlierConversation }
	if err := errors.Join(err, json.Unmarshal(body, &kept)); err != nil {
		t.Fatal(err)
	}
	commands := make(map[string]string)
	for _, left := range kept.Conversations {
		commands[left.Name] = left.Command
	}
	return commands
}

func readBuiltinRevivalBinding(t *testing.T, ctx context.Context, database string, id core.IdentityID) (core.Identity, core.Binding) {
	t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var identity core.Identity
	var binding core.Binding
	err = db.QueryRowContext(ctx, `SELECT i.id,i.name,i.canonical_name,i.lifetime,b.id,b.identity_id,
		b.transport,b.server_id,b.socket_path,b.server_pid,b.server_start_time,b.pane_id,b.pane_pid,b.pane_incarnation
		FROM identities i JOIN bindings b ON b.identity_id=i.id WHERE i.id=? AND i.retired_at_ms IS NULL`, id).
		Scan(&identity.ID, &identity.Name, &identity.CanonicalName, &identity.Lifetime, &binding.ID, &binding.IdentityID,
			&binding.Server.Host, &binding.Server.ID, &binding.Server.Socket, &binding.Server.PID, &binding.Server.StartTime,
			&binding.PaneID, &binding.PanePID, &binding.PaneIncarnation)
	if err != nil {
		t.Fatalf("read exact restored binding: %v", err)
	}
	return identity, binding
}

func seedWorkspaceRevivalSession(t *testing.T, ctx context.Context, database string, id core.IdentityID, session string) {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id, channel)
		VALUES (?, 'codex', 'codex', 'embedded', ?, 0)`, id, session)
	storagetest.KnowStartOptions(t, db)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

func seedBuiltinRevival(t *testing.T, ctx context.Context, root home.Root, database string, id core.IdentityID, session, folder string) {
	t.Helper()
	seedWorkspaceRevivalSession(t, ctx, database, id, session)
	harness, mode := "codex", "embedded"
	data, err := EncodeBuiltin(BuiltinSnapshot{CapturedAtMs: 1234, Members: []BuiltinMember{{
		Cwd: &folder, Identity: SnapshotIdentity{ID: string(id), Name: "Recovered", Lifetime: "saved",
			Binding: "previous", Harness: &harness, Mode: &mode, Session: &session},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root.Dir, "workspace", "pty")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "latest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func readBuiltinRevivalProof(t *testing.T, ctx context.Context, path string) []byte {
	t.Helper()
	timer := time.NewTicker(10 * time.Millisecond)
	defer timer.Stop()
	for {
		raw, err := os.ReadFile(path)
		if err == nil {
			return raw
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("private provider did not record its argv: %v", ctx.Err())
		case <-timer.C:
		}
	}
}

func verifyTmuxRevival(t *testing.T, executable, envHome string, fake []byte) {
	t.Helper()
	world := t.TempDir()
	state := filepath.Join(world, "state")
	cwd := filepath.Join(world, "work")
	bin := filepath.Join(world, "bin")
	proof := filepath.Join(world, "argv")
	ownerProof := filepath.Join(world, "launcher-pid")
	codexHome := filepath.Join(world, "codex-home")
	for _, path := range []string{cwd, bin, codexHome, filepath.Join(world, "claude-home"), filepath.Join(world, "gemini-home")} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "codex"), fake, 0700); err != nil {
		t.Fatal(err)
	}
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	sessions := filepath.Join(codexHome, "sessions", "2026", "11", "30")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessions, "rollout-2026-11-30T00-00-00-"+session+".jsonl"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + world, envHome + "=" + state, "PATH=" + bin + ":" + clitest.ToolPath, "SHELL=/bin/sh",
		"XDG_CONFIG_HOME=" + filepath.Join(world, "config"), "CODEX_HOME=" + codexHome,
		"CLAUDE_CONFIG_DIR=" + filepath.Join(world, "claude-home"), "GEMINI_CLI_HOME=" + filepath.Join(world, "gemini-home"),
		"RESTORE_PROOF=" + proof, "RESTORE_OWNER_PROOF=" + ownerProof}
	clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), env...))
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		t.Setenv(key, value)
	}
	// The private server and client start in the saved directory so the
	// verifier's one read is stable across the Linux fork/chdir boundary.
	t.Chdir(cwd)
	server := tmuxtest.Start(t)
	root := home.Root{Dir: state, Database: filepath.Join(state, home.DatabaseName)}
	root = storagetest.Seed(t, state)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	call := func(args ...string) []byte {
		t.Helper()
		res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable, Args: args, Dir: cwd,
			Env: tmuxtest.Env(), Timeout: 10 * time.Second, MaxOut: 64 << 10})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("%v: exit=%d stdout=%q stderr=%q (%v)", args, res.ExitCode, res.Stdout, res.Stderr, err)
		}
		return res.Stdout
	}
	var created struct{ Identity core.Identity }
	if err := json.Unmarshal(call("identity", "create", "Recovered", "--json"), &created); err != nil || !core.ValidUUID(string(created.Identity.ID)) {
		t.Fatalf("create retained identity: %+v (%v)", created, err)
	}
	id := created.Identity.ID
	seedWorkspaceRevivalSession(t, ctx, root.Database, id, session)
	store := filepath.Join(root.Dir, "workspace", digestHex([]byte(server.Socket)))
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	layoutBody := "80x24,0,0{39x24,0,0,1,40x24,40,0,2}"
	var checksum uint16
	for _, b := range []byte(layoutBody) {
		checksum = (checksum>>1 | (checksum&1)<<15) + uint16(b)
	}
	layout := fmt.Sprintf("%04x,%s", checksum, layoutBody)
	saved := &SnapshotIdentity{ID: string(id), Name: "Recovered", Lifetime: "saved", Binding: "previous"}
	snapshot := Snapshot{
		CapturedAtMs: 42, Server: SnapshotServer{Socket: server.Socket, Process: core.ProcessIncarnation{PID: 10, StartIdentity: "historical"}},
		Sessions: []SnapshotSession{
			{ID: "$1", Name: "revived-agent", Windows: []SnapshotLink{{Index: 0, Window: "@1", Active: true}}},
			{ID: "$2", Name: "linked-agent", Windows: []SnapshotLink{{Index: 0, Window: "@1", Active: true}}},
		},
		Windows: []SnapshotWindow{{ID: "@1", Name: "work", Layout: layout, VisibleLayout: layout, Width: 80, Height: 24, ActivePane: "%1"}},
		Panes: []SnapshotPane{
			{ID: "%1", Window: "@1", Width: 39, Height: 24, Cwd: cwd, Identity: saved},
			{ID: "%2", Window: "@1", Index: 1, Left: 40, Width: 40, Height: 24, Cwd: cwd, Identity: saved},
		},
	}
	if published, err := PublishRecorded(root, snapshot); err != nil || !published {
		t.Fatalf("publish tmux snapshot: %v (%v)", published, err)
	}
	catalogue, err := ReadCatalogue(root, server.Socket)
	if err != nil || len(catalogue.Entries) != 1 {
		t.Fatalf("private catalogue: %+v (%v)", catalogue, err)
	}
	generation := catalogue.Entries[0].ID
	run := func() LayoutRestoreResult {
		t.Helper()
		var result struct {
			Status string
			LayoutRestoreResult
		}
		body := call("workspace", "restore", generation, "--expect", strings.TrimPrefix(generation, "g:"), "--socket", server.Socket, "--json")
		if err := json.Unmarshal(body, &result); err != nil || result.Status != "completed" {
			t.Fatalf("tmux revival: %s (%v)", body, err)
		}
		return result.LayoutRestoreResult
	}
	first := run()
	if len(first.Windows) != 1 || len(first.Sessions) != 2 || len(first.Revival) != 2 || first.Revival[0].Status != "started" ||
		first.Revival[0].Native == nil || first.Revival[1].Message != "skipped (identity already selected)" {
		t.Fatalf("linked or duplicate revival: %+v", first)
	}
	actual := strings.Split(strings.TrimSuffix(string(readBuiltinRevivalProof(t, ctx, proof)), "\n"), "\n")
	resolved, err := filepath.EvalSymlinks(cwd)
	observed, observedErr := filepath.EvalSymlinks(actual[0])
	if err != nil || observedErr != nil || observed != resolved ||
		!slices.Contains(actual[1:], "resume") || !slices.Contains(actual[1:], session) {
		t.Fatalf("saved tmux session argv/cwd: %q (%v)", actual, errors.Join(err, observedErr))
	}
	before, err := os.Stat(proof)
	if err != nil {
		t.Fatal(err)
	}
	// The revived launcher closes its store after admission, then rereads the
	// binding for the running badge (native run.rs pane_badge::refresh, Go
	// refreshRuntimePaneBadge). That reopen may run WAL recovery, which the
	// repeat's zero-wait identity read reports as SQLITE_BUSY_RECOVERY. The
	// badge is written after that read, and on tmux nothing reads storage
	// again until the usage sampler's first tick.
	waitRunningBadge(t, ctx, server, *first.Revival[0].Native)
	repeat := run()
	if len(repeat.Revival) != 2 || repeat.Revival[0].Message != "skipped (already running)" ||
		repeat.Revival[1].Message != "skipped (already running)" || len(repeat.Panes) != 0 {
		t.Fatalf("repeat tmux restore: %+v", repeat)
	}
	after, err := os.Stat(proof)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("repeat changed the running foreground: %v", err)
	}
	// Let the fake provider return normally and prove its launcher has
	// finished the final native/Go writes before cleaning the private root.
	pid, err := strconv.Atoi(string(readBuiltinRevivalProof(t, ctx, ownerProof)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid restored launcher PID: %d (%v)", pid, err)
	}
	start, ok := sys.ReadProcessStarts(ctx, []int{pid})
	if !ok || len(start) != 1 || start[0].State == 'X' {
		t.Fatalf("cannot observe restored launcher: %+v", start)
	}
	pane := *first.Revival[0].Native
	server.Run("send-keys", "-t", pane, "-l", "__fixture_exit__")
	server.Run("send-keys", "-t", pane, "Enter")
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, ok := sys.ReadProcessStarts(ctx, []int{pid})
		if ok && len(current) == 1 && (current[0].State == 'X' || current[0].Seconds != start[0].Seconds) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("restored launcher did not exit cleanly before cleanup: %v", ctx.Err())
		case <-ticker.C:
		}
	}
}

// waitRunningBadge waits for the post-admission badge on the exact revived
// pane. Native and Go render the same running label.
func waitRunningBadge(t *testing.T, ctx context.Context, server *tmuxtest.Server, pane string) {
	t.Helper()
	option := tmux.BadgeOption
	const want = "#[push-default]#[fg=green]●#[default]#[pop-default] Recovered (tmt)"
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		got := strings.TrimSuffix(server.Run("show-options", "-pqv", "-t", pane, option), "\n")
		if got == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("revived launcher never published its running badge: %q (%v)", got, ctx.Err())
		case <-ticker.C:
		}
	}
}
