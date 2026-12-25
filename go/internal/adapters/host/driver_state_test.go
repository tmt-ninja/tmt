//go:build darwin || linux

package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// fixtureStarts answers ps for the processes it was asked about.
func fixtureStarts(spec ports.ProcessSpec) ports.Bounded {
	known := []string{"201 Sat Jan  1 00:00:00 2000 S\n", "202 Sat Jan  1 00:00:01 2000 S\n", "203 Sat Jan  1 00:00:02 2000 S\n"}
	asked := strings.Join(spec.Args, ",")
	return ports.Bounded{Stdout: []byte(strings.Join(slices.DeleteFunc(known, func(row string) bool {
		return !strings.Contains(asked, row[:3])
	}), ""))}
}

func statefulFixture(t *testing.T, stateDir bool, ops ...string) (home.Root, driverRecord) {
	t.Helper()
	root, entry := fixtureDriverApproval(t)
	var caps driverprotocol.Capabilities
	if err := json.Unmarshal(entry.Capabilities, &caps); err != nil {
		t.Fatal(err)
	}
	caps.StateDir = stateDir
	caps.Ops = append(caps.Ops, ops...)
	raw, err := json.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	entry.Capabilities = raw
	writeFixtureApproval(t, root, entry)
	return root, entry
}

func stateMember(pane string, pid uint64, start string) (core.Identity, core.Binding, *driverprotocol.Marker) {
	identity := core.Identity{ID: "9cb70dcb-d0ec-45aa-af4c-333177c98940", Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{ID: "c094d147-ccf4-40df-b8b6-32a0d28a9aee", IdentityID: identity.ID, Server: fixtureFocusServer(),
		PaneID: pane, PanePID: pid, PaneIncarnation: &start}
	return identity, binding, &driverprotocol.Marker{Name: "Worker", CanonicalName: "worker", IdentityID: string(identity.ID),
		BindingID: string(binding.ID), ServerID: binding.Server.ID, PanePID: pid}
}

const (
	start202 = "ps-v1:Sat Jan 1 00:00:01 2000"
	start203 = "ps-v1:Sat Jan 1 00:00:02 2000"
)

func TestDriverGetsItsStateDirectoryOnlyWhereItBelongs(t *testing.T) {
	for _, declared := range []bool{true, false} {
		root, entry := statefulFixture(t, declared, "publish", "clear")
		identity, binding, _ := stateMember("fixture_1", 202, start202)
		dirs := map[string]string{}
		runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			if spec.Path == "/bin/ps" {
				return fixtureStarts(spec), nil
			}
			op := fixtureCheckDriverCall(t, spec, entry)
			var header struct {
				StateDir string `json:"stateDir"`
			}
			if err := json.Unmarshal(spec.Stdin, &header); err != nil {
				t.Fatal(err)
			}
			dirs[op] = header.StateDir
			switch op {
			case "snapshot":
				return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{{ID: "fixture_1", PanePID: 202}}}), nil
			case "clear":
				return fixtureHostAnswer(t, driverprotocol.ClearResponse{Cleared: true}), nil
			}
			return ports.Bounded{Stdout: []byte(`{"ok":{}}`)}, nil
		})
		driver, _, err := externalDriverFor(t.Context(), root, runner, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ProbeExternalBinding(t.Context(), root, runner, binding); err != nil || dirs["snapshot"] != "" {
			t.Fatalf("snapshot before a publish got %q, %v", dirs["snapshot"], err)
		}
		dir := DriverStateDir(root, "fixture")
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("a read created the state directory: %v", err)
		}
		if err := driver.deliver(t.Context(), driverprotocol.OpPublish, publishRequest(binding, identity, false)); err != nil {
			t.Fatal(err)
		}
		if err := ClearExternalBinding(t.Context(), root, runner, binding); err != nil {
			t.Fatal(err)
		}
		if _, err := ProbeExternalBinding(t.Context(), root, runner, binding); err != nil {
			t.Fatal(err)
		}
		if err := driver.deliver(t.Context(), driverprotocol.OpInput, driverprotocol.InputRequest{Socket: "/s", PaneID: "fixture_1", Text: "x"}); err != nil {
			t.Fatal(err)
		}
		want := ""
		if declared {
			want = dir
			if info, err := os.Lstat(dir); err != nil || info.Mode() != os.ModeDir|0700 {
				t.Fatalf("state directory %v, %v", info, err)
			}
		}
		for op, sent := range dirs {
			if op == "input" && sent != "" || op != "input" && sent != want {
				t.Errorf("declared %v: %s got %q, want %q", declared, op, sent, want)
			}
		}
	}
}

func TestUnsafeStateDirectoryStopsTheCallWithoutLosingTheMember(t *testing.T) {
	for name, damage := range map[string]func(dir string) error{
		"open to others": func(dir string) error { return os.Chmod(dir, 0750) },
		"a link": func(dir string) error {
			if err := os.Rename(dir, dir+".moved"); err != nil {
				return err
			}
			return os.Symlink(dir+".moved", dir)
		},
		"a file": func(dir string) error {
			if err := os.Remove(dir); err != nil {
				return err
			}
			return os.WriteFile(dir, nil, 0600)
		},
		"parent open to others": func(dir string) error { return os.Chmod(filepath.Dir(dir), 0755) },
	} {
		t.Run(name, func(t *testing.T) {
			root, _ := statefulFixture(t, true, "publish")
			dir := DriverStateDir(root, "fixture")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := damage(dir); err != nil {
				t.Fatal(err)
			}
			identity, binding, _ := stateMember("fixture_1", 202, start202)
			runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path != "/bin/ps" {
					t.Fatalf("the driver ran: %v", spec.Args)
				}
				return fixtureStarts(spec), nil
			})
			probe, err := ProbeExternalRecipient(t.Context(), root, runner, binding)
			if state, _ := core.EvaluateBinding(identity, &binding, probe); err != nil || state != core.BindingUnknown {
				t.Fatalf("binding = %v, %v; want unknown", state, err)
			}
		})
	}
}

// A driver whose marker file is damaged answers unavailable. No member may
// read as detached or lost because of it.
func TestUnavailableMarkersKeepEveryMemberUnknown(t *testing.T) {
	root, entry := statefulFixture(t, true, "publish")
	runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path == "/bin/ps" {
			return fixtureStarts(spec), nil
		}
		fixtureCheckDriverCall(t, spec, entry)
		return ports.Bounded{Stdout: []byte(`{"error":{"code":"unavailable","message":"the marker file is damaged"}}`)}, nil
	})
	for _, member := range []struct {
		pane, start string
		pid         uint64
	}{{"fixture_1", start202, 202}, {"fixture_2", start203, 203}} {
		identity, binding, _ := stateMember(member.pane, member.pid, member.start)
		probe, err := ProbeExternalRecipient(t.Context(), root, runner, binding)
		if state, _ := core.EvaluateBinding(identity, &binding, probe); err != nil || state != core.BindingUnknown {
			t.Errorf("%s = %v, %v; want unknown", member.pane, state, err)
		}
	}
}

func TestCloseExternalPaneNeedsTheVerifiedPaneTMTOpened(t *testing.T) {
	const closed = `{"ok":{}}`
	for _, tc := range []struct {
		name, answer    string
		marker, opened  bool
		absent, noClose bool
		want            ExternalPaneClose
		calls           []string
		fails           bool
	}{
		{name: "its own opened pane", marker: true, opened: true, answer: closed, want: ExternalPaneClosed, calls: []string{"snapshot", "close"}},
		{name: "a pane someone else opened", marker: true, want: ExternalPaneForeign, calls: []string{"snapshot"}},
		{name: "a pane without the marker", opened: true, want: ExternalPaneUnverified, calls: []string{"snapshot"}},
		{name: "a pane that is gone", absent: true, want: ExternalPaneGone, calls: []string{"snapshot"}},
		{name: "gone during the close", marker: true, opened: true, answer: `{"error":{"code":"not_found","message":"gone"}}`,
			want: ExternalPaneGone, calls: []string{"snapshot", "close"}},
		{name: "a refused close", marker: true, opened: true, answer: `{"error":{"code":"failed","message":"no"}}`,
			want: ExternalPaneUnverified, calls: []string{"snapshot", "close"}, fails: true},
		{name: "a host that closes nothing", marker: true, opened: true, noClose: true, want: ExternalPaneUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := []string{"close"}
			if tc.noClose {
				ops = nil
			}
			root, entry := statefulFixture(t, false, ops...)
			identity, binding, marker := stateMember("fixture_1", 202, start202)
			var calls []string
			runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/bin/ps" {
					return fixtureStarts(spec), nil
				}
				op := fixtureCheckDriverCall(t, spec, entry)
				calls = append(calls, op)
				if op == "close" {
					return ports.Bounded{Stdout: []byte(tc.answer)}, nil
				}
				pane := driverprotocol.Pane{ID: "fixture_1", PanePID: 202, OpenedByTMT: tc.opened}
				if tc.marker {
					pane.Marker = marker
				}
				panes := []driverprotocol.Pane{pane}
				if tc.absent {
					panes = []driverprotocol.Pane{}
				}
				return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: panes}), nil
			})
			if closes, err := ExternalPaneCloses(t.Context(), root, runner, identity, binding); err != nil || closes != slices.Contains(tc.calls, "close") {
				t.Fatalf("closes = %v, %v", closes, err)
			}
			calls = nil
			got, err := CloseExternalPane(t.Context(), root, runner, identity, binding)
			if got != tc.want || (err != nil) != tc.fails || !slices.Equal(calls, tc.calls) {
				t.Fatalf("close = %v, %v after %v; want %v after %v", got, err, calls, tc.want, tc.calls)
			}
		})
	}
}
