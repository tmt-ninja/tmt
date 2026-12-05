//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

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

func TestEnsureServerIDForPaneReadsBackOnlyCompletedWrites(t *testing.T) {
	pane := ports.PaneRef{Server: "/private-test/socket", PaneID: "%1"}
	frozen := PaneSnapshot{
		Pane:    pane,
		Server:  core.ServerEvidence{Host: "tmux", Socket: pane.Server, PID: 101, StartTime: "1700000000"},
		Process: core.ProcessIncarnation{PID: 102, StartIdentity: "pane-start"},
	}
	for _, tc := range []struct {
		name, readback string
		write          ports.Bounded
		err            error
		want           string
		wantReads      int
		existingCaller bool
	}{
		{name: "conditional write wins", readback: testServerID, want: testServerID, wantReads: 2},
		{name: "completed concurrent winner", write: ports.Bounded{ExitCode: 1}, readback: testServerID, want: testServerID, wantReads: 2},
		{name: "existing guarded caller keeps completed error", write: ports.Bounded{ExitCode: 1}, readback: testServerID, wantReads: 1, existingCaller: true},
		{name: "completed error without a valid winner", write: ports.Bounded{ExitCode: 1}, readback: "invalid", wantReads: 2},
		{name: "guard observes drift", write: ports.Bounded{Stdout: []byte("TMT_GO_GUARD_CHANGED\n")}, wantReads: 1},
		{name: "cleanup unconfirmed", err: process.ErrChildCleanupUnconfirmed, wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads, writes := 0, 0
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if len(spec.Args) < 4 || !slices.Equal(spec.Args[:3], []string{"-u", "-S", pane.Server}) {
					t.Fatalf("operation left the explicit socket: %q", spec.Args)
				}
				switch spec.Args[3] {
				case "show-options":
					reads++
					if reads == 1 {
						return ports.Bounded{}, nil
					}
					return ports.Bounded{Stdout: []byte(tc.readback + "\n")}, nil
				case "if-shell":
					writes++
					if len(spec.Args) != 10 || spec.Args[6] != pane.PaneID ||
						!strings.HasPrefix(spec.Args[8], "set-option -s -o "+ServerIDOption+" ") {
						t.Fatalf("publication lost its conditional pane or unset-only option: %q", spec.Args)
					}
					return tc.write, tc.err
				default:
					t.Fatalf("unexpected command: %q", spec.Args)
					return ports.Bounded{}, nil
				}
			})}
			ensure := client.EnsureServerIDForPane
			if !tc.existingCaller {
				ensure = func(ctx context.Context, pane PaneSnapshot) (string, error) {
					return client.ensureServerIDForPane(ctx, pane, true)
				}
			}
			id, err := ensure(t.Context(), frozen)
			if id != tc.want || (err != nil) != (tc.want == "") || reads != tc.wantReads || writes != 1 {
				t.Fatalf("ID=%q err=%v reads=%d writes=%d, want %q and %d reads", id, err, reads, writes, tc.want, tc.wantReads)
			}
			if tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatalf("lost underlying process error: %v", err)
			}
		})
	}
}

func TestProbeBindingRejectsChangedSnapshot(t *testing.T) {
	pane := ports.PaneRef{Server: "/private-test/socket", PaneID: "%1"}
	calls := 0
	c := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		switch calls {
		case 1, 3:
			if len(spec.Args) < 7 || spec.Args[1] != "-S" || spec.Args[2] != pane.Server ||
				spec.Args[3] != "display-message" || spec.Args[6] != pane.PaneID {
				t.Fatalf("unexpected probe args: %q", spec.Args)
			}
			row := strings.Join([]string{pane.Server, testServerID, "101", "1700000000", pane.PaneID, strconv.Itoa(101 + calls), ""}, "\t")
			return ports.Bounded{Stdout: []byte(row + "\n")}, nil
		case 2:
			if spec.Path != "/bin/ps" || len(spec.Args) < 2 || spec.Args[1] != "102" {
				t.Fatalf("unexpected process probe: %q %q", spec.Path, spec.Args)
			}
			return ports.Bounded{Stdout: []byte("Sat Jan  1 00:00:00 2000 S\n")}, nil
		default:
			t.Fatalf("unexpected fourth command: %q", spec.Args)
			return ports.Bounded{}, nil
		}
	})}
	got, err := c.ProbeBinding(t.Context(), pane)
	if calls != 3 || err != nil || got.State != core.EndpointProbeUnknown {
		t.Fatalf("changed host snapshot: calls = %d, probe = %+v, err = %v", calls, got, err)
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
