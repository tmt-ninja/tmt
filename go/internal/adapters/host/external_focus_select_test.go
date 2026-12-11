//go:build darwin || linux

package host

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestSelectExternalFocusUsesApprovedCallerAndNestedTmuxPrecedence(t *testing.T) {
	root, record := fixtureDriverApproval(t)
	f := focusDriverFixture{t: t, entry: record}
	runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		result, err := f.run(ctx, spec)
		if spec.Path == "/bin/ps" && spec.Args[0] == "-p" && slices.Contains(strings.Split(spec.Args[1], ","), "211") {
			result.Stdout = append(result.Stdout, "211 Sat Jan  1 00:00:03 2000 S\n"...)
		}
		return result, err
	})
	empty := func(string) (string, bool) { return "", true }
	selection, err := SelectExternalFocus(t.Context(), root, runner, 211, empty, nil)
	if err != nil || selection.Caller != nil || len(f.calls) != 0 {
		t.Fatalf("empty locator chose a caller or ran a driver: %v %v", f.calls, err)
	}
	if host, ok := selection.Targets.PaneIDHost("fixture_1"); !ok || host != record.Name {
		t.Fatalf("approved grammar missing: %q, %v", host, ok)
	}
	selection, err = SelectExternalFocus(t.Context(), root, runner, 211, fixtureFocusEnv, nil)
	if err != nil || selection.Caller == nil || selection.Caller.PaneID != "fixture_1" ||
		!slices.Equal(f.calls, []string{"caller", "server", "snapshot"}) {
		t.Fatalf("external caller = %+v; calls %v; error %v", selection.Caller, f.calls, err)
	}
	nearer := core.ProcessIncarnation{PID: 211, StartIdentity: "ps-v1:Sat Jan 1 00:00:03 2000"}
	if !selection.TmuxOwnsCaller(nearer) {
		t.Fatal("the closer exact tmux shell should win")
	}
	nearer.StartIdentity += " replaced"
	if selection.TmuxOwnsCaller(nearer) {
		t.Fatal("a reused tmux shell PID should not win")
	}
	for _, distance := range []int{0, 1, 2} {
		selection, err := SelectExternalFocus(t.Context(), root, runner, 211, fixtureFocusEnv, &distance)
		if err != nil || (selection.Caller == nil) != (distance <= 1) {
			t.Fatalf("distance %d -> caller %+v, error %v", distance, selection.Caller, err)
		}
	}
}

func TestSelectExternalFocusPropagatesUnconfirmedCleanup(t *testing.T) {
	root, record := fixtureDriverApproval(t)
	f := focusDriverFixture{t: t, entry: record}
	runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path == "/bin/ps" {
			return ports.Bounded{}, process.ErrChildCleanupUnconfirmed
		}
		return f.run(ctx, spec)
	})
	selection, err := SelectExternalFocus(t.Context(), root, runner, 211, fixtureFocusEnv, nil)
	if !errors.Is(err, process.ErrChildCleanupUnconfirmed) || selection.Caller != nil || len(f.calls) != 0 {
		t.Fatalf("unsafe selection after cleanup failure: %+v, %v, calls %v", selection.Caller, err, f.calls)
	}
}

func TestResolveExternalFocusTargetRequiresVerifiedCallerAndDeclaredAlias(t *testing.T) {
	root, record := fixtureDriverApproval(t)
	var caps driverprotocol.Capabilities
	if err := json.Unmarshal(record.Capabilities, &caps); err != nil {
		t.Fatal(err)
	}
	alias := "f{n}"
	caps.Target = &alias
	caps.Ops = append(caps.Ops, "resolve-target")
	var err error
	record.Capabilities, err = json.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureApproval(t, root, record)
	f := focusDriverFixture{t: t, entry: record}
	resolved, calls := "fixture_2", 0
	runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path != "/usr/bin/env" || spec.Args[4] != "resolve-target" {
			return f.run(ctx, spec)
		}
		fixtureCheckDriverCall(t, spec, record)
		var req driverprotocol.Request[driverprotocol.ResolveTargetRequest]
		if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.Socket != discoverySocket || req.Body.Target != "f2" {
			t.Fatalf("resolver got %s: %v", spec.Stdin, err)
		}
		calls++
		return fixtureHostAnswer(t, driverprotocol.ResolveTargetResponse{PaneID: &resolved}), nil
	})
	caller, err := ObserveExternalFocusCaller(t.Context(), root, runner, fixtureFocusServer(), 211, fixtureFocusEnv)
	if err != nil || caller == nil {
		t.Fatalf("could not verify fixture caller: %+v, %v", caller, err)
	}
	forged := *caller
	forged.Server.Socket += ".forged"
	for _, tc := range []struct {
		caller *ExternalFocusCaller
		alias  string
	}{{&forged, "f2"}, {caller, "fixture_2"}, {caller, "wrong"}} {
		got, err := ResolveExternalFocusTarget(t.Context(), root, runner, tc.caller, tc.alias)
		if got != "" || !errors.Is(err, ErrExternalFocusUnsupported) || calls != 0 {
			t.Fatalf("unsafe resolver call: %q, %v, count %d", got, err, calls)
		}
	}
	got, err := ResolveExternalFocusTarget(t.Context(), root, runner, caller, "f2")
	if got != resolved || err != nil || calls != 1 {
		t.Fatalf("declared alias result: %q, %v, count %d", got, err, calls)
	}
	resolved = "f2"
	got, err = ResolveExternalFocusTarget(t.Context(), root, runner, caller, "f2")
	if got != "" || err == nil || calls != 2 {
		t.Fatalf("non-pane resolver answer accepted: %q, %v, count %d", got, err, calls)
	}
}
