package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestRestorePlaceholderReason(t *testing.T) {
	pane, reason := "%4", "shell changed"
	for _, layout := range []bool{false, true} {
		r := workspaceRestoreReport{LayoutOnly: layout}
		r.Sessions = []workspace.RestoreSessionResult{{Name: "work", Action: "created", RetainedBootstrap: &pane, RetainedReason: &reason}}
		var out bytes.Buffer
		if err := r.Human(&out); err != nil || strings.Contains(out.String(), `"work": created`) != layout || !strings.Contains(out.String(), `"work": its placeholder shell %4 was left in place (shell changed); close it yourself`) {
			t.Fatalf("layout %t: %s %v", layout, out.String(), err)
		}
	}
}

func TestWorkspaceRestorePreflightRequiresExactShrinkConsentWithoutHostEffects(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	socket := filepath.Join(root.Dir, "missing.sock")
	store := filepath.Join(root.Dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(socket))))
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	legacy := func(body string) string {
		var checksum uint16
		for i := range len(body) {
			checksum = (checksum>>1 | (checksum&1)<<15) + uint16(body[i])
		}
		return fmt.Sprintf("%04x,%s", checksum, body)
	}
	base := workspace.Snapshot{
		CapturedAtMs: 5,
		Server: workspace.SnapshotServer{Socket: socket,
			Process: core.ProcessIncarnation{PID: 10, StartIdentity: "fixture-start"}},
		Sessions: []workspace.SnapshotSession{{ID: "$1", Name: "work",
			Windows: []workspace.SnapshotLink{{Index: 0, Window: "@1", Active: true}}}},
		Panes: []workspace.SnapshotPane{
			{ID: "%1", Window: "@1", Cwd: root.Dir, Width: 39, Height: 24},
			{ID: "%2", Window: "@1", Cwd: root.Dir, Left: 40, Width: 40, Height: 24},
		},
	}
	large := legacy("80x24,0,0{39x24,0,0,1,40x24,40,0,2}")
	base.Windows = []workspace.SnapshotWindow{{ID: "@1", Name: "window", Layout: large,
		VisibleLayout: large, Width: 80, Height: 24, ActivePane: "%1"}}
	if published, err := workspace.PublishRecorded(root, base); err != nil || !published {
		t.Fatalf("protected fixture = %t, %v", published, err)
	}
	small := legacy("80x24,0,0,1")
	base.CapturedAtMs++
	base.Windows[0].Layout, base.Windows[0].VisibleLayout = small, small
	base.Panes = base.Panes[:1]
	base.Panes[0].Width = 80
	if published, err := workspace.PublishRecorded(root, base); err != nil || !published {
		t.Fatalf("smaller fixture = %t, %v", published, err)
	}
	catalogue, err := workspace.ReadCatalogue(root, socket)
	if err != nil {
		t.Fatal(err)
	}
	entry := catalogue.Entries[1]
	inv := invocation{path: []string{"workspace", "restore"}, operands: []string{entry.ID},
		options: map[string]string{"socket": socket}, json: true}
	app := application{}
	_, refused := app.prepareWorkspaceRestore(root, inv, io.Discard)
	if refused == nil || refused.Code != "WORKSPACE_SMALLER_CONSENT_REQUIRED" ||
		!strings.Contains(refused.Message, "--expect "+entry.ID[2:]) {
		t.Fatalf("shrink consent = %+v", refused)
	}
	inv.options["expect"] = strings.Repeat("1", 64)
	if _, refused := app.prepareWorkspaceRestore(root, inv, io.Discard); refused == nil || refused.Code != "WORKSPACE_SNAPSHOT_CHANGED" {
		t.Fatalf("mismatched restore digest = %+v", refused)
	}
	inv.options["expect"] = entry.ID[2:]
	prepared, refused := app.prepareWorkspaceRestore(root, inv, io.Discard)
	if refused != nil {
		t.Fatalf("pinned shrink refused = %+v", refused)
	}
	if panes, agents := prepared.Counts(); panes != 1 || agents != 0 {
		t.Fatalf("wrong admitted snapshot: %d panes, %d agents", panes, agents)
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatalf("preflight opened a tmux socket: %v", err)
	}
}

func TestWorkspaceRestoreLayoutOnlyUsesPrivateSocketAndReportsRepeat(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("SHELL", "/bin/sh")
	root := home.Root{Dir: filepath.Join(world, "state")}
	t.Setenv(flavor.EnvHome, root.Dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	server := tmuxtest.Start(t)
	store := filepath.Join(root.Dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(server.Socket))))
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	layout := func() string {
		body := "80x24,0,0{39x24,0,0,1,40x24,40,0,2}"
		var checksum uint16
		for i := range len(body) {
			checksum = (checksum>>1 | (checksum&1)<<15) + uint16(body[i])
		}
		return fmt.Sprintf("%04x,%s", checksum, body)
	}()
	left, right := filepath.Join(world, "left"), filepath.Join(world, "right")
	for _, dir := range []string{left, right} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := workspace.Snapshot{
		CapturedAtMs: 9, Server: workspace.SnapshotServer{Socket: server.Socket,
			Process: core.ProcessIncarnation{PID: 10, StartIdentity: "historical-start"}},
		Sessions: []workspace.SnapshotSession{{ID: "$1", Name: "restored-fixture",
			Windows: []workspace.SnapshotLink{{Index: 0, Window: "@7", Active: true}}}},
		Windows: []workspace.SnapshotWindow{{ID: "@7", Name: "saved-window", Layout: layout,
			VisibleLayout: layout, Width: 80, Height: 24, ActivePane: "%2"}},
		Panes: []workspace.SnapshotPane{
			{ID: "%1", Window: "@7", Cwd: left, Width: 39, Height: 24},
			{ID: "%2", Window: "@7", Cwd: right, Index: 1, Left: 40, Width: 40, Height: 24},
		},
	}
	if published, err := workspace.PublishRecorded(root, snapshot); err != nil || !published {
		t.Fatalf("fixture publish = %t, %v", published, err)
	}
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	runner := &workspaceRestoreFixtureRunner{path: path, expected: make(map[string]string)}
	app := systemApplication()
	app.tmux = func() (tmux.Client, error) { return tmux.Client{Path: path, Process: runner}, nil }
	run := func() workspaceRestoreReport {
		t.Helper()
		var stdout, stderr bytes.Buffer
		args := []string{"workspace", "restore", "--socket", server.Socket, "--layout-only", "--json"}
		if status := app.run(t.Context(), args, &stdout, &stderr); status != 0 {
			t.Fatalf("layout restore exit %d: %s %s", status, &stdout, &stderr)
		}
		var report workspaceRestoreReport
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	first := run()
	if runner.cwdReads != 2 {
		t.Fatalf("fixture must observe each created pane's cwd: %d", runner.cwdReads)
	}
	if !first.LayoutOnly || first.Status != "completed" || len(first.Sessions) != 1 ||
		first.Sessions[0].Action != "created" || len(first.Windows) != 1 || len(first.Panes) != 2 ||
		first.Panes[0].Native == first.Panes[1].Native || first.Report == nil || filepath.Dir(*first.Report) != root.Dir {
		t.Fatalf("private layout result = %+v", first)
	}
	for i, valid := range []string{left, right} {
		want, err := filepath.EvalSymlinks(valid)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(server.Run("display-message", "-p", "-t", first.Panes[i].Native, "#{pane_current_path}"))
		if got != want {
			t.Fatalf("pane %d cwd = %q, want %q", i, got, want)
		}
	}
	if active := strings.TrimSpace(server.Run("display-message", "-p", "-t", first.Windows[0].Native, "#{pane_id}")); active != first.Panes[1].Native {
		t.Fatalf("active pane = %q", active)
	}
	if repeat := run(); len(repeat.Sessions) != 1 || repeat.Sessions[0].Action != "skip_existing" ||
		len(repeat.Windows) != 0 || len(repeat.Panes) != 0 {
		t.Fatalf("repeat duplicated layout: %+v", repeat)
	}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); native != "" {
		if !filepath.IsAbs(native) {
			t.Fatal("native parity binary must be absolute")
		}
		nativeServer := tmuxtest.Start(t)
		nativeRoot := home.Root{Dir: filepath.Join(world, "native")}
		nativeStore := filepath.Join(nativeRoot.Dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(nativeServer.Socket))))
		if err := os.MkdirAll(nativeStore, 0700); err != nil {
			t.Fatal(err)
		}
		snapshot.Server.Socket = nativeServer.Socket
		if published, err := workspace.PublishRecorded(nativeRoot, snapshot); err != nil || !published {
			t.Fatalf("native fixture publish = %t, %v", published, err)
		}
		bin := filepath.Join(world, "fixture-bin")
		if err := os.Mkdir(bin, 0700); err != nil {
			t.Fatal(err)
		}
		tmux, err := exec.LookPath("tmux")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(tmux, filepath.Join(bin, "tmux")); err != nil {
			t.Fatal(err)
		}
		command := exec.CommandContext(t.Context(), native, "workspace", "restore", "--socket", nativeServer.Socket, "--layout-only", "--json")
		command.Dir = world
		command.Env = append(tmuxtest.GuardEnv(), "TMT_HOME="+nativeRoot.Dir, "HOME="+world,
			"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "SHELL=/bin/sh", "PATH="+bin+":/usr/bin:/bin")
		data, err := clitest.CombinedOutput(command)
		if err != nil {
			t.Fatalf("native guarded restore: %v\n%s", err, data)
		}
		var nativeReport workspaceRestoreReport
		if err := json.Unmarshal(data, &nativeReport); err != nil || nativeReport.Status != first.Status ||
			len(nativeReport.Sessions) != 1 || nativeReport.Sessions[0].Action != "created" ||
			len(nativeReport.Windows) != 1 || len(nativeReport.Panes) != 2 {
			t.Fatalf("native restore shape differs: %v\n%s", err, data)
		}
		for i := range first.Panes {
			const format = "#{pane_current_path}|#{pane_width}|#{pane_height}|#{pane_left}|#{pane_top}|#{pane_active}"
			want := strings.TrimSpace(nativeServer.Run("display-message", "-p", "-t", nativeReport.Panes[i].Native, format))
			got := strings.TrimSpace(server.Run("display-message", "-p", "-t", first.Panes[i].Native, format))
			if first.Panes[i].Recorded != nativeReport.Panes[i].Recorded || got != want {
				t.Fatalf("restored pane %d differs: Go %q, native %q", i, got, want)
			}
		}
	}

	// A separate snapshot can merge into the original, still unbound lone
	// window. The shared restored window is invocation-owned to both links.
	original := strings.TrimSpace(server.Run("display-message", "-p", "-t", "=t:", "#{window_id}:#{pane_id}"))
	snapshot.Server.Socket = server.Socket
	snapshot.CapturedAtMs++
	snapshot.Sessions[0].Name = "t"
	snapshot.Sessions = append(snapshot.Sessions, workspace.SnapshotSession{
		ID: "$2", Name: "linked-fixture", Windows: []workspace.SnapshotLink{{Window: "@7", Active: true}},
	})
	if published, err := workspace.PublishRecorded(root, snapshot); err != nil || !published {
		t.Fatalf("merge fixture publish = %t, %v", published, err)
	}
	merged := run()
	if len(merged.Windows) != 1 || len(merged.Panes) != 2 || len(merged.Sessions) != 2 ||
		merged.Sessions[0].Action != "merged" || merged.Sessions[1].Action != "created" ||
		merged.Sessions[1].RetainedBootstrap != nil {
		t.Fatalf("fresh merge and shared window = %+v", merged)
	}
	if got := strings.TrimSpace(server.Run("display-message", "-p", "-t", "=t:", "#{window_id}:#{pane_id}")); got != original {
		t.Fatalf("fresh original window changed: %q -> %q", original, got)
	}
	if got := strings.TrimSpace(server.Run("list-windows", "-t", "=linked-fixture:", "-F", "#{window_id}")); got != merged.Windows[0].Native {
		t.Fatalf("linked session has windows %q, want %s", got, merged.Windows[0].Native)
	}

}

// Linux can expose a split pane's inherited cwd before its child applies -c.
// Only the fixture waits for readiness. The real restore still makes the
// native single guarded observation and refuses a persistent mismatch.
type workspaceRestoreFixtureRunner struct {
	process.Runner
	path     string
	expected map[string]string
	cwdReads int
}

func (r *workspaceRestoreFixtureRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	result, err := r.Runner.Run(ctx, spec)
	if err != nil || result.ExitCode != 0 || spec.Path != r.path || len(spec.Args) < 4 {
		return result, err
	}
	args := spec.Args[3:]
	if args[0] == "if-shell" && len(args) >= 5 {
		words := strings.Fields(args[len(args)-2])
		args = nil
		for _, word := range words {
			decoded, err := strconv.Unquote(word)
			if err != nil {
				return result, nil
			}
			args = append(args, decoded)
		}
	}
	if len(args) == 0 {
		return result, nil
	}
	switch args[0] {
	case "new-session", "new-window", "split-window":
		fields := strings.Split(strings.TrimSuffix(string(result.Stdout), "\n"), "\t")
		if len(fields) != 8 {
			return result, nil
		}
		for i := 1; i+1 < len(args); i++ {
			if args[i] == "-c" {
				r.expected[fields[5]] = args[i+1]
				break
			}
		}
	case "display-message":
		if len(args) == 5 && args[2] == "-t" && strings.Contains(args[4], "#{pane_current_path}") {
			if expected := r.expected[args[3]]; expected != "" {
				r.cwdReads++
				return r.waitForFixtureCwd(ctx, spec, result, expected)
			}
		}
	}
	return result, nil
}

func (r *workspaceRestoreFixtureRunner) waitForFixtureCwd(ctx context.Context, spec ports.ProcessSpec, result ports.Bounded, expected string) (ports.Bounded, error) {
	want, err := os.Stat(expected)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		actual := strings.TrimSuffix(string(result.Stdout), "\n")
		if actual != "" && !filepath.IsAbs(actual) {
			return result, nil
		}
		if got, err := os.Stat(actual); err == nil && os.SameFile(got, want) {
			return result, nil
		}
		select {
		case <-ctx.Done():
			return result, nil // let the production verifier refuse this observation
		case <-ticker.C:
			result, err = r.Runner.Run(ctx, spec)
			if err != nil || result.ExitCode != 0 {
				return result, err
			}
		}
	}
}

// Native workspace_restore_command revives only newly rebuilt panes and
// forwards literal extension argv and cwd through the selected executable.
func TestWorkspaceRestoreRevivesPrivateExternalCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	binary := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, binary, "../../cmd/tmt")
	for _, tc := range []struct{ name, executable, homeKey string }{
		{"go", binary, flavor.EnvHome}, {"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.executable == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			world := t.TempDir()
			root := home.Root{Dir: filepath.Join(world, "state")}
			t.Setenv("PATH", world+":"+clitest.ToolPath)
			t.Setenv("SHELL", "/bin/sh")
			// Linux can report the server's cwd between fork and the child's
			// chdir. Start the private server in the one-pane fixture cwd.
			t.Chdir(world)
			server := tmuxtest.Start(t)
			record := filepath.Join(world, "ran")
			probe := "#!/bin/sh\nprintf '%s\n%s\n' \"$PWD\" \"$1\" >> " + core.CommandWord(record) + "\n"
			if err := os.WriteFile(filepath.Join(world, "tmt-revivalfixture"), []byte(probe), 0700); err != nil {
				t.Fatal(err)
			}
			store := filepath.Join(root.Dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(server.Socket))))
			if err := os.MkdirAll(store, 0700); err != nil {
				t.Fatal(err)
			}
			const literal = "kept ' verbatim; $(never exec)"
			body := "80x24,0,0,1"
			var checksum uint16
			for i := range len(body) {
				checksum = (checksum>>1 | (checksum&1)<<15) + uint16(body[i])
			}
			layout := fmt.Sprintf("%04x,%s", checksum, body)
			snapshot := workspace.Snapshot{
				CapturedAtMs: 9, Server: workspace.SnapshotServer{Socket: server.Socket,
					Process: core.ProcessIncarnation{PID: 10, StartIdentity: "historical-start"}},
				Sessions: []workspace.SnapshotSession{{ID: "$1", Name: "revival-fixture",
					Windows: []workspace.SnapshotLink{{Index: 0, Window: "@1", Active: true}}}},
				Windows: []workspace.SnapshotWindow{{ID: "@1", Name: "saved-window", Layout: layout, VisibleLayout: layout,
					Width: 80, Height: 24, ActivePane: "%1"}},
				Panes: []workspace.SnapshotPane{{ID: "%1", Window: "@1", Cwd: world, Width: 80, Height: 24,
					Command: &workspace.SnapshotCommand{Argv: []string{"tmt", "revivalfixture", literal},
						Owner: core.ProcessIncarnation{PID: 11, StartIdentity: "historical-owner"}}}},
			}
			if published, err := workspace.PublishRecorded(root, snapshot); err != nil || !published {
				t.Fatalf("publish = %v (%v)", published, err)
			}
			env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
				tc.homeKey+"="+root.Dir, "PATH="+world+":"+clitest.ToolPath)
			catalogue, err := workspace.ReadCatalogue(root, server.Socket)
			if err != nil || len(catalogue.Entries) != 1 {
				t.Fatalf("private catalogue = %+v (%v)", catalogue, err)
			}
			base := []string{"workspace", "restore", "--socket", server.Socket, "--json"}
			implicit, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: tc.executable,
				Args: base, Dir: world, Env: env, Timeout: 8 * time.Second, MaxOut: 64 << 10})
			if err != nil || implicit.ExitCode != 1 || !bytes.Contains(implicit.Stdout, []byte("WORKSPACE_NO_AGENT_GENERATION")) {
				t.Fatalf("implicit restore = %d %q (%v)", implicit.ExitCode, implicit.Stdout, err)
			}
			restore := func() workspaceRestoreReport {
				t.Helper()
				res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: tc.executable,
					Args: append(base, catalogue.Entries[0].ID), Dir: world, Env: env,
					Timeout: 12 * time.Second, MaxOut: 64 << 10})
				var report workspaceRestoreReport
				if err != nil || res.ExitCode != 0 || json.Unmarshal(res.Stdout, &report) != nil {
					t.Fatalf("restore exit=%d stdout=%q stderr=%q (%v)", res.ExitCode, res.Stdout, res.Stderr, err)
				}
				return report
			}
			first := restore()
			if first.LayoutOnly || first.Status != "completed" || len(first.Revival) != 1 || first.Revival[0].Status != "relaunched" {
				t.Fatalf("revival report = %+v", first)
			}
			physical, err := filepath.EvalSymlinks(world)
			if err != nil {
				t.Fatal(err)
			}
			var launched []byte
			waitForPrivateFake(t, ctx, func() (bool, error) {
				got, err := os.ReadFile(record)
				if os.IsNotExist(err) {
					return false, nil
				}
				if err != nil {
					return false, err
				}
				cwd, argv, complete := strings.Cut(string(got), "\n")
				if !complete || !strings.HasSuffix(argv, "\n") {
					return false, nil
				}
				actual, err := filepath.EvalSymlinks(cwd)
				if err != nil || actual != physical || argv != literal+"\n" {
					return false, fmt.Errorf("external argv/cwd = %q (%v)", got, err)
				}
				launched = got
				return true, nil
			})
			repeat := restore()
			if len(repeat.Revival) != 1 || repeat.Revival[0].Status != "skipped" ||
				repeat.Revival[0].Message != "skipped (existing session)" {
				t.Fatalf("repeat report = %+v", repeat)
			}
			if data, err := os.ReadFile(record); err != nil || !bytes.Equal(data, launched) {
				t.Fatalf("revival replay or argv drift: %q (%v)", data, err)
			}
		})
	}
}

// Native workspace_restore_command.rs::identities reads the saved panes'
// current identities before reaching the host; a failed read names that read
// and writes no restore report.
func TestWorkspaceRestoreReportsUnreadableIdentitiesLikeNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	binary := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, binary, "../../cmd/tmt")
	for _, tc := range []struct{ name, executable, homeKey, database string }{
		{"go", binary, flavor.EnvHome, home.DatabaseName}, {"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "tmt.db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.executable == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			world := t.TempDir()
			root := home.Root{Dir: filepath.Join(world, "state")}
			t.Setenv("PATH", world+":"+clitest.ToolPath)
			t.Setenv("SHELL", "/bin/sh")
			t.Chdir(world)
			server := tmuxtest.Start(t)
			env := append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
				tc.homeKey+"="+root.Dir, "PATH="+world+":"+clitest.ToolPath)
			run := func(args ...string) ports.Bounded {
				t.Helper()
				res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: tc.executable, Args: args, Dir: world, Env: env,
					Timeout: 8 * time.Second, MaxOut: 64 << 10})
				if err != nil {
					t.Fatalf("%v: %v", args, err)
				}
				return res
			}
			created := run("identity", "create", "Saved", "--json")
			var identity struct{ Identity core.Identity }
			if created.ExitCode != 0 || json.Unmarshal(created.Stdout, &identity) != nil || !core.ValidUUID(string(identity.Identity.ID)) {
				t.Fatalf("create identity exit=%d stdout=%q stderr=%q", created.ExitCode, created.Stdout, created.Stderr)
			}
			db, err := sql.Open("sqlite", filepath.Join(root.Dir, tc.database))
			if err != nil {
				t.Fatal(err)
			}
			_, writeErr := db.ExecContext(ctx, "INSERT INTO _migrations VALUES (?, 'future-schema', 'fixture')", storage.SchemaVersion+1)
			if err := errors.Join(writeErr, db.Close()); err != nil {
				t.Fatal(err)
			}
			body := "80x24,0,0,1"
			var checksum uint16
			for i := range len(body) {
				checksum = (checksum>>1 | (checksum&1)<<15) + uint16(body[i])
			}
			layout := fmt.Sprintf("%04x,%s", checksum, body)
			snapshot := workspace.Snapshot{
				CapturedAtMs: 9, Server: workspace.SnapshotServer{Socket: server.Socket,
					Process: core.ProcessIncarnation{PID: 10, StartIdentity: "historical-start"}},
				Sessions: []workspace.SnapshotSession{{ID: "$1", Name: "unreadable-identities",
					Windows: []workspace.SnapshotLink{{Index: 0, Window: "@1", Active: true}}}},
				Windows: []workspace.SnapshotWindow{{ID: "@1", Name: "saved-window", Layout: layout, VisibleLayout: layout,
					Width: 80, Height: 24, ActivePane: "%1"}},
				Panes: []workspace.SnapshotPane{{ID: "%1", Window: "@1", Cwd: world, Width: 80, Height: 24,
					Identity: &workspace.SnapshotIdentity{ID: string(identity.Identity.ID), Name: "Saved", Lifetime: "saved", Binding: "previous"}}},
			}
			store := filepath.Join(root.Dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(server.Socket))))
			if err := os.MkdirAll(store, 0700); err != nil {
				t.Fatal(err)
			}
			if published, err := workspace.PublishRecorded(root, snapshot); err != nil || !published {
				t.Fatalf("publish = %v (%v)", published, err)
			}
			catalogue, err := workspace.ReadCatalogue(root, server.Socket)
			if err != nil || len(catalogue.Entries) != 1 {
				t.Fatalf("private catalogue = %+v (%v)", catalogue, err)
			}
			res := run("workspace", "restore", catalogue.Entries[0].ID, "--socket", server.Socket, "--json")
			var failure struct {
				Error struct{ Code, Message string }
			}
			if res.ExitCode != 1 || json.Unmarshal(res.Stdout, &failure) != nil ||
				failure.Error.Code != "WORKSPACE_RESTORE_UNAVAILABLE" ||
				failure.Error.Message != "Could not read current workspace identities." {
				t.Fatalf("restore exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
			}
			if _, err := os.Stat(filepath.Join(root.Dir, "restore-last.json")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("restore report before reaching the host: %v", err)
			}
			if sessions := server.Run("list-sessions", "-F", "#{session_name}"); strings.Contains(sessions, "unreadable-identities") {
				t.Fatalf("host was reached: %q", sessions)
			}
		})
	}
}
