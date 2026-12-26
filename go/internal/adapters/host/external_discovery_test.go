//go:build darwin || linux

package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const discoverySocket = "/fixture/host.sock"

type externalRunner func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (f externalRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return f(ctx, spec)
}

func TestExternalContextCallerPrefix(t *testing.T) {
	chain := []runtime.Incarnation{
		{PID: 10, Start: "command"},
		{PID: 20, Start: "external"},
		{PID: 30, Start: "tmux"},
	}
	for _, tc := range []struct {
		name   string
		winner int
		tmux   core.ProcessIncarnation
		length int
	}{
		{"external nearer", 1, core.ProcessIncarnation{PID: 30, StartIdentity: "tmux"}, 2},
		{"tmux nearer", 1, core.ProcessIncarnation{PID: 10, StartIdentity: "command"}, 0},
		{"same shell", 1, core.ProcessIncarnation{PID: 20, StartIdentity: "external"}, 0},
		{"replaced tmux PID", 1, core.ProcessIncarnation{PID: 20, StartIdentity: "stale"}, 2},
		{"no external caller on chain", 3, core.ProcessIncarnation{PID: 30, StartIdentity: "tmux"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := externalContextCallerPrefix(chain, tc.winner, tc.tmux); !slices.EqualFunc(got, chain[:tc.length], runtime.Incarnation.Same) {
				t.Fatalf("external prefix = %+v, want %+v", got, chain[:tc.length])
			}
		})
	}
}

func TestExternalDiscoveryUsesExactSocketAndNativeIncarnations(t *testing.T) {
	root, entry := fixtureDriverApproval(t)
	calls := []string{}
	var selected *string
	runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path == "/bin/ps" {
			calls = append(calls, "ps")
			starts := "201 Sat Jan  1 00:00:00 2000 S\n"
			if selected == nil {
				starts += "202 Sat Jan  1 00:00:01 2000 S\n"
			}
			return ports.Bounded{Stdout: []byte(starts)}, nil
		}
		op := fixtureCheckDriverCall(t, spec, entry)
		calls = append(calls, op)
		switch op {
		case "server":
			var req driverprotocol.Request[driverprotocol.ServerRequest]
			if err := json.Unmarshal(spec.Stdin, &req); err != nil || (req.Body.Socket == nil) != (selected == nil) ||
				req.Body.Socket != nil && *req.Body.Socket != *selected {
				t.Fatalf("server request = %s, %v", spec.Stdin, err)
			}
			return fixtureHostAnswer(t, driverprotocol.ServerResponse{Server: &driverprotocol.ServerIncarnation{
				Socket: discoverySocket, PID: 201, StartTime: "driver-supplied",
			}}), nil
		case "snapshot":
			var req driverprotocol.Request[driverprotocol.SnapshotRequest]
			if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.Socket != discoverySocket {
				t.Fatalf("snapshot request = %s, %v", spec.Stdin, err)
			}
			if req.Body.Panes != nil {
				if !slices.Equal(*req.Body.Panes, []string{"fixture_9"}) {
					t.Fatalf("snapshot panes = %v", *req.Body.Panes)
				}
				return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{}}), nil
			}
			path := "/" + strings.Repeat("界", 400)
			return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{
				{ID: "fixture_2", PanePID: 203, Command: "codex"},
				{ID: "fixture_1", PanePID: 202, Command: "claude", Cwd: &path},
			}}), nil
		default:
			t.Fatalf("unexpected external operation %s", op)
			return ports.Bounded{}, nil
		}
	})
	got, err := DiscoverExternal(t.Context(), root, runner, "fixture", "", "")
	if err != nil || got.Source != "ok" || got.Socket != discoverySocket || got.Server.StartIdentity != "ps-v1:Sat Jan 1 00:00:00 2000" ||
		len(got.Candidates) != 2 || got.Candidates[0].ID != "fixture_1" || got.Candidates[0].Process.StartIdentity != "ps-v1:Sat Jan 1 00:00:01 2000" ||
		got.Candidates[0].Marker != nil || !got.Candidates[0].TextTruncated || len(got.Candidates[0].CWD) != 1024 ||
		got.Candidates[1].Reason != "native_incarnation_unknown" || !slices.Equal(calls, []string{"server", "snapshot", "ps"}) {
		t.Fatalf("observation = %+v, calls %v, %v", got, calls, err)
	}
	calls = nil
	socket := discoverySocket
	selected = &socket
	got, err = DiscoverExternal(t.Context(), root, runner, "fixture", socket, "fixture_9")
	if err != nil || got.Source != "ok" || got.Socket != socket || len(got.Candidates) != 0 ||
		!slices.Equal(calls, []string{"server", "snapshot", "ps"}) {
		t.Fatalf("empty scan = %+v, calls %v, %v", got, calls, err)
	}
}

func TestExternalDiscoveryRefusesForeignAnswersAndExecutableDrift(t *testing.T) {
	for _, mode := range []string{"foreign socket", "foreign pane", "invalid marker", "changed executable"} {
		t.Run(mode, func(t *testing.T) {
			root, entry := fixtureDriverApproval(t)
			calls := []string{}
			runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				op := fixtureCheckDriverCall(t, spec, entry)
				calls = append(calls, op)
				if op == "server" {
					socket := discoverySocket
					if mode == "foreign socket" {
						socket = "/fixture/foreign.sock"
					}
					if mode == "changed executable" {
						if err := os.Chmod(entry.Path, 0720); err != nil {
							t.Fatal(err)
						}
					}
					return fixtureHostAnswer(t, driverprotocol.ServerResponse{Server: &driverprotocol.ServerIncarnation{
						Socket: socket, PID: 201, StartTime: "driver-supplied",
					}}), nil
				}
				if op != "snapshot" {
					t.Fatalf("unsafe later call %s", op)
				}
				row := driverprotocol.Pane{ID: "fixture_2", PanePID: 202, Command: "codex"}
				if mode == "invalid marker" {
					row.ID, row.Marker = "fixture_1", &driverprotocol.Marker{Name: "bad"}
				}
				return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{row}}), nil
			})
			wantCalls := []string{"server"}
			if mode == "foreign pane" || mode == "invalid marker" {
				wantCalls = append(wantCalls, "snapshot")
			}
			got, err := DiscoverExternal(t.Context(), root, runner, "fixture", discoverySocket, "fixture_1")
			if err == nil || len(got.Candidates) != 0 || !slices.Equal(calls, wantCalls) {
				t.Fatalf("scan = %+v, calls %v, %v", got, calls, err)
			}
			// Native driver_protocol/process.rs run and
			// host/external/tests.rs a_changed_executable_is_not_run_until_approved_again:
			// a change after the driver opened is CallError::Untrusted, and
			// the next call never runs.
			var failure *DriverFailure
			if mode == "changed executable" && (!errors.As(err, &failure) || failure.Kind != DriverUntrusted ||
				failure.HostText() != "Driver fixture is not trusted until it is approved again: the executable changed or is no longer private") {
				t.Fatalf("changed executable = %v", err)
			}
		})
	}
}

func TestExternalDiscoveryDoesNotRunUnapprovedOrUntrustedDriver(t *testing.T) {
	root, entry := fixtureDriverApproval(t)
	runner := externalRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("ran an unavailable driver")
		return ports.Bounded{}, nil
	})
	got, err := DiscoverExternal(t.Context(), root, runner, "other", "", "")
	if err != nil || got.Source != "unsupported" || got.Reason != "driver_not_approved" {
		t.Fatalf("missing driver = %+v, %v", got, err)
	}
	entry.Digest = strings.Repeat("0", 64)
	writeFixtureApproval(t, root, entry)
	if _, err := DiscoverExternal(t.Context(), root, runner, "fixture", "", ""); !errors.Is(err, ErrDriverUnavailable) {
		t.Fatalf("changed digest = %v", err)
	}
	t.Setenv(driverprotocol.CallEnv, "")
	if _, err := DiscoverExternal(t.Context(), root, runner, "fixture", "", ""); !errors.Is(err, ErrDriverCallRefused) {
		t.Fatalf("recursive discovery = %v", err)
	}
}

func fixtureCheckDriverCall(t *testing.T, spec ports.ProcessSpec, entry driverRecord) string {
	t.Helper()
	if spec.Path != "/usr/bin/env" || len(spec.Args) != 5 || !slices.Equal(spec.Args[:4],
		[]string{"TMT_DRIVER_CALL=1", entry.Path, "__tmt-driver", "1"}) ||
		!slices.Contains(spec.Env, "TMT_DRIVER_CALL=1") || spec.Timeout <= 0 {
		t.Fatalf("invalid driver call: %s %v", spec.Path, spec.Args)
	}
	op, ok := driverprotocol.ParseOp(spec.Args[4])
	if !ok || spec.Timeout > op.Bounds().Deadline || spec.MaxOut != op.Bounds().MaxOutputBytes {
		t.Fatalf("driver call has wrong bounds: %s, %s, %d", op, spec.Timeout, spec.MaxOut)
	}
	return string(op)
}

func fixtureDriverApproval(t *testing.T) (home.Root, driverRecord) {
	t.Helper()
	root := home.Root{Dir: t.TempDir()}
	path := filepath.Join(root.Dir, "fixture-driver")
	data := []byte("#!/bin/sh\nexit 97\n")
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := sys.FingerprintPath(path)
	if err != nil {
		t.Fatal(err)
	}
	caps, err := json.Marshal(driverprotocol.Capabilities{
		Protocols: []uint32{1}, Kind: "host", Name: "fixture", Version: "1",
		Ops: []string{"server", "snapshot", "caller", "focus", "input", "prompt"}, CallerEnv: []string{"FIXTURE_PANE"}, PaneID: driverprotocol.PaneIDSyntax{Prefix: "fixture_"},
	})
	if err != nil {
		t.Fatal(err)
	}
	stamp := uint64(1)
	entry := driverRecord{
		Name: "fixture", Path: path, Digest: fmt.Sprintf("%x", sha256.Sum256(data)),
		Fingerprint: fingerprint, Protocol: 1, Capabilities: caps, ApprovedAtMs: &stamp,
	}
	writeFixtureApproval(t, root, entry)
	return root, entry
}

func writeFixtureApproval(t *testing.T, root home.Root, entry driverRecord) {
	t.Helper()
	if err := userstate.ApprovePrograms(t.Context(), root, entry.program()); err != nil {
		t.Fatal(err)
	}
	version := uint8(1)
	data, err := json.Marshal(driverRegistry{Version: &version, Drivers: []driverRecord{entry}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Dir, "drivers.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestReadDriverInventoryChecksTheApprovedExecutable(t *testing.T) {
	root, record := fixtureDriverApproval(t)
	assertState := func(state string, reason string) {
		t.Helper()
		got, err := ReadDriverInventory(t.Context(), root)
		if err != nil || len(got) != 1 {
			t.Fatalf("inventory: %+v, %v", got, err)
		}
		entry := got[0]
		if entry.Name != record.Name || entry.Path != record.Path || entry.State != state ||
			(entry.Reason == nil) != (reason == "") || entry.Reason != nil && *entry.Reason != reason {
			t.Fatalf("inventory state %q: %+v", state, entry)
		}
	}
	assertState("ok", "")
	record.Digest = strings.Repeat("0", 64)
	writeFixtureApproval(t, root, record)
	assertState("changed", "the executable changed since it was approved")
	if err := os.Remove(record.Path); err != nil {
		t.Fatal(err)
	}
	assertState("missing", "nothing is at the approved path")
}

func TestRemoveDriverApprovalUsesNativeLock(t *testing.T) {
	root, record := fixtureDriverApproval(t)
	lock, err := os.OpenFile(filepath.Join(root.Dir, "drivers.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if held, err := sys.TryLockExclusive(lock); err != nil || !held {
		t.Fatalf("fixture could not hold native registry lock: %v", err)
	}
	registry := filepath.Join(root.Dir, "drivers.json")
	before, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	kind, err := RemoveDriverApproval(t.Context(), root, record.Name)
	// Native file_lock.rs exclusive (:24-29): the sentence, then nix's
	// Display of the errno, the same text on macOS and Linux.
	if err == nil || kind != "" ||
		err.Error() != "Cannot acquire publication lock; another installer may be running: EAGAIN: Try again" {
		t.Fatalf("withdraw while locked: kind=%q (%v)", kind, err)
	}
	after, err := os.ReadFile(registry)
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("losing lock changed approval bytes: %v", err)
	}
}

func fixtureHostAnswer(t *testing.T, answer any) ports.Bounded {
	t.Helper()
	data, err := json.Marshal(map[string]any{"ok": answer})
	if err != nil {
		t.Fatal(err)
	}
	return ports.Bounded{Stdout: data}
}

func TestExternalApprovalNamesOnlyRecordedCallerLocators(t *testing.T) {
	root, record := fixtureDriverApproval(t)
	approvals := ReadExternalApprovals(root)
	if !approvals.NamesExternalCaller(func(key string) (string, bool) {
		return "", key == "FIXTURE_PANE"
	}) {
		t.Fatal("a present empty approved locator still names the external host")
	}
	if approvals.NamesExternalCaller(func(key string) (string, bool) {
		return "other", key == "OTHER_HOST_PANE"
	}) {
		t.Fatal("an unrecorded locator named an external host")
	}
	record.Source = "firstParty"
	writeFixtureApproval(t, root, record)
	if ReadExternalApprovals(root).NamesExternalCaller(func(key string) (string, bool) {
		return "other", key == "FIXTURE_PANE"
	}) {
		t.Fatal("an unavailable first-party approval named an external host")
	}
}

func TestDiscoveryReportsApprovalGapBesideTmuxWithoutRunningDriver(t *testing.T) {
	root, record := fixtureDriverApproval(t)
	record.Source = "firstParty"
	writeFixtureApproval(t, root, record)
	lookup := func(key string) (string, bool) { return "caller", key == "FIXTURE_PANE" }
	approvals := ReadExternalApprovals(root)
	// The operation selected these approvals once. A later update cannot give
	// this scan permission to execute the driver.
	record.Source = "path"
	writeFixtureApproval(t, root, record)

	refused, beside := approvals.DiscoveryCallerRefusals(lookup, true)
	want := DiscoveryRefusal{Host: "fixture", Status: "unsupported", Reason: "driver_not_shipped"}
	if len(refused) != 0 || beside == nil || *beside != want {
		t.Fatalf("nested caller = %+v, %+v", refused, beside)
	}
	refused, beside = approvals.DiscoveryCallerRefusals(lookup, false)
	if !slices.Equal(refused, []DiscoveryRefusal{want}) || beside != nil {
		t.Fatalf("external-only caller = %+v, %+v", refused, beside)
	}
	runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatalf("gap executed %s", spec.Path)
		return ports.Bounded{}, nil
	})
	result, err := approvals.Discover(t.Context(), runner, "fixture", discoverySocket, "")
	if err != nil || result.Source != "unsupported" || result.Reason != want.Reason || result.Socket != discoverySocket {
		t.Fatalf("explicit caller = %+v, %v", result, err)
	}
}

// TestContextIgnoresAnEmptyExternalCallerLocator is native host.rs
// CallerEnvironment::declared: an approved host's locator that is set but
// empty is not declared, so the context asks no driver and keeps tmux.
func TestContextIgnoresAnEmptyExternalCallerLocator(t *testing.T) {
	root, _ := fixtureDriverApproval(t)
	runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatalf("ran %s %v for an empty locator", spec.Path, spec.Args)
		return ports.Bounded{}, nil
	})
	wins, err := ReadExternalApprovals(root).ContextExternalCallerWins(t.Context(), runner, os.Getpid(),
		core.ProcessIncarnation{}, func(key string) (string, bool) { return "", key == "FIXTURE_PANE" })
	if wins || err != nil {
		t.Fatalf("empty locator = %v, %v", wins, err)
	}
}

// HookCallerName is the approved-host half of the independent hook gate: it
// names an approved host only when one of that host's caller variables is set
// and not empty; no variable, an empty one, and no approval at all name none.
func TestHookCallerNameNamesOnlyAnApprovedHostWhoseLocatorIsSet(t *testing.T) {
	root, _ := fixtureDriverApproval(t)
	set := func(values map[string]string) func(string) (string, bool) {
		return func(key string) (string, bool) {
			value, ok := values[key]
			return value, ok
		}
	}
	for _, row := range []struct {
		name string
		root home.Root
		env  map[string]string
		want string
	}{
		{"approved host, locator set", root, map[string]string{"FIXTURE_PANE": "fixture_1"}, "fixture"},
		{"approved host, locator empty", root, map[string]string{"FIXTURE_PANE": ""}, ""},
		{"approved host, another host's variable", root, map[string]string{"OTHER_PANE": "x"}, ""},
		{"no approval, locator set", home.Root{Dir: t.TempDir()}, map[string]string{"FIXTURE_PANE": "fixture_1"}, ""},
	} {
		t.Run(row.name, func(t *testing.T) {
			name, unambiguous := ReadExternalApprovals(row.root).HookCallerName(t.Context(), nil, os.Getpid(), set(row.env))
			if name != row.want || !unambiguous {
				t.Fatalf("HookCallerName = %q, %t; want %q, true", name, unambiguous, row.want)
			}
		})
	}
}

// A host that runs inside another leaves both locators set. The hook belongs
// to the pane nearest on the caller's own process ancestry, whichever host was
// approved first; two hosts that claim one process, or a driver that fails,
// leave the caller in doubt.
func TestHookCallerNameElectsTheNearestOfTwoHosts(t *testing.T) {
	root, inner := fixtureDriverApproval(t)
	outer := inner
	outer.Name = "outer"
	outer.Path = filepath.Join(root.Dir, "outer-driver")
	if err := os.WriteFile(outer.Path, []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := sys.FingerprintPath(outer.Path)
	if err != nil {
		t.Fatal(err)
	}
	outer.Fingerprint = fingerprint
	outer.Capabilities, err = json.Marshal(driverprotocol.Capabilities{
		Protocols: []uint32{1}, Kind: "host", Name: "outer", Version: "1",
		Ops: []string{"server", "snapshot", "caller"}, CallerEnv: []string{"OUTER_PANE"}, PaneID: driverprotocol.PaneIDSyntax{Prefix: "outer_"},
	})
	if err != nil {
		t.Fatal(err)
	}
	locators := map[string]string{"FIXTURE_PANE": "fixture_1", "OUTER_PANE": "outer_1"}
	lookup := func(key string) (string, bool) { value, ok := locators[key]; return value, ok }
	self, parent := os.Getpid(), os.Getppid()
	pane := func(id string, pid int) any {
		return driverprotocol.CallerResponse{Pane: &driverprotocol.CallerPane{ID: id, Socket: discoverySocket, ShellPID: uint64(pid)}}
	}
	for _, row := range []struct {
		name           string
		fixture, outer any
		want           string
		ok             bool
	}{
		{"the inner pane is nearer", pane("fixture_1", self), pane("outer_1", parent), "fixture", true},
		{"the other pane is nearer", pane("fixture_1", parent), pane("outer_1", self), "outer", true},
		{"one host has no pane", driverprotocol.CallerResponse{}, pane("outer_1", self), "outer", true},
		{"both claim one process", pane("fixture_1", self), pane("outer_1", self), "", false},
		{"one driver fails", nil, pane("outer_1", self), "", false},
	} {
		for _, order := range [][]driverRecord{{inner, outer}, {outer, inner}} {
			t.Run(row.name+"/"+order[0].Name+" first", func(t *testing.T) {
				version := uint8(1)
				if err := userstate.ApprovePrograms(t.Context(), root, inner.program(), outer.program()); err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(driverRegistry{Version: &version, Drivers: order})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root.Dir, "drivers.json"), data, 0600); err != nil {
					t.Fatal(err)
				}
				runner := externalRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
					answer := row.fixture
					switch {
					case slices.Contains(spec.Args, inner.Path):
					case slices.Contains(spec.Args, outer.Path):
						answer = row.outer
					default: // the ancestry reads its real processes
						return process.Runner{}.Run(ctx, spec)
					}
					if answer == nil {
						return ports.Bounded{}, errors.New("driver failed")
					}
					return fixtureHostAnswer(t, answer), nil
				})
				name, ok := ReadExternalApprovals(root).HookCallerName(t.Context(), runner, self, lookup)
				if ok != row.ok || ok && name != row.want {
					t.Fatalf("HookCallerName = %q, %t; want %q, %t", name, ok, row.want, row.ok)
				}
			})
		}
	}
}

func TestHostStatusSkipsUnsupportedAndUnapprovedDrivers(t *testing.T) {
	root, entry := fixtureDriverApproval(t)
	runner := externalRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("called a driver without an approved host-status operation")
		return ports.Bounded{}, nil
	})
	for _, expected := range []string{"ok", "unapproved"} {
		probes, err := HostStatusProbes(root)
		if err != nil || len(probes) == 0 || probes[0].Title != entry.Name {
			t.Fatalf("host inventory: %v", err)
		}
		state, _, err := probes[0].Read(t.Context(), runner)
		if err == nil || state != expected {
			t.Fatalf("want %s with no status, got %s: %v", expected, state, err)
		}
		if expected == "ok" {
			if err := userstate.ForgetProgram(t.Context(), root, userstate.Driver, entry.Name); err != nil {
				t.Fatal(err)
			}
		}
	}
}
