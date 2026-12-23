//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestPrivateCallerDiscoveryUsesExactPaneWithoutMarkers(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	first := strings.TrimSpace(server.Run("display-message", "-p", "-t", "=t:", "#{pane_id}"))
	other := strings.TrimSpace(server.Run("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", first))
	pid := func(target, field string) uint64 {
		t.Helper()
		value := strings.TrimSpace(server.Run("display-message", "-p", "-t", target, field))
		result, err := strconv.ParseUint(value, 10, 31)
		if err != nil {
			t.Fatalf("private PID %q: %v", value, err)
		}
		return result
	}
	serverPID, panePID := pid(first, "#{pid}"), pid(first, "#{pane_pid}")
	client := Client{Path: path, Process: process.Runner{}}
	direct, err := client.DiscoverCaller(t.Context(), server.Socket, serverPID, first, 0)
	if err != nil || direct.Pane.PaneID != first || direct.Process.PID != panePID ||
		direct.Process.StartIdentity == "" || direct.ServerProcess.StartIdentity == "" || direct.Server.ID != "" || direct.Marker != nil {
		t.Fatalf("direct caller = %+v, %v", direct, err)
	}
	partial, err := client.DiscoverCaller(t.Context(), server.Socket, serverPID, "", int(panePID))
	if err != nil || partial.Pane != direct.Pane || partial.Process != direct.Process || partial.ServerProcess != direct.ServerProcess {
		t.Fatalf("partial caller = %+v, %v", partial, err)
	}
	if _, err := client.DiscoverCaller(t.Context(), server.Socket, serverPID+1, first, int(panePID)); err == nil {
		t.Fatal("wrong server PID accepted")
	}
	otherPane, err := client.DiscoverCaller(t.Context(), server.Socket, serverPID, "", int(pid(other, "#{pane_pid}")))
	if err != nil || otherPane.Pane.PaneID != other {
		t.Fatalf("other caller = %+v, %v", otherPane, err)
	}
	if text := server.Run("show-options", "-s", "-q", "-v", ServerIDOption); strings.TrimSpace(text) != "" {
		t.Fatal("caller lookup initialized a server ID")
	}
}

func TestCallerDiscoveryUsesOnlySelectedDefaultAndOneInventory(t *testing.T) {
	base := t.TempDir()
	t.Setenv("TMUX_TMPDIR", base)
	t.Setenv("TMUX", "/tmp/unusable,10,0")
	t.Setenv("TMUX_PANE", "%99")
	socket := filepath.Join(base, "named-private.sock")
	wireRow := func(pane, pid string) string {
		return strings.Join([]string{socket, "42", "1700000000", pane, pid, "0", "", ""}, "\t") + "\n"
	}
	for _, tc := range []struct {
		name, pane, rows string
		want             bool
	}{
		{"linked duplicate", "", wireRow("%1", "61") + wireRow("%1", "61"), true},
		{"ambiguous", "", wireRow("%1", "61") + wireRow("%2", "62"), false},
		{"pane only filters", "%2", wireRow("%1", "61") + wireRow("%2", "62"), true},
		{"mixed servers", "%2", wireRow("%1", "61") + strings.Replace(wireRow("%2", "62"), socket, "/other/socket", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/fixture/tmux" {
					calls = append(calls, "list-panes")
					if !slices.Equal(spec.Args, []string{"-u", "list-panes", "-a", "-F", callerFormat}) ||
						!slices.Contains(spec.Env, "TMUX_TMPDIR="+base) ||
						slices.ContainsFunc(spec.Env, func(entry string) bool {
							return strings.HasPrefix(entry, "TMUX=") || strings.HasPrefix(entry, "TMUX_PANE=")
						}) {
						t.Fatalf("default inventory carried unexpected arguments or environment: %v", spec.Args)
					}
					return ports.Bounded{Stdout: []byte(tc.rows)}, nil
				}
				if spec.Args[0] == "-A" {
					calls = append(calls, "ancestry")
					return ports.Bounded{Stdout: []byte("70 62 worker\n62 61 shell\n61 1 parent\n1 0 init\n")}, nil
				}
				calls = append(calls, "starts")
				var lines strings.Builder
				for pid := range strings.SplitSeq(spec.Args[1], ",") {
					lines.WriteString(pid + " Sat Jan 1 00:00:00 2000 S\n")
				}
				return ports.Bounded{Stdout: []byte(lines.String())}, nil
			})}
			got, err := client.DiscoverCaller(t.Context(), "", 0, tc.pane, 70)
			if (err == nil) != tc.want || tc.want && got.Pane.Server != socket {
				t.Fatalf("caller = %+v, %v", got, err)
			}
			want := []string{"ancestry", "list-panes"}
			if tc.want {
				want = append(want, "starts")
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("calls = %v, want %v", calls, want)
			}
		})
	}
}

func TestCompleteCallerClaimNeverFallsBackToAncestry(t *testing.T) {
	const socket = "/tmp/unit-only"
	row := strings.Join([]string{socket, "42", "1700000000", "%7", "60", "0", "", ""}, "\t") + "\n"
	for _, tc := range []struct {
		name, requested, response string
		pid                       uint64
		want                      []string
	}{
		{"matched", "%7", row, 42, []string{"display-message", "starts"}},
		{"wrong PID", "%7", row, 43, []string{"display-message"}},
		{"wrong pane", "%8", row, 42, []string{"display-message"}},
		{"malformed pane", "name", row, 42, nil},
		{"incomplete server identity", "%7", row, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/fixture/tmux" {
					calls = append(calls, spec.Args[3])
					if spec.MaxOut != 4096 || !slices.Equal(spec.Args[:7], []string{"-u", "-S", socket, "display-message", "-p", "-t", tc.requested}) {
						t.Fatalf("exact request = %+v", spec)
					}
					return ports.Bounded{Stdout: []byte(tc.response)}, nil
				}
				if spec.Args[0] != "-p" || spec.Args[1] != "42,60" {
					t.Fatalf("unexpected ancestry or process probe = %v", spec.Args)
				}
				calls = append(calls, "starts")
				return ports.Bounded{Stdout: []byte("42 Sat Jan 1 00:00:00 2000 S\n60 Sat Jan 1 00:00:00 2000 S\n")}, nil
			})}
			_, err := client.DiscoverCaller(t.Context(), socket, tc.pid, tc.requested, 0)
			if (err == nil) != (tc.name == "matched") || errors.Is(err, ErrCallerUnobserved) || !slices.Equal(calls, tc.want) {
				t.Fatalf("calls = %v, error = %v; want calls %v", calls, err, tc.want)
			}
		})
	}
}

func TestCallerUnobservedRequiresExactSuccessfulInventory(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "private.sock")
	row := func(pane, pid, dead string) string {
		return strings.Join([]string{socket, "42", "1700000000", pane, pid, dead, "", ""}, "\t") + "\n"
	}
	none := row("%1", "60", "0")
	match := row("%2", "61", "0")
	for _, tc := range []struct {
		name, rows     string
		pid            uint64
		fail           string
		wantUnobserved bool
	}{
		{"exact absence", none, 42, "", true},
		{"empty", "", 42, "", false},
		{"malformed", none + "invalid\n", 42, "", false},
		{"ambiguous", match + row("%3", "70", "0"), 42, "", false},
		{"dead ancestor", row("%1", "61", "1"), 42, "", false},
		{"wrong PID", none, 43, "", false},
		{"wrong socket", strings.Replace(none, socket, socket+".other", 1), 42, "", false},
		{"implicit server", none, 0, "", false},
		{"failed ancestry", none, 42, "ancestry", false},
		{"lookup error", none, 42, "lookup", false},
		{"failed inventory", none, 42, "inventory", false},
		{"failed incarnation", match, 42, "starts", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := errors.New("fixture probe failed")
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				switch {
				case spec.Path == "/fixture/tmux":
					if tc.fail == "lookup" {
						return ports.Bounded{}, failure
					}
					if tc.fail == "inventory" {
						return ports.Bounded{Stdout: []byte(tc.rows), ExitCode: 1}, nil
					}
					return ports.Bounded{Stdout: []byte(tc.rows)}, nil
				case spec.Args[0] == "-A":
					if tc.fail == "ancestry" {
						return ports.Bounded{}, failure
					}
					return ports.Bounded{Stdout: []byte("70 61 child\n61 1 shell\n1 0 init\n")}, nil
				default:
					if tc.fail != "starts" {
						t.Fatalf("unexpected incarnation probe: %v", spec.Args)
					}
					return ports.Bounded{}, failure
				}
			})}
			selected := socket
			if tc.pid == 0 {
				selected = ""
			}
			_, err := client.DiscoverCaller(t.Context(), selected, tc.pid, "", 70)
			if err == nil || errors.Is(err, ErrCallerUnobserved) != tc.wantUnobserved {
				t.Fatalf("discovery error = %v, want typed absence = %t", err, tc.wantUnobserved)
			}
		})
	}
}

// Someone starts another terminal host from inside a tmux pane. Its panes are
// not that tmux pane, though the pane is among their ancestors (#8844).
func TestCallerInsideANestedHostIsNotInTheOuterPane(t *testing.T) {
	processes := map[int][]string{70: {"tmt", "name", "X"}, 69: {"sh"}, 66: {"/usr/bin/script", "-q"},
		65: {"/opt/rex", "server"}, 64: {"/opt/tmt", "__pty-serve"}, 61: {"-zsh"}, 60: {"tmux: server"}}
	for _, tc := range []struct {
		name     string
		ancestry []int
		pane     int
		want     bool
	}{
		{"directly in the pane", []int{70, 69, 61, 60, 1}, 61, false},
		{"below another host", []int{70, 69, 65, 61, 60, 1}, 61, true},
		{"below the built-in host", []int{70, 69, 64, 61, 60, 1}, 61, true},
		{"below script", []int{70, 69, 66, 61, 60, 1}, 61, true},
		{"the pane runs the other host itself", []int{70, 69, 65, 60, 1}, 65, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nestedHost(tc.ancestry, tc.pane, func(pid int) []string { return processes[pid] }); got != tc.want {
				t.Fatalf("nested = %t, want %t", got, tc.want)
			}
		})
	}
}
