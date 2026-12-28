package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

type callerBindingRepo struct {
	ports.BindingRepo
	row core.Binding
	// writes records the reconcile writes (native pane_presence) when set.
	writes *[]string
}

func (r callerBindingRepo) Touch(binding core.Binding, _ uint64) (bool, error) {
	return r.record("touch", binding)
}

func (r callerBindingRepo) Detach(binding core.Binding, _ uint64) (bool, error) {
	return r.record("detach", binding)
}

func (r callerBindingRepo) record(action string, binding core.Binding) (bool, error) {
	if r.writes == nil || binding != r.row {
		return false, nil
	}
	*r.writes = append(*r.writes, action)
	return true, nil
}

func (r callerBindingRepo) FindByEndpoint(key core.EndpointKey) (*core.Binding, error) {
	if key == r.row.EndpointKey() {
		return &r.row, nil
	}
	return nil, nil
}

func (r callerBindingRepo) ListByPane(host, paneID string) ([]core.Binding, error) {
	if r.row.Server.Host == host && r.row.PaneID == paneID {
		return []core.Binding{r.row}, nil
	}
	return nil, nil
}

func (r callerBindingRepo) FindByIdentity(id core.IdentityID) (*core.Binding, error) {
	if id == r.row.IdentityID {
		return &r.row, nil
	}
	return nil, nil
}

type callerTestStore struct {
	ports.Store
	tx callerTestTx
}

func (callerTestStore) MemberQuestion(context.Context, core.IdentityID) (ports.MemberInput, error) {
	return ports.MemberInput{}, nil
}

func (s callerTestStore) Read(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(s.tx)
}

func (s callerTestStore) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(s.tx)
}

type callerTestTx struct {
	identityTxFake
	bindings callerBindingRepo
}

func (tx callerTestTx) Bindings() ports.BindingRepo { return tx.bindings }

func TestCallerSelectionWithPrivateTmuxEvidence(t *testing.T) {
	server := tmuxtest.Start(t)
	t.Setenv(flavor.EnvHome, t.TempDir())
	ctx := context.Background()
	caller := systemApplication().caller
	pane := ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))}
	nativeOption := otherFlavorTMUXOption("agent")
	const nativeMarker = `{"version":1,"native":"preset sentinel"}`
	server.Run("set-option", "-p", "-t", pane.PaneID, nativeOption, nativeMarker)
	client, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	serverID, err := client.EnsureServerID(ctx, pane.Server)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := caller.probe(ctx, pane)
	if err != nil || observed.State != core.EndpointProbeLive || len(observed.Panes) != 1 || observed.Panes[0].Incarnation == nil {
		t.Fatalf("private binding probe = %+v, error = %v", observed, err)
	}

	records, identity, other := requestIdentitiesFixture()
	delete(records.records.byID, other.ID)
	paneEvidence := observed.Panes[0]
	binding := core.Binding{
		ID: "fixture-binding", IdentityID: identity.ID, PaneID: pane.PaneID,
		PanePID: paneEvidence.PID, PaneIncarnation: paneEvidence.Incarnation, Server: observed.Server,
	}
	setMarker := func(bindingID core.BindingID) {
		t.Helper()
		marker := fmt.Sprintf(`{"version":1,"globalIdentity":{"name":%q,"canonicalName":%q,"identityId":%q,"bindingId":%q,"serverId":%q,"panePid":%d}}`,
			identity.Name, identity.CanonicalName, identity.ID, bindingID, serverID, binding.PanePID)
		server.Run("set-option", "-p", "-t", pane.PaneID, tmux.AgentOption, marker)
	}
	if published, err := client.PublishBinding(ctx, binding, *identity); err != nil || !published {
		t.Fatalf("publish binding = %t, error = %v", published, err)
	}
	if native := server.Run("show-options", "-p", "-v", "-t", pane.PaneID, nativeOption); native != nativeMarker+"\n" {
		t.Fatalf("native pane marker changed: %q", native)
	}

	env := map[string]string{
		"TMUX": server.Socket + "," + strconv.FormatUint(observed.Server.PID, 10) + ",0", "TMUX_PANE": pane.PaneID,
	}
	caller.lookup = func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	var writes []string
	app := application{
		store: callerTestStore{tx: callerTestTx{
			identityTxFake: identityTxFake{records: records.records}, bindings: callerBindingRepo{row: binding, writes: &writes},
		}},
		caller: caller,
	}
	implicit := invocation{}
	verify := func(inv invocation, want *core.Identity, code string) {
		t.Helper()
		selected, failure := app.caller.selectIdentity(ctx, inv)
		var got *core.Identity
		if failure == nil {
			got, _, failure = app.requestIdentities(ctx, selected, nil)
		}
		if got != want || failureCode(failure) != code {
			t.Fatalf("selected %+v with %v, want %+v and %s", got, failure, want, code)
		}
	}
	verify(implicit, identity, "")
	app.requests = incomingFake{inbox: func(query core.InboxQuery) (core.InboxPage, error) {
		if query.Recipient != identity.ID {
			t.Fatalf("inbox received identity %q, want %q", query.Recipient, identity.ID)
		}
		return core.InboxPage{}, nil
	}}
	assertResponse(t, app, []string{"inbox", "--json"}, 0, map[string]any{
		"identity": map[string]any{"id": string(identity.ID), "name": "Worker", "canonicalName": "worker", "lifetime": "saved"},
		"items":    []any{},
		"more":     false, "announcements": []any{}, "moreAnnouncements": false,
	})

	// Native pane_presence touched the verified binding before each use.
	if len(writes) == 0 || slices.ContainsFunc(writes, func(w string) bool { return w != "touch" }) {
		t.Fatalf("verified caller reconcile writes = %v", writes)
	}
	touched := len(writes)
	setMarker("unrelated-binding")
	verify(implicit, nil, "IDENTITY_REQUIRED")
	// ...and keeps the marker-mismatched one untouched as the command refuses (#8844).
	if len(writes) != touched {
		t.Fatalf("mismatched caller reconcile writes = %v", writes)
	}

	env["TMUX"] = server.Socket + "," + strconv.FormatUint(observed.Server.PID+1, 10) + ",0"
	verify(implicit, nil, "PANE_NOT_FOUND")
	delete(env, "TMUX")
	delete(env, "TMUX_PANE")
	verify(implicit, nil, "IDENTITY_REQUIRED")

	app.caller.probe = func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
		t.Fatal("explicit identity probed caller host")
		return core.EndpointProbe{}, nil
	}
	verify(invocation{options: map[string]string{"identity": "worker"}}, identity, "")
}

func TestCallerAncestryCompletesOnlyMissingEvidence(t *testing.T) {
	socket, pane := "/private/tmp/caller-test.sock", "%12"
	ref := ports.PaneRef{Server: socket, PaneID: pane}
	server := core.ServerEvidence{Host: "tmux", Socket: socket, PID: 23, StartTime: "server-start"}
	process := core.ProcessIncarnation{PID: 24, StartIdentity: "pane-start"}
	for _, tc := range []struct {
		name, tmux, pane     string
		wantSocket, wantPane string
		wantPID              uint64
		discovered           bool
		failure              string
	}{
		{name: "complete claim", tmux: socket + ",23,0", pane: pane},
		{name: "missing pane", tmux: socket + ",23,0", wantSocket: socket, wantPID: 23, discovered: true},
		{name: "missing tmux", pane: pane, wantPane: pane, discovered: true},
		{name: "both missing", discovered: true},
		{name: "malformed tmux", tmux: "bad", failure: "PANE_NOT_FOUND"},
		{name: "aliased pane", pane: "session:0.1", failure: "PANE_NOT_FOUND"},
		{name: "wrong partial server", tmux: socket + ",29,0", wantSocket: socket, wantPID: 29, discovered: true, failure: "PANE_NOT_FOUND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(key string) (string, bool) {
				value, found := map[string]string{"TMUX": tc.tmux, "TMUX_PANE": tc.pane}[key]
				return value, found
			}
			called := false
			discover := func(_ context.Context, socket string, pid uint64, pane string, child int) (tmux.PaneSnapshot, error) {
				called = true
				if socket != tc.wantSocket || pid != tc.wantPID || pane != tc.wantPane || child != os.Getpid() {
					t.Fatalf("ancestry query = %q %d %q %d", socket, pid, pane, child)
				}
				return tmux.PaneSnapshot{Pane: ref, Server: server, Process: process}, nil
			}
			claim, failure := resolveCallerClaim(t.Context(), lookup, discover)
			if called != tc.discovered || failureCode(failure) != tc.failure {
				t.Fatalf("discovered = %t, failure = %v", called, failure)
			}
			if failure != nil {
				return
			}
			if claim.pane != ref || claim.serverPID != server.PID || tc.discovered && claim.process != process {
				t.Fatalf("claim = %+v", claim)
			}
			if tc.discovered {
				reused := "reused-start"
				if claim.matchesEndpoint(server, &core.PaneObservation{ID: pane, PID: process.PID, Incarnation: &reused}) {
					t.Fatal("ancestry claim accepted a reused pane process")
				}
			}
		})
	}
}

func failureCode(failure *output.Failure) string {
	if failure == nil {
		return ""
	}
	return failure.Code
}
