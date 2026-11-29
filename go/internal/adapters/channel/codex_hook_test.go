//go:build darwin || linux

package channel

import (
	"context"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestSharedCodexHookProvesExactGenerationThreadAndLiveAppServer(t *testing.T) {
	for _, tc := range []struct {
		name, wrong string
	}{
		{"exact", ""}, {"wrong generation", "generation"}, {"wrong thread", "thread"},
		{"caller outside app server", "ancestry"}, {"embedded process", "command"},
		{"reused app server PID", "server"}, {"reused owner PID", "owner"}, {"reused foreground PID", "foreground"},
		{"replacement pane", "pane"}, {"record replaced during proof", "replacement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := fixtureEnrollment(t)
			in.Binding.Server.ID = "40000000-0000-4000-8000-000000000001"
			in.Probe.Server = in.Binding.Server
			marker := in.Binding.Marker(in.Identity)
			in.Probe.Panes[0].Marker = &marker
			foreground := core.ProcessIncarnation{PID: 3210, StartIdentity: testStart}
			in.Binding.Session = core.BindingSessionState{RuntimeState: "running", LaunchOwner: &in.LaunchOwner,
				Runtime: &foreground, ProviderSessionID: new(fixtureCodexThread)}
			record := newCodexRecord(in.Identity, in.Binding, in.LaunchOwner)
			record.Foreground = codexForeground{State: "known", Process: new(storedProcess(foreground))}
			record.Ready = &codexReady{Server: processRecord{PID: 65, Start: testStart}, Port: 8123, Thread: fixtureCodexThread}
			dir, err := openCodexDir(in.Root, true)
			if err != nil {
				t.Fatal(err)
			}
			defer dir.close()
			if err := dir.writeCodex(record); err != nil {
				t.Fatal(err)
			}
			scope := CodexHookScope{record.BindingID, record.Generation}
			thread := fixtureCodexThread
			switch tc.wrong {
			case "generation":
				scope.generation = launchGeneration()
			case "thread":
				thread = "60000000-0000-4000-8000-000000000099"
			case "pane":
				in.Probe.Panes[0].Incarnation = new("different")
			}
			lease, err := FindCodexHookLease(t.Context(), in.Root, scope, thread, false)
			if tc.wrong == "generation" || tc.wrong == "thread" {
				if lease != nil || err != nil {
					t.Fatalf("wrong scope = %+v, %v", lease != nil, err)
				}
				return
			}
			if lease == nil || err != nil || lease.IdentityID() != in.Identity.ID {
				t.Fatalf("read lease: %v, %v", lease != nil, err)
			}
			replaced := false
			observer := runtime.Observer{Process: codexDeliveryProcessFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				var stdout string
				if spec.Args[0] == "-A" {
					stdout = "66 65 callback\n65 1 /fixture/codex\n1 0 init"
					if tc.wrong == "ancestry" {
						stdout = "66 1 callback\n1 0 init"
					}
				} else {
					switch spec.Args[3] {
					case "comm=":
						stdout = "/fixture/codex"
					case "args=":
						stdout = "/fixture/codex app-server"
						if tc.wrong == "command" {
							stdout = "/fixture/codex --no-daemon"
						}
					default:
						stdout = strings.TrimPrefix(testStart, "ps-v1:") + " S"
						if tc.wrong == "server" && spec.Args[1] == "65" ||
							tc.wrong == "owner" && spec.Args[1] == "4321" ||
							tc.wrong == "foreground" && spec.Args[1] == "3210" {
							stdout = "Sun Jan 2 00:00:00 2000 S"
						}
						if tc.wrong == "replacement" && !replaced {
							record.Generation = launchGeneration()
							if err := dir.writeCodex(record); err != nil {
								t.Fatal(err)
							}
							replaced = true
						}
					}
				}
				return ports.Bounded{Stdout: []byte(stdout)}, nil
			})}
			proved, err := lease.Prove(t.Context(), in.Identity, in.Binding, in.Probe, observer, 66)
			if err != nil || proved != (tc.wrong == "") {
				t.Fatalf("shared proof = %t, %v", proved, err)
			}
		})
	}
}
