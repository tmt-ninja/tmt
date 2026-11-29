//go:build darwin || linux

package tmux

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestObserveCommandDirectoryUsesExactMarkerAndWholePath(t *testing.T) {
	socket := "/private-test/command.sock"
	identity := core.Identity{ID: "member-id", Name: "Member", CanonicalName: "member"}
	server := core.ServerEvidence{Host: "tmux", ID: testServerID, Socket: socket, PID: 101, StartTime: "1700000000"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server, PaneID: "%7", PanePID: 102}
	cwd := "/" + strings.Repeat("folder/", 260) + "work"
	marker := fmt.Sprintf(`{"version":1,"globalIdentity":{"name":"Member","canonicalName":"member","identityId":"member-id","bindingId":"binding","serverId":"%s","panePid":102}}`, testServerID)
	for _, test := range []struct {
		name, marker string
		oldStart     *string
		allowed      bool
	}{
		{"exact", marker, nil, true},
		{"changed marker", strings.Replace(marker, `"binding"`, `"other"`, 1), nil, false},
		{"reused PID", marker, new("old-start"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			binding.PaneIncarnation = test.oldStart
			calls := 0
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				switch spec.Path {
				case "/fixture/tmux":
					want := []string{"-u", "-S", socket, "list-panes", "-a", "-f", "#{==:#{pane_id},%7}", "-F", commandDirectoryFormat}
					if !slices.Equal(spec.Args, want) {
						t.Fatalf("tmux invocation = %v", spec.Args)
					}
					row := strings.Join([]string{socket, testServerID, "101", "1700000000", "%7", "102", test.marker, cwd}, "\t") + "\n"
					return ports.Bounded{Stdout: []byte(row + row)}, nil
				case "/bin/ps":
					if !slices.Equal(spec.Args, []string{"-p", "102", "-o", "pid=,lstart=,stat="}) {
						t.Fatalf("process invocation = %v", spec.Args)
					}
					return ports.Bounded{Stdout: []byte("102 Sat Jan  1 00:00:00 2000 S\n")}, nil
				default:
					t.Fatalf("unknown probe = %s", spec.Path)
					return ports.Bounded{}, nil
				}
			})}
			got, start, err := client.ObserveCommandDirectory(t.Context(), identity, binding)
			if err != nil || calls != 2 || test.allowed && (got != cwd || start == "") || !test.allowed && (got != "" || start != "") {
				t.Fatalf("observed directory bytes = %d, incarnation = %q, calls = %d, error = %v", len(got), start, calls, err)
			}
		})
	}
}
