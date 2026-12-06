//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestPrivateAgyUnboundRememberedStartupMatchesNative(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	for _, binary := range []struct{ name, native string }{{"Go", ""}, {"Rust", native}} {
		t.Run(binary.name, func(t *testing.T) {
			if binary.name == "Rust" && (!flavor.NativeCompatible || binary.native == "") {
				t.Skip("nativecompat and configured native oracle required")
			}
			testPrivateAgyRebind(t, binary.native)
		})
	}
}

func testPrivateAgyRebind(t *testing.T, native string) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	world := t.TempDir()
	fake, launcher := filepath.Join(world, "agy"), filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	executable, prefix := launcher, ""
	if native != "" {
		executable, prefix = native, "native-"
	}
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	server := tmuxtest.Start(t)
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath,
		"TMT_EXECUTABLE="+launcher, "TMT_GO_AGY_DIGEST_FIXTURE="+world, "TMT_GO_AGY_NATIVE_ORACLE="+native)
	pane, err := host.Launch(ctx, ports.LaunchSpec{
		Server: server.Socket, Session: "t", Window: "agy-rebind", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh",
			Args: []string{"-c", `/bin/stty -echo && "$1"; printf '\nfixture-agy-exit=%s\n' "$?"; IFS= read -r keep`, "fixture", fake},
			Env:  clitest.RequireEnvironment(t, env)},
	})
	if err != nil {
		t.Fatal(err)
	}
	send := func(stage string) {
		t.Helper()
		server.Run("send-keys", "-t", pane.PaneID, "-l", stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	read := func(stage string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			raw, err := os.ReadFile(filepath.Join(world, stage))
			if os.IsNotExist(err) {
				return false, nil
			}
			data = raw
			return err == nil, err
		})
		return string(data)
	}
	stage := func(stage string) string {
		t.Helper()
		name := prefix + "bind-" + stage
		send(name)
		return read(name)
	}
	principal, err := strconv.ParseUint(read("provider-ready"), 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	if got := stage("unregistered"); got != "{}" {
		t.Fatalf("unregistered callback = %q", got)
	}
	if marker := server.Run("display-message", "-p", "-t", pane.PaneID, "#{"+tmux.ServerIDOption+"}"); strings.TrimSpace(marker) != "" {
		t.Fatalf("unregistered callback provisioned server metadata: %q", marker)
	}
	if _, err := host.EnsureServerID(ctx, pane.Server); err != nil {
		t.Fatal(err)
	}
	probe, err := host.ProbeBinding(ctx, pane)
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 || probe.Panes[0].Incarnation == nil {
		t.Fatalf("private target probe = %+v, %v", probe, err)
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	execSQL := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exactCount := func(query string, want int) {
		t.Helper()
		var got int
		if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %d, want %d: %v", query, got, want, err)
		}
	}
	owner := core.Identity{ID: "44444444-4444-4444-8444-444444444444", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	other := core.Identity{ID: "55555555-5555-4555-8555-555555555555", Name: "Other", CanonicalName: "other", Lifetime: core.LifetimeTemporary}
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(owner, hookNowMs()); err != nil {
			return err
		}
		return tx.Identities().Insert(other, hookNowMs())
	}); err != nil {
		t.Fatal(err)
	}
	const session = "agy-fixture-session"
	hintText := unboundContextHint + "\n"
	hintJSON, err := json.Marshal(map[string]any{"injectSteps": []any{map[string]any{"systemMessage": map[string]string{"systemMessage": hintText}}}})
	if err != nil {
		t.Fatal(err)
	}
	expectHint := func(name string) {
		t.Helper()
		if got := stage(name); got != string(hintJSON) {
			t.Fatalf("%s hint = %q, want %q", name, got, hintJSON)
		}
	}
	metadata := func() string {
		return strings.TrimSuffix(server.Run("display-message", "-p", "-t", pane.PaneID, "#{"+tmux.AgentOption+"}"), "\n")
	}
	expectHint("missing")
	if got := stage("prompt"); got != "{}" {
		t.Fatalf("unbound PreInvocation = %q", got)
	}
	execSQL(`INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
		VALUES (?,'agy','default',?)`, owner.ID, session)
	expectHint("retained")
	execSQL(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?,'agy','agy','default',?)`, other.ID, session)
	expectHint("temporary")
	execSQL("UPDATE identities SET lifetime='saved',retired_at_ms=2000 WHERE id=?", other.ID)
	expectHint("retired")
	execSQL(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,
		channel,stale_at_ms,resume_pending_at_ms,driver_state_version,driver_state)
		VALUES (?,'agy','agy','default',?,1,100,200,5,?)`, owner.ID, session,
		`{"model":"gemini-saved","observed":{"model":"gemini-old","observedAtMs":10}}`)
	execSQL("UPDATE identities SET retired_at_ms=NULL WHERE id=?", other.ID)
	expectHint("duplicate")
	execSQL("UPDATE identities SET retired_at_ms=2000 WHERE id=?", other.ID)
	exactCount("SELECT count(*) FROM bindings", 0)
	if metadata() != "" {
		t.Fatal("lookup misses published a binding marker")
	}
	const legacy = `{"version":1,"globalIdentity":{"name":"Legacy","canonicalName":"legacy"},"breadcrumb":"keep"}`
	server.Run("set-option", "-p", "-t", pane.PaneID, tmux.AgentOption, legacy)
	expectHint("legacy")
	if got := metadata(); got != legacy {
		t.Fatalf("legacy marker changed: %q", got)
	}
	foreign := fmt.Sprintf(`{"version":1,"globalIdentity":{"name":"Other","canonicalName":"other","identityId":%q,"bindingId":"66666666-6666-4666-8666-666666666666","serverId":%q,"panePid":%d}}`,
		other.ID, probe.Server.ID, probe.Panes[0].PID)
	server.Run("set-option", "-p", "-t", pane.PaneID, tmux.AgentOption, foreign)
	if got := stage("marked"); got != "{}" || metadata() != foreign {
		t.Fatalf("marked orphan callback = %q, metadata = %q", got, metadata())
	}
	server.Run("set-option", "-p", "-u", "-t", pane.PaneID, tmux.AgentOption)
	forged, err := clitest.RunSpec(ctx, ports.ProcessSpec{
		Path: executable, Args: []string{"__hook", "agy"}, Dir: world,
		Env:   append(env, fmt.Sprintf("TMUX=%s,%d,0", server.Socket, probe.Server.PID), "TMUX_PANE="+pane.PaneID),
		Stdin: []byte(`{"conversationId":"agy-fixture-session","hookEventName":"SessionStart"}`), Timeout: 3 * time.Second, MaxOut: 4096,
	})
	if err != nil || forged.ExitCode != 0 || string(forged.Stdout) != "{}" || metadata() != "" {
		t.Fatalf("forged callback = %s, %v", forged.Stdout, err)
	}

	if native == "" {
		// Force the selection to change after reserve, before activation.
		// The real private publication is compensated through the same binder.
		var candidate *core.ResumeSnapshot
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			candidate, err = tx.Bindings().ReadRememberedStart(core.DriverAgy, session)
			return err
		}); err != nil || candidate == nil {
			t.Fatalf("candidate = %+v, %v", candidate, err)
		}
		binder := newBindingCLI(store, nil)
		paneProcess := probe.Panes[0]
		claim := callerClaim{pane: pane, serverPID: probe.Server.PID, server: probe.Server,
			process: core.ProcessIncarnation{PID: paneProcess.PID, StartIdentity: *paneProcess.Incarnation}}
		selection := bindingSelection{id: owner.ID, rememberedStart: candidate}
		drift := func() {
			execSQL("UPDATE identity_session_preferences SET provider_session_id='drift' WHERE identity_id=?", owner.ID)
		}
		drift()
		if _, failure := binder.bind(ctx, pane, claim, selection); failure == nil || metadata() != "" {
			t.Fatalf("drifted reservation = %+v, marker = %q", failure, metadata())
		}
		exactCount("SELECT count(*) FROM binding_reservations", 0)
		execSQL("UPDATE identity_session_preferences SET provider_session_id=? WHERE identity_id=?", session, owner.ID)
		binder.host = publishMarkedHost{Client: host, beforePublish: drift}
		if _, failure := binder.bind(ctx, pane, claim, selection); failure == nil || metadata() != "" {
			t.Fatalf("drifted activation = %+v, marker = %q", failure, metadata())
		}
		exactCount("SELECT count(*) FROM bindings", 0)
		exactCount("SELECT count(*) FROM binding_reservations", 0)
		execSQL("UPDATE identity_session_preferences SET provider_session_id=? WHERE identity_id=?", session, owner.ID)
	}

	oldPaneID := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "/bin/cat"))
	oldPane := ports.PaneRef{Server: server.Socket, PaneID: oldPaneID}
	oldProbe, err := host.ProbeBinding(ctx, oldPane)
	if err != nil || len(oldProbe.Panes) != 1 || oldProbe.Panes[0].Incarnation == nil {
		t.Fatalf("prior pane probe = %+v, %v", oldProbe, err)
	}
	old := core.Binding{ID: "77777777-7777-4777-8777-777777777777", IdentityID: owner.ID,
		Server: oldProbe.Server, PaneID: oldPaneID, PanePID: oldProbe.Panes[0].PID, PaneIncarnation: oldProbe.Panes[0].Incarnation}
	execSQL(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
		pane_pid,pane_incarnation,bound_at,last_verified_at) VALUES (?,?,'tmux',?,?,?,?,?,?,?,'2100','2100')`,
		old.ID, owner.ID, old.PaneID, old.Server.ID, old.Server.Socket, old.Server.PID, old.Server.StartTime, old.PanePID, *old.PaneIncarnation)
	if ok, err := host.PublishBinding(ctx, old, owner); err != nil || !ok {
		t.Fatalf("prior private marker = %t, %v", ok, err)
	}
	expectHint("active")
	exactCount("SELECT count(*) FROM bindings WHERE last_verified_at <> '2100' AND id='77777777-7777-4777-8777-777777777777'", 1)
	exactCount("SELECT count(*) FROM bindings WHERE id='77777777-7777-4777-8777-777777777777'", 1)
	if got := metadata(); got != "" {
		t.Fatalf("active owner displaced onto new pane: %q", got)
	}
	if fresh, err := host.ProbeBinding(ctx, oldPane); err != nil {
		t.Fatal(err)
	} else if state, _ := core.EvaluateBinding(owner, &old, fresh); state != core.BindingActive {
		t.Fatal("active prior attachment lost its marker")
	}
	if native == "" {
		var candidate *core.ResumeSnapshot
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			candidate, err = tx.Bindings().ReadRememberedStart(core.DriverAgy, session)
			return err
		}); err != nil || candidate == nil || candidate.PriorBinding == nil {
			t.Fatalf("prior candidate = %+v: %v", candidate, err)
		}
		// The original pane is proved lost, but its saved row changed
		// after the remembered-session selection.
		execSQL("UPDATE bindings SET pane_incarnation='replacement-start',last_verified_at='2101' WHERE id=?", old.ID)
		binder := newBindingCLI(store, nil)
		if _, err := binder.reconcilePriorBinding(ctx, bindingSelection{id: owner.ID, rememberedStart: candidate}, candidate, core.EndpointProbe{State: core.EndpointProbeDead}); err == nil {
			t.Fatal("stale observation detached a changed binding")
		}
		exactCount("SELECT count(*) FROM bindings WHERE pane_incarnation='replacement-start' AND last_verified_at='2101'", 1)
		execSQL("UPDATE bindings SET pane_incarnation=? WHERE id=?", *old.PaneIncarnation, old.ID)
	}
	server.Run("kill-pane", "-t", oldPaneID)
	waitForPrivateFake(t, ctx, func() (bool, error) {
		observation, err := host.ProbeBindings(ctx, old.Server, []string{old.PaneID})
		return observation.State == core.EndpointProbeLive && len(observation.Panes) == 0, err
	})
	execSQL(`INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
		VALUES (?,'codex','embedded','retained-codex')`, owner.ID)
	if got := stage("admitted"); !strings.Contains(got, string(owner.ID)) || strings.Contains(got, "pane has no identity") {
		t.Fatalf("rebound context = %q", got)
	}
	var actualID core.BindingID
	var actualPane, runtimeStart, model string
	var actualPID uint64
	var channel bool
	var stale, pending *uint64
	var version uint16
	if err := db.QueryRowContext(ctx, `SELECT b.id,b.pane_id,b.runtime_pid,b.runtime_start_identity,p.channel,
		p.stale_at_ms,p.resume_pending_at_ms,p.driver_state_version,p.driver_state
		FROM bindings b JOIN identity_session_preferences p ON p.identity_id=b.identity_id
		WHERE b.identity_id=? AND b.runtime_state='running' AND b.last_transition='started'
		  AND b.observed_provider_session_id=? AND p.provider_session_id=?`, owner.ID, session, session).
		Scan(&actualID, &actualPane, &actualPID, &runtimeStart, &channel, &stale, &pending, &version, &model); err != nil ||
		actualID == old.ID || actualPane != pane.PaneID || actualPID != principal || runtimeStart == "" ||
		!channel || stale != nil || pending != nil || version != 1 || model != `{"model":"gemini-saved"}` {
		t.Fatalf("rebound %s %s %d %s / %t %v %v v%d %s: %v", actualID, actualPane, actualPID, runtimeStart, channel, stale, pending, version, model, err)
	}
	if !strings.Contains(metadata(), string(actualID)) {
		t.Fatalf("published marker does not name exact rebound binding: %q", metadata())
	}
	exactCount("SELECT count(*) FROM identity_resume_records WHERE harness='codex' AND provider_session_id='retained-codex'", 1)
	exactCount("SELECT count(*) FROM bindings", 1)
	send("quit")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		return strings.Contains(server.Run("capture-pane", "-p", "-t", pane.PaneID), "fixture-agy-exit=0\n"), nil
	})
}

func TestAgyExternalRememberedRebindCompensation(t *testing.T) {
	for _, scenario := range []struct {
		name                                        string
		publishErr, probeErr                        error
		drift, replacement, ownMarker, clearRefusal bool
		probes, clears, reservations                int
	}{
		{name: "known refusal"},
		{name: "unknown publication absent", publishErr: errors.New("publication outcome unknown"), probes: 1},
		{name: "unknown publication unproved", publishErr: errors.New("publication outcome unknown"), probeErr: errors.New("pane unavailable"), probes: 1, reservations: 1},
		{name: "driver cleanup unconfirmed", publishErr: process.ErrChildCleanupUnconfirmed, reservations: 1},
		{name: "unknown publication replaced", publishErr: errors.New("publication outcome unknown"), replacement: true, probes: 1},
		{name: "activation drift clears only its marker", drift: true, ownMarker: true, probes: 2, clears: 1},
		{name: "unproved clear retains reservation", publishErr: errors.New("publication outcome unknown"), ownMarker: true, clearRefusal: true, probes: 1, clears: 1, reservations: 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := t.Context()
			root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
			store, err := storage.Open(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			identity := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Member", CanonicalName: "member", Lifetime: core.LifetimeSaved}
			if err := store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(identity, hookNowMs()) }); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			execute := func(query string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			execute(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
				VALUES (?,'agy','agy','default','exact-session')`, identity.ID)
			var candidate *core.ResumeSnapshot
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				candidate, err = tx.Bindings().ReadRememberedStart(core.DriverAgy, "exact-session")
				return err
			}); err != nil || candidate == nil {
				t.Fatalf("candidate = %+v: %v", candidate, err)
			}
			server := core.ServerEvidence{Host: "fake", ID: "22222222-2222-4222-8222-222222222222", Socket: filepath.Join(root.Dir, "fake.sock"), PID: 22, StartTime: "server-start"}
			claim := callerClaim{pane: ports.PaneRef{Server: server.Socket, PaneID: "fake-1"}, server: server,
				process: core.ProcessIncarnation{PID: 23, StartIdentity: "pane-start"}}
			const replacementID = core.BindingID("33333333-3333-4333-8333-333333333333")
			var marker *core.BindingMarker
			var probes, clears, publishes int
			endpoint := bindingPublication{
				publish: func(_ context.Context, binding core.Binding, identity core.Identity) (bool, error) {
					publishes++
					if scenario.ownMarker || scenario.replacement {
						current := binding.Marker(identity)
						marker = &current
						if scenario.replacement {
							marker.BindingID = replacementID
						}
					}
					if scenario.drift {
						execute("UPDATE identity_session_preferences SET provider_session_id='new-selection'")
					}
					return scenario.drift, scenario.publishErr
				},
				probe: func(context.Context, core.Binding) (core.EndpointProbe, error) {
					probes++
					return core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{
						{ID: claim.pane.PaneID, PID: claim.process.PID, Incarnation: &claim.process.StartIdentity, Marker: marker},
					}}, scenario.probeErr
				},
				clear: func(_ context.Context, binding core.Binding, identity core.Identity) (bool, error) {
					clears++
					if marker == nil || *marker != binding.Marker(identity) {
						t.Fatalf("clear was not scoped to the exact marker: %+v", marker)
					}
					if scenario.clearRefusal {
						return false, nil
					}
					marker = nil
					return true, nil
				},
			}
			binder := newBindingCLI(store, nil)
			if probe := binder.bindRememberedPane(ctx, root, claim, candidate, endpoint); probe != nil {
				t.Fatalf("failed publication activated: %+v", probe)
			}
			var bindings, reservations int
			var remembered string
			if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM bindings),
				(SELECT count(*) FROM binding_reservations),provider_session_id FROM identity_session_preferences`).
				Scan(&bindings, &reservations, &remembered); err != nil {
				t.Fatal(err)
			}
			wantSession := "exact-session"
			if scenario.drift {
				wantSession = "new-selection"
			}
			if bindings != 0 || reservations != scenario.reservations || remembered != wantSession ||
				probes != scenario.probes || clears != scenario.clears || publishes != 1 {
				t.Fatalf("bindings=%d reservations=%d remembered=%q publication=%d/%d/%d", bindings, reservations, remembered, publishes, probes, clears)
			}
			if scenario.replacement && (marker == nil || marker.BindingID != replacementID) {
				t.Fatalf("replacement marker changed: %+v", marker)
			}
		})
	}
}
