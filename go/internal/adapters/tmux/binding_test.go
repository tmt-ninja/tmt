//go:build darwin || linux

package tmux

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const testServerID = "3fa85f64-5717-4562-b3fc-2c963f66afa6"

func TestBindingBadgeRestoresOnlyItsExactPaneBorder(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	pane := ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))}
	if _, err := client.EnsureServerID(t.Context(), pane.Server); err != nil {
		t.Fatal(err)
	}
	probe, err := client.ProbeBinding(t.Context(), pane)
	if err != nil || len(probe.Panes) != 1 {
		t.Fatalf("pane probe = %+v (%v)", probe, err)
	}
	identity := core.Identity{ID: "member-id", Name: "Named", CanonicalName: "named"}
	binding := core.Binding{ID: "member-binding", IdentityID: identity.ID, Server: probe.Server,
		PaneID: pane.PaneID, PanePID: probe.Panes[0].PID, PaneIncarnation: probe.Panes[0].Incarnation}
	if ok, err := client.PublishBinding(t.Context(), binding, identity); err != nil || !ok {
		t.Fatalf("binding published = %t (%v)", ok, err)
	}
	read := func(scope, option string) string {
		return strings.TrimSuffix(server.Run("show-options", scope, "-qv", "-t", pane.PaneID, option), "\n")
	}
	server.Run("set-option", "-w", "-t", pane.PaneID, badgeBorder, "window theme #{pane_index}")
	format := badgeBorderPart + "window theme #{pane_index}"
	server.Run("set-option", "-w", "-t", pane.PaneID, "pane-border-status", "off")
	if hint, err := client.RefreshBindingBadge(t.Context(), binding, identity, true, true); err != nil || !hint {
		t.Fatalf("explicit badge with borders off: hint=%t (%v)", hint, err)
	}
	if badge := read("-p", BadgeOption); badge != "Named (tmt)" {
		t.Fatalf("pane badge = %q", badge)
	}
	if local := read("-p", badgeBorder); local != format || read("-p", badgeBorderOwner) != format ||
		read("-w", badgeBorder) != "window theme #{pane_index}" {
		t.Fatalf("pane inherited format was not composed safely: %q (owner %q)", local, read("-p", badgeBorderOwner))
	}
	if hint, err := client.RefreshBindingBadge(t.Context(), binding, identity, false, true); err != nil || hint {
		t.Fatalf("disabled badge: hint=%t (%v)", hint, err)
	}
	if read("-p", BadgeOption) != "" || read("-p", badgeBorder) != "" || read("-p", badgeBorderOwner) != "" ||
		read("-pA", badgeBorder) != "window theme #{pane_index}" {
		t.Fatal("badge disable did not restore inheritance")
	}
	if hint, err := client.RefreshBindingBadge(t.Context(), binding, identity, true, false); err != nil || hint {
		t.Fatalf("ordinary refresh: hint=%t (%v)", hint, err)
	}
	server.Run("set-option", "-p", "-t", pane.PaneID, badgeBorder, "user override")
	if ok, err := client.ClearBinding(t.Context(), binding, identity); err != nil || !ok {
		t.Fatalf("marker cleared = %t (%v)", ok, err)
	}
	if err := client.ClearBindingBadge(t.Context(), binding, identity); err != nil {
		t.Fatal(err)
	}
	if badge, local := read("-p", BadgeOption), read("-p", badgeBorder); badge != "" || local != "user override" {
		t.Fatalf("ended badge = %q, user override = %q", badge, local)
	}

	replacement := binding
	replacement.ID = "replacement-binding"
	replacement.Session.RuntimeState = "running"
	if ok, err := client.PublishBinding(t.Context(), replacement, identity); err != nil || !ok {
		t.Fatalf("replacement published = %t (%v)", ok, err)
	}
	server.Run("set-option", "-w", "-t", pane.PaneID, "pane-border-status", "top")
	if hint, err := client.RefreshBindingBadge(t.Context(), replacement, identity, true, true); err != nil || hint {
		t.Fatalf("visible pane border: hint=%t (%v)", hint, err)
	}
	if err := client.ClearBindingBadge(t.Context(), binding, identity); err != nil {
		t.Fatal(err)
	}
	want := "#[push-default]#[fg=green]●#[default]#[pop-default] Named (tmt)"
	if badge, local := read("-p", BadgeOption), read("-p", badgeBorder); badge != want || local != "user override" {
		t.Fatalf("replacement badge = %q, user override = %q", badge, local)
	}
}

func TestPublishBindingKeepsNativeMetadataOnPrivateServer(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	pane := ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))}
	otherNamespace := "@tmt."
	if flavor.NativeCompatible {
		otherNamespace = "@tmt-go."
	}
	nativeServer, nativePane := otherNamespace+"server-id", otherNamespace+"agent"
	const nativeMarker = `{"version":1,"native":"preset sentinel"}`
	server.Run("set-option", "-s", nativeServer, testServerID)
	server.Run("set-option", "-p", "-t", pane.PaneID, nativePane, nativeMarker)

	got, err := client.ProbeBinding(t.Context(), pane)
	if err != nil || got.State != core.EndpointProbeUnknown {
		t.Fatalf("native-only server probe = %+v, %v", got, err)
	}
	goID, err := client.EnsureServerID(t.Context(), pane.Server)
	if err != nil || !serverID(goID) || goID == testServerID {
		t.Fatalf("Go server ID = %q, %v", goID, err)
	}
	if again, err := client.EnsureServerID(t.Context(), pane.Server); err != nil || again != goID {
		t.Fatalf("repeat Go server ID = %q, %v", again, err)
	}
	got, err = client.ProbeBinding(t.Context(), pane)
	if err != nil || got.State != core.EndpointProbeLive || got.Server.Socket != pane.Server ||
		got.Server.ID != goID || got.Server.PID == 0 || got.Server.StartTime == "" ||
		len(got.Panes) != 1 || got.Panes[0].ID != pane.PaneID || got.Panes[0].Incarnation == nil || got.Panes[0].Marker != nil {
		t.Fatalf("unbound pane probe = %+v, %v", got, err)
	}

	observed := got.Panes[0]
	t.Setenv("TMUX", "/invalid/ambient/socket,1,0")
	t.Setenv("TMUX_PANE", "%9999")
	identity := core.Identity{ID: "identity", Name: "member", CanonicalName: "member"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: got.Server,
		PaneID: pane.PaneID, PanePID: observed.PID, PaneIncarnation: observed.Incarnation}
	legacy := `{"version":1,"globalIdentity":{"name":"Legacy","canonicalName":"legacy"},"legacyBreadcrumb":"yes"}`
	server.Run("set-option", "-p", "-t", pane.PaneID, AgentOption, legacy)
	if got, err := client.LegacyBindingMarker(t.Context(), pane); err != nil || got != legacy {
		t.Fatalf("legacy option = %q (%v)", got, err)
	}
	if published, err := client.PublishBinding(t.Context(), binding, identity); err != nil || published {
		t.Fatalf("ordinary publication acquired legacy metadata: %t (%v)", published, err)
	}
	changedLegacy := strings.Replace(legacy, "yes", "changed", 1)
	server.Run("set-option", "-p", "-t", pane.PaneID, AgentOption, changedLegacy)
	if published, err := client.PublishBindingReplacingLegacy(t.Context(), binding, identity, legacy); err != nil || published {
		t.Fatalf("publication acquired changed legacy metadata: %t (%v)", published, err)
	}
	if got := strings.TrimSuffix(server.Run("show-options", "-p", "-t", pane.PaneID, "-v", AgentOption), "\n"); got != changedLegacy {
		t.Fatalf("refused publication changed raw option: %q", got)
	}
	if published, err := client.PublishBindingReplacingLegacy(t.Context(), binding, identity, changedLegacy); err != nil || !published {
		t.Fatalf("explicit legacy publication = %t (%v)", published, err)
	}
	if got := server.Run("show-options", "-p", "-t", pane.PaneID, "-v", AgentOption); !strings.Contains(got, `"legacyBreadcrumb":"changed"`) {
		t.Fatalf("publication dropped unrelated pane metadata: %q", got)
	}
	server.Run("set-option", "-u", "-p", "-t", pane.PaneID, AgentOption)
	for range 2 {
		if published, err := client.PublishBinding(t.Context(), binding, identity); err != nil || !published {
			t.Fatalf("PublishBinding = %v, %v", published, err)
		}
	}

	foreign := binding
	foreign.ID = "foreign-binding"
	if published, err := client.PublishBinding(t.Context(), foreign, identity); err != nil || published {
		t.Fatalf("foreign PublishBinding = %v, %v", published, err)
	}
	got, err = client.ProbeBinding(t.Context(), pane)
	if err != nil || len(got.Panes) != 1 {
		t.Fatalf("marked pane probe = %+v, %v", got, err)
	}
	if state, _ := core.EvaluateBinding(identity, &binding, got); state != core.BindingActive {
		t.Fatalf("EvaluateBinding = %v, probe = %+v", state, got)
	}
	raw := strings.TrimSpace(server.Run("show-options", "-p", "-t", pane.PaneID, "-v", AgentOption))
	withField := strings.TrimSuffix(raw, "}") + `,"retained":{"value":"#;,"}}`
	server.Run("set-option", "-p", "-t", pane.PaneID, AgentOption, withField)
	if cleared, err := client.ClearBinding(t.Context(), foreign, identity); err != nil || cleared {
		t.Fatalf("foreign ClearBinding = %t, %v", cleared, err)
	}
	if cleared, err := client.ClearBinding(t.Context(), binding, identity); err != nil || !cleared {
		t.Fatalf("ClearBinding = %t, %v", cleared, err)
	}
	after := server.Run("show-options", "-p", "-t", pane.PaneID, "-v", AgentOption)
	document := uniqueObject([]byte(after))
	if document["globalIdentity"] != nil || string(document["version"]) != "1" ||
		string(document["retained"]) != `{"value":"#;,"}` {
		t.Fatalf("clearing changed unrelated Go metadata: %q", after)
	}
	if cleared, err := client.ClearBinding(t.Context(), binding, identity); err != nil || cleared {
		t.Fatalf("repeat ClearBinding = %t, %v", cleared, err)
	}
	if native := server.Run("show-options", "-p", "-t", pane.PaneID, "-v", nativePane); native != nativeMarker+"\n" {
		t.Fatalf("native pane marker changed: %q", native)
	}
	if native := server.Run("show-options", "-s", "-v", nativeServer); native != testServerID+"\n" {
		t.Fatalf("native server ID changed: %q", native)
	}
	wrong, _ := client.ProbeBinding(t.Context(), ports.PaneRef{Server: pane.Server, PaneID: "%9999"})
	if wrong.State != core.EndpointProbeUnknown {
		t.Fatalf("missing exact pane proved a binding: %+v", wrong)
	}
}

func TestSnapshotServerIDReadsBackCompletedInitialization(t *testing.T) {
	for _, tc := range []struct {
		name        string
		existing    string
		setExit     int
		setErr      error
		readback    string
		readbackErr error
		denied      bool
		want        string
		wantErr     error
		calls       int
	}{
		{name: "existing", existing: testServerID, want: testServerID, calls: 1},
		{name: "set succeeded", readback: testServerID, want: testServerID, calls: 3},
		{name: "concurrent winner", setExit: 1, readback: testServerID, want: testServerID, calls: 3},
		{name: "invalid after success", readback: "invalid", calls: 3},
		{name: "invalid after refusal", setExit: 1, readback: "invalid", calls: 3},
		{name: "readback timed out", setExit: 1, readbackErr: context.DeadlineExceeded, wantErr: context.DeadlineExceeded, calls: 3},
		{name: "set timed out", setErr: context.DeadlineExceeded, wantErr: context.DeadlineExceeded, calls: 2},
		{name: "could not spawn", setErr: process.ErrChildNotStarted, wantErr: process.ErrChildNotStarted, calls: 2},
		{name: "output limit", setErr: process.ErrOutputLimit, wantErr: process.ErrOutputLimit, calls: 2},
		{name: "cleanup unconfirmed", setExit: 1, setErr: process.ErrChildCleanupUnconfirmed, wantErr: process.ErrChildCleanupUnconfirmed, calls: 2},
		{name: "signal", setExit: -1, calls: 2},
		{name: "socket permission denied", setExit: 1, denied: true, calls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "tmt-sid-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			socket := filepath.Join(dir, "s")
			if tc.denied {
				if os.Geteuid() == 0 {
					t.Fatal("the private socket permission fixture requires a non-root effective UID")
				}
				listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = listener.Close() })
				if err := os.Chmod(socket, 0); err != nil {
					t.Fatal(err)
				}
				refuseDial := func(context.Context, string, string) (net.Conn, error) {
					t.Fatal("socket write denial must be confirmed before dialing")
					return nil, nil
				}
				if !confirmSocketPermissionDeniedWithDial(t.Context(), socket, refuseDial) {
					t.Fatal("private socket write denial was not confirmed")
				}
			}
			read := []string{"-u", "-S", socket, "show-options", "-s", "-q", "-v", ServerIDOption}
			set := []string{"-u", "-S", socket, "set-option", "-s", "-o", ServerIDOption}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			calls := 0
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if got, _ := ctx.Deadline(); got != deadline {
					t.Fatalf("tmux call changed the deadline: %v, want %v", got, deadline)
				}
				switch calls {
				case 1, 3:
					if !slices.Equal(spec.Args, read) {
						t.Fatalf("read args = %q, want %q", spec.Args, read)
					}
					if calls == 3 {
						return ports.Bounded{Stdout: []byte(tc.readback + "\n")}, tc.readbackErr
					}
					if tc.existing != "" {
						return ports.Bounded{Stdout: []byte(tc.existing + "\n")}, nil
					}
					return ports.Bounded{}, nil
				case 2:
					if len(spec.Args) != len(set)+1 || !slices.Equal(spec.Args[:len(set)], set) || !serverID(spec.Args[len(set)]) {
						t.Fatalf("set args = %q, want %q and a UUID", spec.Args, set)
					}
					diagnostic := "already set"
					if tc.denied {
						diagnostic = "error connecting to " + socket + " (Permission denied)"
					}
					return ports.Bounded{ExitCode: tc.setExit, Stderr: []byte(diagnostic)}, tc.setErr
				default:
					t.Fatalf("unexpected tmux call %q", spec.Args)
					return ports.Bounded{}, nil
				}
			})}
			// The bind's entry and the pane snapshot share this rule.
			got, err := client.EnsureServerID(ctx, socket)
			if got != tc.want || (err == nil) != (tc.want != "") || tc.wantErr != nil && !errors.Is(err, tc.wantErr) || calls != tc.calls {
				t.Fatalf("server identity = %q, %v, %d calls; want %q, %v, %d calls", got, err, calls, tc.want, tc.wantErr, tc.calls)
			}
		})
	}
}

func TestProbeBindingReadsThePaneOnceLikeNativeProbe(t *testing.T) {
	pane := ports.PaneRef{Server: "/private-test/socket", PaneID: "%1"}
	calls := 0
	c := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		switch calls {
		case 1:
			// Native tmux/mod.rs probe: one list-panes scoped to the pane.
			if len(spec.Args) < 8 || spec.Args[1] != "-S" || spec.Args[2] != pane.Server ||
				spec.Args[3] != "list-panes" || spec.Args[4] != "-a" || spec.Args[5] != "-f" ||
				spec.Args[6] != "#{==:#{pane_id},"+pane.PaneID+"}" {
				t.Fatalf("unexpected probe args: %q", spec.Args)
			}
			row := strings.Join([]string{pane.Server, testServerID, "101", "1700000000", pane.PaneID, "102", ""}, "\t")
			return ports.Bounded{Stdout: []byte(row + "\n")}, nil
		case 2:
			if spec.Path != "/bin/ps" || len(spec.Args) < 2 || spec.Args[1] != "102" {
				t.Fatalf("unexpected process probe: %q %q", spec.Path, spec.Args)
			}
			return ports.Bounded{Stdout: []byte("Sat Jan  1 00:00:00 2000 S\n")}, nil
		default:
			t.Fatalf("unexpected third command: %q", spec.Args)
			return ports.Bounded{}, nil
		}
	})}
	got, err := c.ProbeBinding(t.Context(), pane)
	if calls != 2 || err != nil || got.State != core.EndpointProbeLive || len(got.Panes) != 1 || got.Panes[0].Incarnation == nil {
		t.Fatalf("probe: calls = %d, probe = %+v, err = %v", calls, got, err)
	}
}

func TestBindingRowDistinguishesEmptyAndMalformedMarker(t *testing.T) {
	const socket = "/private-test/socket"
	valid := `{"version":1,"globalIdentity":{"name":"member","canonicalName":"member","identityId":"i","bindingId":"b","serverId":"s","panePid":102}}`
	for _, tc := range []struct {
		name, marker  string
		empty, parsed bool
	}{
		{name: "empty", empty: true},
		{name: "malformed", marker: "{broken"},
		{name: "whitespace", marker: " "},
		{name: "valid", marker: valid, parsed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, pane, ok := parseBindingRow([]string{socket, testServerID, "101", "1700000000", "%1", "102", tc.marker}, socket)
			if !ok || pane.MarkerEmpty != tc.empty || (pane.Marker != nil) != tc.parsed {
				t.Fatalf("parsed pane = %+v, ok = %v", pane, ok)
			}
		})
	}
}

// Native tmux/binding.rs:85, :370 and metadata.rs:5 read pane metadata through
// json_document::parse: a whole number written as a float or with an exponent
// is that integer; a fraction or a value outside binary64 is no marker.
func TestBindingMarkerReadsNumbersAsJavaScriptDoesLikeNative(t *testing.T) {
	marker := `{"name":"member","canonicalName":"member","identityId":"i","bindingId":"b","serverId":"s","panePid":10}`
	plain := bindingMarker(`{"version":1,"globalIdentity":` + marker + `}`)
	if plain == nil {
		t.Fatal("plain marker refused")
	}
	for _, input := range []string{
		`{"version":1.0,"globalIdentity":` + marker + `}`,
		`{"version":1e0,"globalIdentity":` + strings.Replace(marker, `"panePid":10`, `"panePid":1e1`, 1) + `}`,
		`{"version":1,"globalIdentity":` + strings.Replace(marker, `"panePid":10`, `"panePid":10.0`, 1) + `}`,
	} {
		if got := bindingMarker(input); got == nil || *got != *plain {
			t.Errorf("bindingMarker(%s) = %+v, want %+v", input, got, plain)
		}
	}
	for _, input := range []string{
		`{"version":1.5,"globalIdentity":` + marker + `}`,
		`{"version":1e400,"globalIdentity":` + marker + `}`,
		`{"version":1,"globalIdentity":` + strings.Replace(marker, `"panePid":10`, `"panePid":10.5`, 1) + `}`,
		`{"version":1,"globalIdentity":` + strings.Replace(marker, `"panePid":10`, `"panePid":-1e1`, 1) + `}`,
		`{"version":1,"globalIdentity":` + strings.Replace(marker, `"panePid":10`, `"panePid":9007199254740993`, 1) + `}`,
		// Trailing text after the document is not hidden by the number pass.
		`{"version":1.0,"globalIdentity":` + marker + `}!`,
		`{"version":1.0,"globalIdentity":` + marker + `} tru`,
	} {
		if got := bindingMarker(input); got != nil {
			t.Errorf("bindingMarker(%s) = %+v, want none", input, got)
		}
	}
}

func TestBindingMarkerRejectsAmbiguousJSON(t *testing.T) {
	marker := `{"name":"member","canonicalName":"member","identityId":"i","bindingId":"b","serverId":"s","panePid":10}`
	if got := bindingMarker(`{"version":1,"globalIdentity":` + marker + `}`); got == nil || got.PanePID != 10 {
		t.Fatalf("valid marker = %+v", got)
	}
	for _, input := range []string{
		`{"version":1,"version":1,"globalIdentity":` + marker + `}`,
		`{"version":1,"globalIdentity":` + strings.Replace(marker, `"panePid":10`, `"panePid":7,"panePid":10`, 1) + `}`,
		`{"version":1,"globalIdentity":` + marker + `}{}`,
		`{"version":1,"GlobalIdentity":` + marker + `}`,
	} {
		if got := bindingMarker(input); got != nil {
			t.Errorf("admitted ambiguous marker: %+v", got)
		}
	}
}

// Native probes filter to the recorded pane IDs and re-read only the server
// when every selected pane is absent.
func TestProbeBindingsScopesPrivateInventoryAndProvesSelectedAbsence(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	other := strings.TrimSpace(server.Run("split-window", "-d", "-P", "-F", "#{pane_id}"))
	if other == pane || !validPane(other) {
		t.Fatalf("private fixture panes: %q, %q", pane, other)
	}
	if _, err := client.EnsureServerID(t.Context(), server.Socket); err != nil {
		t.Fatal(err)
	}
	fresh, err := client.ProbeBinding(t.Context(), ports.PaneRef{Server: server.Socket, PaneID: pane})
	if err != nil || fresh.State != core.EndpointProbeLive {
		t.Fatalf("fixture probe = %+v, %v", fresh, err)
	}
	identity := core.Identity{ID: "identity", Name: "member", CanonicalName: "member"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: fresh.Server,
		PaneID: pane, PanePID: fresh.Panes[0].PID, PaneIncarnation: fresh.Panes[0].Incarnation}
	if published, err := client.PublishBinding(t.Context(), binding, identity); !published || err != nil {
		t.Fatalf("fixture marker = %t, %v", published, err)
	}
	const absent = "%99999999"
	probe, err := client.ProbeBindings(t.Context(), fresh.Server, []string{absent, pane, pane})
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 ||
		probe.Panes[0].ID != pane || probe.Panes[0].Incarnation == nil {
		t.Fatalf("scoped inventory = %+v, %v", probe, err)
	}
	if got, _ := core.EvaluateBinding(identity, &binding, probe); got != core.BindingActive {
		t.Fatalf("scoped marker and start prove %v", got)
	}
	probe, err = client.ProbeBindings(t.Context(), fresh.Server, []string{absent})
	if err != nil || probe.State != core.EndpointProbeLive || probe.Server != fresh.Server || len(probe.Panes) != 0 {
		t.Fatalf("all selected panes absent = %+v, %v", probe, err)
	}
	binding.PaneID = absent
	if got, _ := core.EvaluateBinding(identity, &binding, probe); got != core.BindingEndpointLost {
		t.Fatalf("complete absence proves %v", got)
	}
}

func TestProbeBindingsKeepsIncompleteInventoryUnknown(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "private.sock")
	pid := strconv.Itoa(os.Getpid())
	recorded := core.ServerEvidence{Host: "tmux", Socket: socket, ID: testServerID, PID: uint64(os.Getpid()), StartTime: "100"}
	row := strings.Join([]string{socket, testServerID, pid, "100", "%7", pid, ""}, "\t") + "\n"
	for _, tc := range []struct {
		name, text string
		paneIDs    []string
		calls      int
	}{
		{"malformed selected pane", "invalid\n", []string{"%7"}, 1},
		{"unrequested row", row, []string{"%8"}, 1},
		{"conflicting linked rows", row + strings.Replace(row, "\t%7\t"+pid, "\t%7\t89", 1), []string{"%7"}, 1},
		{"missing process evidence", row + row, []string{"%7"}, 2},
		{"invalid scope", "", []string{"%7", "%8,1"}, 0},
		{"oversized scope", "", make([]string, bindingScopeLimit+1), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if calls == 1 && spec.Path == "/fixture/tmux" {
					if strings.Join(spec.Args[:7], " ") != "-u -S "+socket+" list-panes -a -f #{==:#{pane_id},"+tc.paneIDs[0]+"}" {
						t.Fatalf("inventory args = %q", spec.Args)
					}
					return ports.Bounded{Stdout: []byte(tc.text)}, nil
				}
				if spec.Path == "/bin/ps" {
					return ports.Bounded{ExitCode: 1}, nil
				}
				t.Fatalf("unexpected probe %s %q", spec.Path, spec.Args)
				return ports.Bounded{}, nil
			})}
			got, err := client.ProbeBindings(t.Context(), recorded, tc.paneIDs)
			if err != nil || got.State != core.EndpointProbeUnknown || calls != tc.calls {
				t.Fatalf("incomplete probe = %+v, %v with %d calls, want %d", got, err, calls, tc.calls)
			}
		})
	}
}

func TestFormatEqualEncodesLiteralHashes(t *testing.T) {
	for _, tc := range []struct{ key, value, want string }{
		{"pane_id", "%42", "#{==:#{pane_id},%42}"},
		{"pane-border-format", "#[align=left]#{pane_index}",
			"#{==:#{pane-border-format},#{a:35}[align=left]#{a:35}{pane_index#}}"},
		{"marker", "#[fg=red],}", "#{==:#{marker},#{a:35}[fg=red]#,#}}"},
	} {
		if got := formatEqual(tc.key, tc.value); got != tc.want {
			t.Errorf("formatEqual(%q, %q) = %q, want %q", tc.key, tc.value, got, tc.want)
		}
	}
}

// TestScopedBindingRowsCarryPaneDetails pins ProbeBindingsWithPanes's one
// query (native list_presence probe): linked appearances agree on the binding
// half and the attached appearance's details win; invalid details drop the
// details, never the probe; a disagreeing binding half proves nothing.
func TestScopedBindingRowsCarryPaneDetails(t *testing.T) {
	const socket, server = "/tmp/tmt-test/default", "11111111-1111-4111-8111-111111111111"
	row := func(pane, pid, session, window, attached, active string) string {
		// Plain values need no escaping in the tab-separated fields form.
		return strings.Join([]string{socket, server, "42", "1700000000", pane, pid, "",
			session, window, "claude", "/work space", active, attached, "0"}, "\t")
	}
	scope := map[string]bool{"%1": true, "%2": true}
	text := row("%1", "100", "linked", "3", "0", "0") + "\n" + row("%1", "100", "main", "1", "1", "1") + "\n" +
		row("%2", "200", "main", "2", "1", "0") + "\n"
	probe, details := parseScopedBindingRows(text, socket, scope, true)
	if probe.State != core.EndpointProbeLive || len(probe.Panes) != 2 || len(details) != 2 {
		t.Fatalf("probe %+v details %+v", probe, details)
	}
	if got := details["%1"]; got.Session != "main" || got.Window != "1" || !got.Active || got.CurrentDir != "/work space" ||
		got.Command != "claude" || got.PID != 100 || got.Pane.Server != socket {
		t.Fatalf("linked pane details = %+v, want the attached main appearance", got)
	}
	plain, _ := parseScopedBindingRows(text, socket, scope, false)
	if plain.State != core.EndpointProbeUnknown {
		t.Fatalf("a plain parse of detail rows = %+v", plain)
	}
	invalid := row("%1", "100", "main", "x", "1", "1") + "\n"
	if probe, details := parseScopedBindingRows(invalid, socket, scope, true); probe.State != core.EndpointProbeLive || details != nil {
		t.Fatalf("invalid details: probe %+v details %+v", probe, details)
	}
	conflict := row("%1", "100", "main", "1", "1", "1") + "\n" + row("%1", "101", "linked", "3", "0", "0") + "\n"
	if probe, details := parseScopedBindingRows(conflict, socket, scope, true); probe.State == core.EndpointProbeLive || details != nil {
		t.Fatalf("conflicting binding halves: probe %+v details %+v", probe, details)
	}
}

// Two first commands on one server (native ensure_server_id_on,
// tmux/mod.rs:454-506): both read no ID, one set-only-if-unset wins, and the
// loser adopts the winner's ID after its readback instead of failing the
// command it serves (the bind of 'run --channel' in claude-channel.e2e's
// 'direct dispatch to an opted-in session').
func TestTwoFirstCommandsAgreeOnOneServerID(t *testing.T) {
	const socket = "/private-test/first-use/s"
	var mu sync.Mutex
	option, sets, refused := "", 0, 0
	// Bounded: a worker that fails before its first read must not leave its
	// peer waiting for it.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	bothRead := make(chan struct{})
	first := map[int]bool{}
	client := func(n int) Client {
		return Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			switch {
			case slices.Contains(spec.Args, "show-options"):
				mu.Lock()
				value, initial := option, !first[n]
				first[n] = true
				if initial && len(first) == 2 {
					close(bothRead)
				}
				mu.Unlock()
				if initial {
					// Neither sets before both have read no ID.
					select {
					case <-bothRead:
					case <-ctx.Done():
						return ports.Bounded{}, ctx.Err()
					}
				}
				if value == "" {
					return ports.Bounded{}, nil
				}
				return ports.Bounded{Stdout: []byte(value + "\n")}, nil
			case slices.Contains(spec.Args, "set-option") && slices.Contains(spec.Args, "-o"):
				mu.Lock()
				defer mu.Unlock()
				sets++
				if option != "" {
					refused++
					return ports.Bounded{ExitCode: 1, Stderr: []byte("already set: " + ServerIDOption)}, nil
				}
				option = spec.Args[len(spec.Args)-1]
				return ports.Bounded{}, nil
			}
			t.Errorf("unexpected tmux call %q", spec.Args)
			return ports.Bounded{}, errors.New("unexpected")
		})}
	}
	ids, errs := make([]string, 2), make([]error, 2)
	var done sync.WaitGroup
	for n := range 2 {
		done.Add(1)
		go func() {
			defer done.Done()
			ids[n], errs[n] = client(n).EnsureServerID(ctx, socket)
			if errs[n] != nil {
				// Release the peer at once instead of at the bound.
				cancel()
			}
		}()
	}
	done.Wait()
	if errs[0] != nil || errs[1] != nil || ids[0] != ids[1] || !serverID(ids[0]) || ids[0] != option {
		t.Fatalf("server IDs = %q, %q (%v, %v), stored %q", ids[0], ids[1], errs[0], errs[1], option)
	}
	if sets != 2 || refused != 1 {
		t.Fatalf("%d sets, %d refused: the race did not happen", sets, refused)
	}
}

// Only a missing socket or one that refuses connections proves its server
// gone; a denied, unanswered, live or non-socket path stays unknown (#7841).
func TestSocketServerGoneOnlyOnMissingOrRefusingSocket(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "tmt-gone-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	stale := filepath.Join(dir, "stale")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(dir, "live")
	liveListener, err := net.ListenUnix("unix", &net.UnixAddr{Name: live, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = liveListener.Close() })
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var dialer net.Dialer
	failing := func(err error) func(context.Context, string, string) (net.Conn, error) {
		return func(context.Context, string, string) (net.Conn, error) { return nil, err }
	}
	for _, tc := range []struct {
		name   string
		socket string
		dial   func(context.Context, string, string) (net.Conn, error)
		want   bool
	}{
		{name: "missing", socket: filepath.Join(dir, "missing"), dial: dialer.DialContext, want: true},
		{name: "refusing", socket: stale, dial: dialer.DialContext, want: true},
		{name: "live", socket: live, dial: dialer.DialContext},
		{name: "not a socket", socket: file, dial: dialer.DialContext},
		{name: "permission denied", socket: stale, dial: failing(os.ErrPermission)},
		{name: "timed out", socket: stale, dial: failing(context.DeadlineExceeded)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := socketServerGoneWithDial(t.Context(), tc.socket, tc.dial); got != tc.want {
				t.Fatalf("socketServerGone(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

// tmux gives up a format after about 100 ms and takes the filter as false, so a
// server that is held up for a moment leaves a living pane out, without an
// error (#9319). Only a list without a filter proves that a pane is gone.
func TestAPaneThatTheFilterLeftOutIsNotGone(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	other := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "cat"))
	client := Client{Path: path, Process: process.Runner{}}
	fresh, err := client.SnapshotPane(t.Context(), ports.PaneRef{Server: server.Socket, PaneID: pane})
	if err != nil {
		t.Fatal(err)
	}
	for name, left := range map[string][]string{"one of two": {pane}, "both": {pane, other}} {
		t.Run(name, func(t *testing.T) {
			busy := Client{Path: path, Process: runFunc(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				got, err := process.Runner{}.Run(ctx, spec)
				if !slices.Contains(spec.Args, "-f") {
					return got, err
				}
				var kept []byte
				for line := range bytes.Lines(got.Stdout) {
					if !slices.ContainsFunc(left, func(id string) bool { return bytes.Contains(line, []byte("\t"+id+"\t")) }) {
						kept = append(kept, line...)
					}
				}
				got.Stdout = kept
				return got, err
			})}
			probe, err := busy.ProbeBindings(t.Context(), fresh.Server, []string{pane, other})
			if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 2 {
				t.Fatalf("probe = %+v, %v; want both living panes", probe, err)
			}
		})
	}
	server.Run("kill-pane", "-t", other)
	probe, err := client.ProbeBindings(t.Context(), fresh.Server, []string{pane, other})
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 || probe.Panes[0].ID != pane {
		t.Fatalf("probe = %+v, %v; a closed pane is gone", probe, err)
	}
}
