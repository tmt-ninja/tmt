//go:build darwin || linux

package host

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestExternalFocusCallerReadIsVerifiableAndNeverMovesFocus(t *testing.T) {
	root, entry := fixtureDriverApproval(t)
	f := focusDriverFixture{t: t, entry: entry}
	server := fixtureFocusServer()
	got, err := ObserveExternalFocusCaller(t.Context(), root, externalRunner(f.run), server, 211, fixtureFocusEnv)
	if err != nil || got == nil || got.Server != server || got.PaneID != "fixture_1" ||
		got.Viewer != "fixture:201:ps-v1:Sat Jan 1 00:00:00 2000@/fixture/host.sock" ||
		!slices.Equal(f.calls, []string{"caller", "snapshot"}) {
		t.Fatalf("verified caller = %+v, calls %v, %v", got, f.calls, err)
	}
	f.calls = nil
	fresh, err := ObserveExternalFocusCaller(t.Context(), root, externalRunner(f.run), core.ServerEvidence{Host: server.Host}, 211, fixtureFocusEnv)
	if err != nil || fresh == nil || fresh.Viewer != got.Viewer || fresh.Server.ID != "" ||
		!slices.Equal(f.calls, []string{"caller", "server", "snapshot"}) {
		t.Fatalf("unrecorded client = %+v, calls %v, %v", fresh, f.calls, err)
	}
	f.calls, f.outside = nil, true
	got, err = ObserveExternalFocusCaller(t.Context(), root, externalRunner(f.run), server, 211, fixtureFocusEnv)
	if got != nil || !errors.Is(err, ErrExternalFocusUnsupported) {
		t.Fatalf("outside caller = %+v, %v", got, err)
	}
}

func TestExternalFocusChecksCallerAndExactBoundOrUnboundTarget(t *testing.T) {
	root, entry := fixtureDriverApproval(t)
	f := focusDriverFixture{t: t, entry: entry}
	server := fixtureFocusServer()
	runner := externalRunner(f.run)
	caller, err := ObserveExternalFocusCaller(t.Context(), root, runner, server, 211, fixtureFocusEnv)
	if err != nil {
		t.Fatal(err)
	}
	expected := core.ProcessIncarnation{PID: 203, StartIdentity: "ps-v1:Sat Jan 1 00:00:02 2000"}
	f.calls = nil
	got, err := FocusExternalPane(t.Context(), root, runner, caller, server, "fixture_2", expected)
	if err != nil || got.Interface != "fixture_2" || got.Previous == nil || *got.Previous != caller.PaneID ||
		got.Viewer != caller.Viewer || !slices.Equal(f.calls, []string{"snapshot", "focus"}) {
		t.Fatalf("direct focus = %+v, calls %v, %v", got, f.calls, err)
	}
	id := core.Identity{ID: "9cb70dcb-d0ec-45aa-af4c-333177c98940", Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{
		ID: "c094d147-ccf4-40df-b8b6-32a0d28a9aee", IdentityID: id.ID, Server: server,
		PaneID: "fixture_2", PanePID: expected.PID, PaneIncarnation: &expected.StartIdentity,
	}
	f.marker = &driverprotocol.Marker{
		Name: "Worker", CanonicalName: "worker", IdentityID: string(id.ID), BindingID: string(binding.ID),
		ServerID: server.ID, PanePID: expected.PID,
	}
	f.calls = nil
	if got, err := FocusExternal(t.Context(), root, runner, caller, id, binding); err != nil ||
		got.Interface != binding.PaneID || !slices.Equal(f.calls, []string{"snapshot", "focus"}) {
		t.Fatalf("bound focus = %+v, calls %v, %v", got, f.calls, err)
	}
	for _, condition := range []string{"other server", "outside caller", "reused caller pid", "reused target pid", "new marker"} {
		t.Run(condition, func(t *testing.T) {
			f.calls, f.marker, f.outside, f.changed = nil, nil, false, 0
			targetServer := server
			switch condition {
			case "other server":
				targetServer.Socket += ".changed"
			case "outside caller":
				f.outside = true
			case "reused caller pid":
				f.changed = 202
			case "reused target pid":
				f.changed = 203
			case "new marker":
				f.marker = &driverprotocol.Marker{
					Name: "Worker", CanonicalName: "worker", IdentityID: string(id.ID),
					BindingID: string(binding.ID), ServerID: server.ID, PanePID: expected.PID,
				}
			}
			if _, err := FocusExternalPane(t.Context(), root, runner, caller, targetServer, "fixture_2", expected); err == nil ||
				slices.Contains(f.calls, "focus") {
				t.Fatalf("unsafe focus: calls %v, %v", f.calls, err)
			}
		})
	}
}

type focusDriverFixture struct {
	t       *testing.T
	entry   driverRecord
	calls   []string
	marker  *driverprotocol.Marker
	outside bool
	changed int
}

func (f *focusDriverFixture) run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	f.t.Helper()
	if spec.Path == "/bin/ps" {
		if spec.Args[0] == "-A" {
			ancestry := "211 202 caller\n202 1 sh\n1 0 init\n"
			if f.outside {
				ancestry = "211 1 caller\n1 0 init\n"
			}
			return ports.Bounded{Stdout: []byte(ancestry)}, nil
		}
		var output strings.Builder
		pids := strings.Split(spec.Args[1], ",")
		for _, row := range []struct{ pid, time string }{{"201", "00"}, {"202", "01"}, {"203", "02"}} {
			if slices.Contains(pids, row.pid) {
				year := "2000"
				if row.pid == "202" && f.changed == 202 || row.pid == "203" && f.changed == 203 {
					year = "1994" // Jan 1 in 1994 was also a Saturday.
				}
				output.WriteString(row.pid + " Sat Jan  1 00:00:" + row.time + " " + year + " S\n")
			}
		}
		return ports.Bounded{Stdout: []byte(output.String())}, nil
	}
	op := fixtureCheckDriverCall(f.t, spec, f.entry)
	f.calls = append(f.calls, op)
	switch op {
	case "caller":
		var req driverprotocol.Request[driverprotocol.CallerRequest]
		if err := json.Unmarshal(spec.Stdin, &req); err != nil || len(req.Body.Env) != 1 || req.Body.Env["FIXTURE_PANE"] != "fixture_1" {
			f.t.Fatalf("caller request = %s, %v", spec.Stdin, err)
		}
		return fixtureHostAnswer(f.t, driverprotocol.CallerResponse{Pane: &driverprotocol.CallerPane{
			ID: "fixture_1", Socket: discoverySocket, ShellPID: 202,
		}}), nil
	case "server":
		var req driverprotocol.Request[driverprotocol.ServerRequest]
		if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.Socket == nil || *req.Body.Socket != discoverySocket {
			f.t.Fatalf("server request = %s, %v", spec.Stdin, err)
		}
		return fixtureHostAnswer(f.t, driverprotocol.ServerResponse{Server: &driverprotocol.ServerIncarnation{
			Socket: discoverySocket, PID: 201, StartTime: "driver-supplied",
		}}), nil
	case "snapshot":
		var req driverprotocol.Request[driverprotocol.SnapshotRequest]
		if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.Socket != discoverySocket || req.Body.Panes == nil ||
			!slices.Contains(*req.Body.Panes, "fixture_1") {
			f.t.Fatalf("snapshot request = %s, %v", spec.Stdin, err)
		}
		rows := []driverprotocol.Pane{{ID: "fixture_1", PanePID: 202, Command: "sh"}}
		if slices.Contains(*req.Body.Panes, "fixture_2") {
			rows = append(rows, driverprotocol.Pane{ID: "fixture_2", PanePID: 203, Command: "codex", Marker: f.marker})
		}
		return fixtureHostAnswer(f.t, driverprotocol.SnapshotResponse{Panes: rows}), nil
	case "focus":
		var req driverprotocol.Request[driverprotocol.FocusRequest]
		if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.Socket != discoverySocket || req.Body.PaneID != "fixture_2" {
			f.t.Fatalf("focus request = %s, %v", spec.Stdin, err)
		}
		previous := "fixture_1"
		return fixtureHostAnswer(f.t, driverprotocol.FocusResponse{Previous: &previous}), nil
	default:
		f.t.Fatalf("unexpected operation %s", op)
		return ports.Bounded{}, nil
	}
}

func fixtureFocusServer() core.ServerEvidence {
	return core.ServerEvidence{Host: "fixture", Socket: discoverySocket, PID: 201,
		StartTime: "ps-v1:Sat Jan 1 00:00:00 2000", ID: "3fa85f64-5717-4562-b3fc-2c963f66afa6"}
}

func fixtureFocusEnv(key string) (string, bool) {
	if key == "FIXTURE_PANE" {
		return "fixture_1", true
	}
	return "foreign", true
}

func TestExternalMarkerCosmeticsShareOneBudgetAndPreserveOwnership(t *testing.T) {
	root, entry := fixtureDriverApproval(t)
	var caps driverprotocol.Capabilities
	if err := json.Unmarshal(entry.Capabilities, &caps); err != nil {
		t.Fatal(err)
	}
	caps.Ops = append(caps.Ops, "publish")
	caps.ConditionalPublish = true
	raw, err := json.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	entry.Capabilities = raw
	writeFixtureApproval(t, root, entry)
	identity := core.Identity{ID: "9cb70dcb-d0ec-45aa-af4c-333177c98940", Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{
		ID: "c094d147-ccf4-40df-b8b6-32a0d28a9aee", IdentityID: identity.ID, Server: fixtureFocusServer(),
		PaneID: "fixture_1", PanePID: 202,
	}
	for _, tc := range []struct {
		name                    string
		probeErr, publishErr    error
		result                  MarkerRefresh
		publish, cleanup, short bool
	}{
		{name: "stale owned marker", result: MarkerUpdated, publish: true},
		{name: "caller deadline", result: MarkerUpdated, publish: true, short: true},
		{name: "current marker", result: MarkerUpdated},
		{name: "foreign marker", result: MarkerAbsent},
		{name: "missing marker", result: MarkerAbsent},
		{name: "unreachable probe", result: MarkerAbsent, probeErr: context.DeadlineExceeded},
		{name: "probe cleanup", result: MarkerFailed, probeErr: process.ErrChildCleanupUnconfirmed, cleanup: true},
		{name: "publish timeout", result: MarkerFailed, publish: true, publishErr: context.DeadlineExceeded},
		{name: "publish cleanup", result: MarkerFailed, publish: true, publishErr: process.ErrChildCleanupUnconfirmed, cleanup: true},
		{name: "publish refused", result: MarkerFailed, publish: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := &driverprotocol.Marker{Name: "Prior", CanonicalName: "prior",
				BindingID: string(binding.ID), IdentityID: string(identity.ID), ServerID: binding.Server.ID, PanePID: binding.PanePID}
			switch tc.name {
			case "current marker":
				marker.Name, marker.CanonicalName = string(identity.Name), identity.CanonicalName
			case "foreign marker":
				marker.BindingID = "44444444-4444-4444-8444-444444444444"
			case "missing marker":
				marker = nil
			}
			start := time.Now()
			ctx := t.Context()
			if tc.short {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, start.Add(500*time.Millisecond))
				defer cancel()
			}
			var probeDeadline time.Time
			var calls []string
			runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/bin/ps" {
					rows := "201 Sat Jan  1 00:00:00 2000 S\n202 Sat Jan  1 00:00:01 2000 S\n"
					return ports.Bounded{Stdout: []byte(rows)}, nil
				}
				op := fixtureCheckDriverCall(t, spec, entry)
				calls = append(calls, op)
				deadline, ok := ctx.Deadline()
				if !ok {
					t.Fatal("cosmetic operation has no deadline")
				}
				if tc.short {
					if !deadline.Equal(start.Add(500 * time.Millisecond)) {
						t.Fatalf("cosmetic operation ignored caller deadline: %v", deadline)
					}
				} else if deadline.After(start.Add(time.Second+100*time.Millisecond)) || spec.Timeout > time.Second {
					t.Fatalf("cosmetic operation exceeded one second: %v, %v", deadline, spec.Timeout)
				}
				switch op {
				case "snapshot":
					probeDeadline = deadline
					if tc.probeErr != nil {
						return ports.Bounded{}, tc.probeErr
					}
					return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{
						{ID: binding.PaneID, PanePID: binding.PanePID, Command: "sh", Marker: marker},
					}}), nil
				case "publish":
					if !deadline.Equal(probeDeadline) {
						t.Fatalf("publication got a new budget: %v, probe %v", deadline, probeDeadline)
					}
					var req driverprotocol.Request[driverprotocol.PublishRequest]
					if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.ExpectedBindingID == nil || *req.Body.ExpectedBindingID != "" ||
						req.Body.Socket != binding.Server.Socket || req.Body.PaneID != binding.PaneID ||
						req.Body.Marker.BindingID != string(binding.ID) || req.Body.Marker.Name != string(identity.Name) {
						t.Fatalf("unexpected cosmetic publish: %s, %v", spec.Stdin, err)
					}
					if tc.publishErr != nil {
						return ports.Bounded{}, tc.publishErr
					}
					if tc.name == "publish refused" {
						return ports.Bounded{Stdout: []byte(`{"error":{"code":"refused","message":"changed marker"}}`)}, nil
					}
					return ports.Bounded{Stdout: []byte(`{"ok":{}}`)}, nil
				default:
					t.Fatalf("unexpected cosmetic operation: %s", op)
					return ports.Bounded{}, nil
				}
			})
			got, err := RefreshExternalMarkerName(ctx, root, runner, binding, identity)
			want := []string{"snapshot"}
			if tc.publish {
				want = append(want, "publish")
			}
			if got != tc.result || (err != nil) != tc.cleanup || tc.cleanup && !errors.Is(err, process.ErrChildCleanupUnconfirmed) ||
				!slices.Equal(calls, want) {
				t.Fatalf("refresh = %v, %v, calls %v, want %v, cleanup %t, calls %v", got, err, calls, tc.result, tc.cleanup, want)
			}
		})
	}
}
