//go:build darwin || linux

package host

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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

// A start cannot do without its pane, so it asks a late or busy driver again,
// for five seconds in all. An answer stands, whatever it says.
func TestSelectFocusForAStartAsksALateDriverAgain(t *testing.T) {
	late := func(ctx context.Context) (ports.Bounded, error) {
		<-ctx.Done()
		return ports.Bounded{}, ctx.Err()
	}
	refuse := func(code driverprotocol.ErrorCode) func(context.Context) (ports.Bounded, error) {
		return func(context.Context) (ports.Bounded, error) {
			return ports.Bounded{Stdout: []byte(`{"error":{"code":"` + string(code) + `","message":"no"}}`)}, nil
		}
	}
	other := func(context.Context) (ports.Bounded, error) {
		return ports.Bounded{Stdout: []byte(`{"ok":{"pane":null}}`)}, nil
	}
	for name, test := range map[string]struct {
		op     string // the operation that fails
		answer func(context.Context) (ports.Bounded, error)
		times  int // how often it does, 0 for always
		once   bool
		asked  int // how often the operation runs, 0 for any number
		found  bool
		slow   bool
	}{
		"late twice":               {op: "caller", answer: late, times: 2, asked: 3, found: true},
		"busy twice":               {op: "caller", answer: refuse("failed"), times: 2, asked: 3, found: true},
		"the server is late":       {op: "server", answer: late, times: 1, asked: 2, found: true},
		"the panes are late":       {op: "snapshot", answer: late, times: 1, asked: 2, found: true},
		"never answers":            {op: "caller", answer: late, slow: true},
		"always busy":              {op: "caller", answer: refuse("failed"), slow: true},
		"another caller":           {op: "caller", answer: other, asked: 1},
		"no server":                {op: "caller", answer: refuse("unavailable"), asked: 1},
		"late, and no start waits": {op: "caller", answer: late, once: true, asked: 1},
	} {
		t.Run(name, func(t *testing.T) {
			root, record := fixtureDriverApproval(t)
			synctest.Test(t, func(t *testing.T) {
				f := focusDriverFixture{t: t, entry: record}
				asked := 0
				runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					if spec.Path != "/bin/ps" && fixtureCheckDriverCall(t, spec, record) == test.op {
						if asked++; test.times == 0 || asked <= test.times {
							ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
							defer cancel()
							return test.answer(ctx)
						}
					}
					result, err := f.run(ctx, spec)
					if spec.Path == "/bin/ps" && spec.Args[0] == "-p" && slices.Contains(strings.Split(spec.Args[1], ","), "211") {
						result.Stdout = append(result.Stdout, "211 Sat Jan  1 00:00:03 2000 S\n"...)
					}
					return result, err
				})
				approvals := ReadExternalApprovals(root)
				if !test.once {
					approvals = approvals.ForStart()
				}
				began := time.Now()
				selection, err := approvals.SelectFocus(t.Context(), runner, 211, fixtureFocusEnv, nil)
				took := time.Since(began)
				var slow *CallerSlow
				if (selection.Caller != nil) != test.found || errors.As(err, &slow) != test.slow || err != nil && slow == nil {
					t.Fatalf("caller = %+v, error %v", selection.Caller, err)
				}
				if test.asked != 0 && asked != test.asked {
					t.Errorf("%s ran %d times, want %d", test.op, asked, test.asked)
				}
				if test.slow && (took != RequiredCallerBudget || slow.Driver != record.Name) || !test.slow && took >= RequiredCallerBudget {
					t.Errorf("took %s: %v", took, err)
				}
			})
		})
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
