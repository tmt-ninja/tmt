//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func terminalOf(t *testing.T, cols, rows uint16) (master, slave *os.File) {
	t.Helper()
	master, slave, err := sys.OpenPTY(cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
	go func() { _, _ = io.Copy(io.Discard, master) }()
	return master, slave
}

func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !holds(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func TestViewChangesNothingForAnotherClient(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	first := strings.TrimSpace(server.Run("display-message", "-p", "-t", "=t:", "#{pane_id}"))
	hidden := strings.TrimSpace(server.Run("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", first))
	other := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=t:", "cat"))

	_, seat := terminalOf(t, 100, 30)
	t.Setenv("TERM", "xterm-256color")
	ctx, leave := context.WithCancel(context.Background())
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		_ = client.Attach(ctx, ports.PaneRef{Server: server.Socket, PaneID: first}, seat, seat, seat)
	}()
	t.Cleanup(func() { leave(); <-gone })
	// The person has looked at both windows, so both have the person's size.
	eventually(t, "the person's client", func() bool { return strings.Contains(server.Run("list-clients"), "100x30") })
	server.Run("select-window", "-t", other)
	server.Run("select-window", "-t", first)
	sees := func() string {
		return server.Run("list-clients", "-f", "#{==:#{session_name},t}", "-F", "#{window_id} #{pane_id} #{client_width}x#{client_height}") +
			server.Run("list-windows", "-t", "=t", "-F", "#{window_id} #{window_active} #{pane_id} #{window_width}x#{window_height} #{window_layout}") +
			server.Run("show-options", "-g") + server.Run("show-options", "-s") + server.Run("show-hooks", "-g") + server.Run("list-keys")
	}
	before := sees()
	sessions := func() string { return server.Run("list-sessions", "-F", "#{session_name}") }

	// A view that a killed process left behind on an older tmux.
	server.Run("new-session", "-d", "-t", "t", "-s", viewPrefix+"left")
	for _, end := range []string{"detached", "terminal closed", "client killed", "hung up"} {
		t.Run(end, func(t *testing.T) {
			master, slave := terminalOf(t, 60, 20)
			left := make(chan error, 1)
			go func() {
				left <- client.View(context.Background(), ports.PaneRef{Server: server.Socket, PaneID: other}, false, slave, slave, slave)
			}()
			view := func() string {
				return strings.TrimSpace(server.Run("list-clients", "-f", "#{m:"+viewPrefix+"*,#{session_name}}", "-F", "#{client_pid} #{client_name} #{pane_id}"))
			}
			eventually(t, "the view on its pane", func() bool {
				select {
				case err := <-left:
					t.Fatalf("the view ended at once: %v", err)
				default:
				}
				return strings.HasSuffix(view(), " "+other)
			})
			if now := sees(); now != before {
				t.Fatalf("during the view the other client sees\n%s\nbefore\n%s", now, before)
			}
			if _, err := master.WriteString("typed-" + end[:4] + "\n"); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the typed line", func() bool { return strings.Contains(server.Run("capture-pane", "-p", "-t", other), "typed-"+end[:4]) })

			names, err := client.WorkspaceSessionNames(t.Context(), server.Socket)
			if err != nil || strings.Join(names, " ") != "t" {
				t.Fatalf("workspace sessions %q, %v", names, err)
			}
			topology, err := client.WorkspaceTopology(t.Context(), server.Socket)
			if err != nil || len(topology.Rows) != 3 {
				t.Fatalf("workspace panes %d, %v", len(topology.Rows), err)
			}
			panes, err := client.Panes(t.Context(), server.Socket)
			if err != nil {
				t.Fatal(err)
			}
			for _, pane := range panes {
				if pane.Session != "t" {
					t.Fatalf("pane %s is listed in %s", pane.Pane.PaneID, pane.Session)
				}
			}

			row := strings.Fields(view())
			switch end {
			case "detached":
				server.Run("detach-client", "-t", row[1])
			case "terminal closed":
				_ = slave.Close()
				_ = master.Close()
			case "hung up":
				self, err := os.FindProcess(os.Getpid())
				if err != nil {
					t.Fatal(err)
				}
				if err := self.Signal(sys.HangupSignal); err != nil {
					t.Fatal(err)
				}
			case "client killed":
				pid, err := strconv.Atoi(row[0])
				if err != nil || pid <= 1 {
					t.Fatalf("client process %q", row[0])
				}
				viewer, err := os.FindProcess(pid)
				if err != nil {
					t.Fatal(err)
				}
				if err := viewer.Kill(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-left:
			case <-time.After(10 * time.Second):
				t.Fatal("the view did not end")
			}
			eventually(t, "the view's session to go", func() bool { return strings.TrimSpace(sessions()) == "t" })
			if now := sees(); now != before {
				t.Fatalf("after the view the other client sees\n%s\nbefore\n%s", now, before)
			}
		})
	}

	_, slave := terminalOf(t, 60, 20)
	err = client.View(t.Context(), ports.PaneRef{Server: server.Socket, PaneID: hidden}, false, slave, slave, slave)
	if !errors.Is(err, ErrViewOtherPane) || sees() != before || strings.TrimSpace(sessions()) != "t" {
		t.Fatalf("a pane that is not the active one: %v", err)
	}

	// After a person's yes only the pane changes, and the view still ends alone.
	seen := make(chan error, 1)
	viewing, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		seen <- client.View(viewing, ports.PaneRef{Server: server.Socket, PaneID: hidden}, true, slave, slave, slave)
	}()
	eventually(t, "the chosen pane", func() bool {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", "=t:", "#{pane_id} #{window_width}x#{window_height}")) == hidden+" 100x29"
	})
	stop()
	<-seen
	eventually(t, "the view's session to go", func() bool { return strings.TrimSpace(sessions()) == "t" })
}

func TestViewNeedsATmuxThatLeavesTheSizeAlone(t *testing.T) {
	for version, old := range map[string]bool{"2.9a": true, "3.1c": true, "3.2": false, "3.2a": false, "3.8": false, "next-3.9": false, "4.0": false, "master": false} {
		if olderThan(version, 3, 2) != old {
			t.Errorf("tmux %s: old=%v", version, !old)
		}
	}
	// Only from 3.8 on may tmux itself end the session.
	for version, safe := range map[string]bool{"3.6a": false, "3.7c": false, "next-3.8": false, "master": false, "": false, "3.8": true, "3.8a": true, "3.10": true, "4.0": true} {
		if endsUnattachedSafely(version) != safe {
			t.Errorf("tmux %s: ends safely=%v", version, !safe)
		}
	}
}
