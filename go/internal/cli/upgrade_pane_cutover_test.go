//go:build (darwin || linux) && nativecompat && !trial

package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const (
	cutoverOwner    core.IdentityID = "11111111-1111-4111-8111-111111111111"
	cutoverOther    core.IdentityID = "22222222-2222-4222-8222-222222222222"
	cutoverBinding  core.BindingID  = "33333333-3333-4333-8333-333333333333"
	cutoverReserved core.BindingID  = "44444444-4444-4444-8444-444444444444"
	cutoverServerID                 = "55555555-5555-4555-8555-555555555555"
)

type paneCutoverFixture struct {
	server       *tmuxtest.Server
	binding      core.Binding
	root         home.Root
	home, bin    string
	legacyMarker string
}

func newPaneCutoverFixture(t *testing.T, withDatabase bool) paneCutoverFixture {
	t.Helper()
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	tool, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not available")
	}
	server := tmuxtest.Start(t)
	if err := os.Symlink(tool, filepath.Join(env["PATH"], "tmux")); err != nil {
		t.Fatal(err)
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	for _, key := range []string{"TMUX", "TMUX_PANE"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMT_GO_HOME", filepath.Join(world, "isolated"))
	t.Chdir(world)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	coordinates := strings.Fields(server.Run("display-message", "-p", "-t", pane, "#{pid} #{start_time} #{pane_pid}"))
	if len(coordinates) != 3 {
		t.Fatalf("invalid private tmux coordinates: %q", coordinates)
	}
	pid, err := strconv.Atoi(coordinates[2])
	if err != nil || pid < 1 {
		t.Fatalf("invalid private pane PID: %q (%v)", coordinates[2], err)
	}
	serverPID, err := strconv.ParseUint(coordinates[0], 10, 31)
	if err != nil || serverPID == 0 {
		t.Fatalf("invalid private server PID: %q (%v)", coordinates[0], err)
	}
	start, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), pid)
	if err != nil || !start.Incarnation.Valid() {
		t.Fatalf("private pane incarnation: %+v (%v)", start, err)
	}
	binding := core.Binding{ID: cutoverBinding, IdentityID: cutoverOwner, PaneID: pane, PanePID: uint64(pid),
		PaneIncarnation: &start.Incarnation.Start,
		Server:          core.ServerEvidence{Host: "tmux", ID: cutoverServerID, Socket: server.Socket, PID: serverPID, StartTime: coordinates[1]}}
	marker := fmt.Sprintf(`{"version":1,"globalIdentity":{"name":"Worker One","canonicalName":"worker one","identityId":%q,"bindingId":%q,"serverId":%q,"panePid":%d}}`,
		cutoverOwner, cutoverBinding, cutoverServerID, pid)
	server.Run("set-option", "-s", "@tmux-team.server-id", cutoverServerID)
	server.Run("set-option", "-p", "-t", pane, "@tmux-team.agent", marker)
	root, failure := adapterRoot()
	if failure != nil {
		t.Fatal(failure)
	}
	if withDatabase {
		storagetest.Seed(t, root.Dir)
		seedPaneCutoverBinding(t, root, binding)
	}
	return paneCutoverFixture{server: server, binding: binding, root: root, home: env["HOME"], bin: env["PATH"], legacyMarker: marker}
}

func seedPaneCutoverBinding(t *testing.T, root home.Root, binding core.Binding) {
	t.Helper()
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reservation := core.BindingReservation{Target: binding, Publisher: core.ProcessIncarnation{
		PID: binding.PanePID, StartIdentity: *binding.PaneIncarnation},
		CreatedAtMs: 2000, ExpiresAtMs: 3000}
	err = store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: cutoverOwner, Name: "Worker One", CanonicalName: "worker one", Lifetime: core.LifetimeSaved}, 1000); err != nil {
			return err
		}
		if err := tx.Identities().Insert(core.Identity{ID: cutoverOther, Name: "Other", CanonicalName: "other", Lifetime: core.LifetimeSaved}, 1000); err != nil {
			return err
		}
		ok, err := tx.Bindings().Reserve(reservation, nil)
		if err != nil || !ok {
			return fmt.Errorf("reserve fixture binding: %t (%v)", ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		bound, err := tx.Bindings().Activate(reservation, nil, 2100)
		if bound == nil || err != nil {
			return fmt.Errorf("activate fixture binding: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func (f paneCutoverFixture) execSQL(t *testing.T, query string, args ...any) {
	t.Helper()
	dsn := url.URL{Scheme: "file", Path: f.root.Database, RawQuery: "mode=rw&_pragma=busy_timeout(500)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func selectPrivatePaneCutoverSocket(t *testing.T, server *tmuxtest.Server) string {
	t.Helper()
	path := server.Socket
	for _, host := range []string{tmuxtest.HostDefaultSocket(), filepath.Join("/private/tmp", fmt.Sprintf("tmux-%d", os.Getuid()), "default")} {
		resolved, err := filepath.EvalSymlinks(host)
		if path == host || err == nil && path == resolved {
			t.Fatalf("refusing host tmux socket %q", path)
		}
	}
	host, err := invoke.IsTmuxTestHostSocket(os.Getenv(invoke.TmuxGuardEnv), path)
	if err != nil || host {
		t.Fatalf("refusing unproved private tmux socket %q (%v)", path, err)
	}
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	claim := path + "," + pid + ",0"
	t.Setenv("TMUX", claim)
	return claim
}

func (f paneCutoverFixture) optionBytes() [2]string {
	return [2]string{f.server.Run("show-options", "-s"), f.server.Run("show-options", "-p", "-t", f.binding.PaneID)}
}

func (f paneCutoverFixture) expectConverted(t *testing.T) {
	t.Helper()
	if current := f.server.Run("show-options", "-p", "-qv", "-t", f.binding.PaneID, "@tmt.agent"); current != f.legacyMarker+"\n" {
		t.Fatalf("current marker = %q", current)
	}
	if retired := f.server.Run("show-options", "-p", "-qv", "-t", f.binding.PaneID, "@tmux-team.agent"); retired != "" {
		t.Fatalf("retired marker = %q", retired)
	}
}

// Native's side is recorded (nativegolden): the peer compiles tmt-cli's
// native_upgrade_command/rename.rs. A recording run also proves native's
// effects on the private server and database; a replay checks native's hints.
func TestUpgradePaneCutoverMatchesNative(t *testing.T) {
	oracle := nativegolden.Peer(t, "TMT_GO_PANE_CUTOVER_ORACLE")
	for _, scenario := range []string{"exact", "absent database", "future schema", "no selected socket", "other socket", "identity reservation", "endpoint reservation", "changed identity"} {
		t.Run(scenario, func(t *testing.T) {
			t.Run("Go", func(t *testing.T) { exerciseUpgradePaneCutover(t, scenario, false, "") })
			t.Run("native", func(t *testing.T) {
				if !flavor.NativeCompatible {
					t.Skip("native's recorded side is the nativecompat build's")
				}
				exerciseUpgradePaneCutover(t, scenario, true, oracle)
			})
		})
	}
}

func exerciseUpgradePaneCutover(t *testing.T, scenario string, native bool, oracle string) {
	t.Helper()
	f := newPaneCutoverFixture(t, scenario != "absent database")
	selected, want := f.server, ""
	switch scenario {
	case "exact":
		want = "Pane option cutover: 1 converted, 0 left unchanged\n"
	case "future schema":
		f.execSQL(t, "INSERT INTO _migrations(version,name,applied_at) VALUES (?, 'fixture_only', '2026-01-01T00:00:00.000Z')", storage.SchemaVersion+1)
	case "no selected socket":
		selected = nil
		want = "No verified selected tmux server for option cutover; rebind affected panes with tmt this <name>\n"
	case "other socket":
		selected = tmuxtest.Start(t)
	case "identity reservation", "endpoint reservation":
		b := f.binding
		owner, targetPane := cutoverOther, b.PaneID
		if scenario == "identity reservation" {
			owner, targetPane = cutoverOwner, "%999"
		}
		f.execSQL(t, `INSERT INTO binding_reservations(target_binding_id,identity_id,transport,server_id,socket_path,server_pid,
			server_start_time,pane_id,pane_pid,pane_incarnation,publisher_pid,publisher_start,created_at_ms,expires_at_ms)
			VALUES (?,?,'tmux',?,?,?,?,?,?,?,?,?,2000,3000)`,
			cutoverReserved, owner, b.Server.ID, b.Server.Socket, b.Server.PID, b.Server.StartTime,
			targetPane, b.PanePID, b.PaneIncarnation, b.PanePID, *b.PaneIncarnation)
		want = cutoverLeftUnchanged(f.binding.PaneID)
	case "changed identity":
		f.execSQL(t, "UPDATE identities SET name='New Name',canonical_name='new name' WHERE id=?", cutoverOwner)
		want = "Pane option cutover left " + f.binding.PaneID + " unchanged; run tmt this 'New Name' in that pane\n"
	}
	claim := ""
	if selected != nil {
		claim = selectPrivatePaneCutoverSocket(t, selected)
	}
	beforeOptions := f.optionBytes()
	beforeDB, dbErr := os.ReadFile(f.root.Database)
	if dbErr != nil && !os.IsNotExist(dbErr) {
		t.Fatal(dbErr)
	}
	var got string
	if native {
		got = string(nativegolden.Bytes(t, "hints", []string{f.binding.PaneID, "<pane>"}, func() []byte {
			return runNativePaneCutover(t, f, selected, claim, oracle)
		}))
	} else {
		app := application{tmux: newTmuxClient, caller: callerSelector{lookup: invoke.LookupEnv}}
		for _, hint := range app.upgradePaneRenameHints(t.Context()) {
			got += hint + "\n"
		}
	}
	if got != want {
		t.Fatalf("cutover hints = %q, want %q", got, want)
	}
	if native && !nativegolden.Recording() {
		return // Nothing ran: the recording run proved native's effects.
	}
	if scenario == "exact" {
		f.expectConverted(t)
	} else if f.optionBytes() != beforeOptions {
		t.Fatal("non-conversion changed tmux options")
	}
	afterDB, err := os.ReadFile(f.root.Database)
	if os.IsNotExist(dbErr) && !os.IsNotExist(err) || dbErr == nil && (err != nil || !bytes.Equal(beforeDB, afterDB)) {
		t.Fatalf("cutover changed or provisioned the database: before %v, after %v", dbErr, err)
	}
}

func runNativePaneCutover(t *testing.T, f paneCutoverFixture, selected *tmuxtest.Server, claim, oracle string) []byte {
	t.Helper()
	env := append(tmuxtest.GuardEnv(), "HOME="+f.home, "XDG_CONFIG_HOME="+os.Getenv("XDG_CONFIG_HOME"),
		"TMT_HOME="+f.root.Dir, "TMT_GO_HOME="+os.Getenv("TMT_GO_HOME"), "PATH="+f.bin, "LC_ALL=C")
	if selected != nil {
		env = append(env, "TMUX="+claim, "TMPDIR="+filepath.Dir(selected.Socket))
	}
	result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
		Path: oracle, Dir: f.home, Env: env, Timeout: 8 * time.Second, MaxOut: 16 << 10,
	})
	if err != nil || result.ExitCode != 0 || result.Truncated || len(result.Stderr) != 0 {
		t.Fatalf("native cutover = %d %q / %q (%v)", result.ExitCode, result.Stdout, result.Stderr, err)
	}
	return result.Stdout
}

func cutoverLeftUnchanged(pane string) string {
	return "Pane option cutover left " + pane + " unchanged; run tmt this 'Worker One' in that pane\n"
}

func TestCompletedUpgradePublishesPaneCutoverHints(t *testing.T) {
	// The rows below run in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees them. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	executable := buildExtensionPlanCore(t)
	f := newPaneCutoverFixture(t, true)
	selectPrivatePaneCutoverSocket(t, f.server)
	prefix := filepath.Join(filepath.Dir(f.home), "managed")
	launcher := writeExtensionPlanRelease(t, prefix, "cli", "tmt", "", executable)
	if _, err := install.InspectNativeInstallation(launcher); err != nil {
		t.Fatal(err)
	}
	app := application{
		tmux: newTmuxClient, caller: callerSelector{lookup: invoke.LookupEnv}, hookFlusherExecutable: launcher,
		upgradeSource: fixtureCoreUpgradeSource{
			metadata: func() (release.NativeUpgradeMetadata, error) {
				return release.NativeUpgradeMetadata{Version: "1.2.3-alpha.3", Channel: release.NativeAlpha}, nil
			},
			acquire: func() (release.NativeCandidate, error) {
				t.Fatal("an unchanged upgrade must not acquire a release")
				return release.NativeCandidate{}, nil
			},
		},
		extensionLatest: func(context.Context, string, release.NativeChannel) (string, error) {
			return "", errors.New("private release unavailable")
		},
		upgradeRunner: extensionTestRunner(clitest.RunSpec),
	}
	var stdout, stderr bytes.Buffer
	status := app.run(t.Context(), []string{"upgrade", "--json"}, &stdout, &stderr)
	var report struct{ PaneRenameHints []string }
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || status != 0 || stderr.Len() != 0 ||
		len(report.PaneRenameHints) != 1 || report.PaneRenameHints[0] != "Pane option cutover: 1 converted, 0 left unchanged" {
		t.Fatalf("upgrade status %d, stdout %s, stderr %s (%v)", status, &stdout, &stderr, err)
	}
	f.expectConverted(t)
}

func TestUpgradePaneCutoverRechecksBindingAfterTmux(t *testing.T) {
	for _, when := range []string{"before CAS", "after CAS"} {
		t.Run(when, func(t *testing.T) {
			f := newPaneCutoverFixture(t, true)
			selectPrivatePaneCutoverSocket(t, f.server)
			client, err := newTmuxClient()
			if err != nil {
				t.Fatal(err)
			}
			runner := client.Process
			shifted := false
			client.Process = extensionTestRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				result, err := runner.Run(ctx, spec)
				if err == nil && !shifted && ((when == "before CAS" && strings.HasSuffix(strings.Join(spec.Args, " "), "@tmux-team.border")) ||
					(when == "after CAS" && len(spec.Args) > 3 && spec.Args[3] == "if-shell")) {
					f.execSQL(t, "UPDATE identities SET updated_at='2026-01-01T00:00:00.000Z' WHERE id=?", cutoverOwner)
					shifted = true
				}
				return result, err
			})
			app := application{tmux: func() (tmux.Client, error) { return client, nil }, caller: callerSelector{lookup: invoke.LookupEnv}}
			before := f.optionBytes()
			hints := app.upgradePaneRenameHints(t.Context())
			if !shifted || len(hints) != 1 || hints[0]+"\n" != cutoverLeftUnchanged(f.binding.PaneID) {
				t.Fatalf("drift %s: shifted=%t hints=%q", when, shifted, hints)
			}
			if when == "after CAS" {
				f.expectConverted(t)
			} else if f.optionBytes() != before {
				t.Fatal("pre-CAS drift changed tmux options")
			}
		})
	}
}
