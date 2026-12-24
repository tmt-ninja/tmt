//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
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
				killed(t, row[0])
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
	looking, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		seen <- client.View(looking, ports.PaneRef{Server: server.Socket, PaneID: hidden}, true, slave, slave, slave)
	}()
	eventually(t, "the chosen pane", func() bool {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", "=t:", "#{pane_id} #{window_width}x#{window_height}")) == hidden+" 100x29"
	})
	stop()
	<-seen
	eventually(t, "the view's session to go", func() bool { return strings.TrimSpace(sessions()) == "t" })
}

// viewing opens a view of pane and returns its client's terminal and process.
func viewing(t *testing.T, client Client, server *tmuxtest.Server, pane string) (left chan error, name, pid string, master, slave *os.File) {
	t.Helper()
	master, slave = terminalOf(t, 60, 20)
	left = make(chan error, 1)
	go func() {
		left <- client.View(context.Background(), ports.PaneRef{Server: server.Socket, PaneID: pane}, false, slave, slave, slave)
	}()
	eventually(t, "the view", func() bool {
		select {
		case err := <-left:
			t.Fatalf("the view ended at once: %v", err)
		default:
		}
		row := strings.Fields(server.Run("list-clients", "-f", "#{m:"+viewPrefix+"*,#{session_name}}", "-F", "#{client_name} #{client_pid}"))
		if len(row) == 2 {
			name, pid = row[0], row[1]
		}
		return len(row) == 2
	})
	return left, name, pid, master, slave
}

func killed(t *testing.T, pid string) {
	t.Helper()
	number, err := strconv.Atoi(pid)
	if err != nil || number <= 1 {
		t.Fatalf("client process %q", pid)
	}
	client, err := os.FindProcess(number)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Kill(); err != nil {
		t.Fatal(err)
	}
}

func ended(t *testing.T, left chan error) error {
	t.Helper()
	select {
	case err := <-left:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the view did not end")
		return nil
	}
}

// Before tmux 3.8 a server can crash when a session is destroyed under a leaving
// client, so views end here while other clients come and go all the time (#9099).
func TestNoServerEndsWithAView(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERM", "xterm-256color")
	client := Client{Path: path, Process: process.Runner{}}
	before := server.Run("list-panes", "-a", "-F", "#{pid} #{session_name} #{pane_id} #{pane_pid}")
	pane := strings.Fields(before)[2]
	ctx, stop := context.WithCancel(context.Background())
	var others sync.WaitGroup
	for range 4 {
		others.Go(func() {
			for ctx.Err() == nil {
				_, _ = client.run(ctx, server.Socket, 1<<20, nil, "list-sessions")
			}
		})
	}
	defer func() { stop(); others.Wait() }()
	for number := range 40 {
		left, name, pid, master, slave := viewing(t, client, server, pane)
		switch number % 3 {
		case 0:
			server.Run("detach-client", "-t", name)
		case 1:
			_ = slave.Close()
			_ = master.Close()
		case 2:
			killed(t, pid)
		}
		if err := ended(t, left); errors.As(err, new(*ViewKept)) {
			t.Fatalf("view %d was kept beside the pane's own session", number)
		}
		eventually(t, "only the pane's own session", func() bool {
			return server.Run("list-panes", "-a", "-F", "#{pid} #{session_name} #{pane_id} #{pane_pid}") == before
		})
	}
}

// The person closes the member's own session under one view, or under two. The
// member lives on, no scan loses it, and a view that stays is that session again.
func TestAClosedSessionLivesOnInItsView(t *testing.T) {
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERM", "xterm-256color")
	for _, views := range []int{1, 2} {
		t.Run(strconv.Itoa(views), func(t *testing.T) {
			server := tmuxtest.Start(t)
			client := Client{Path: path, Process: process.Runner{}}
			// A name that tmux could read as a format and as two commands.
			const name = "my #S; team;"
			server.Run("rename-session", "-t", "=t", `my ##S; team\;`)
			server.Run("set-option", "-t", "$0", workspaceRestoredOption, "7/$1")
			pid := strings.Fields(server.Run("list-panes", "-a", "-F", "#{pane_id} #{pane_pid}"))
			scans := func(when string, session string) {
				t.Helper()
				names, err := client.WorkspaceSessionNames(t.Context(), server.Socket)
				if err != nil || len(names) != 1 || names[0] != session {
					t.Fatalf("%s: sessions %q, %v", when, names, err)
				}
				topology, err := client.WorkspaceTopology(t.Context(), server.Socket)
				if err != nil || len(topology.Rows) != 1 || topology.Rows[0].SessionName != session || topology.Rows[0].Pane.ID != pid[0] {
					t.Fatalf("%s: topology %+v, %v", when, topology.Rows, err)
				}
				host, err := client.BeginWorkspaceRestore(t.Context(), server.Socket)
				if err != nil {
					t.Fatal(err)
				}
				found, err := host.RestoreSessions(t.Context())
				if err != nil || len(found) != 1 || found[0].Name != session || found[0].Marker != "7/$1" {
					t.Fatalf("%s: restore sees %+v, %v", when, found, err)
				}
			}
			scans("before", name)
			ends := make(chan error, views)
			for number := range views {
				_, slave := terminalOf(t, 60, 20)
				go func() {
					ends <- client.View(context.Background(), ports.PaneRef{Server: server.Socket, PaneID: pid[0]}, false, slave, slave, slave)
				}()
				eventually(t, "the view", func() bool {
					return strings.Count(server.Run("list-clients", "-F", "#{session_name}"), viewPrefix) == number+1
				})
			}
			scans("beside its views", name)
			server.Run("kill-session", "-t", "$0")
			scans("only views hold it", name)
			for number := range views {
				server.Run("detach-client", "-t", strings.Fields(server.Run("list-clients", "-F", "#{client_name}"))[0])
				select {
				case err := <-ends:
					var kept *ViewKept
					last := number == views-1
					if errors.As(err, &kept) != last || last && kept.Session != name {
						t.Fatalf("end %d: %v", number, err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("the view did not end")
				}
				scans("after an end", name)
			}
			if now := strings.Fields(server.Run("list-panes", "-a", "-F", "#{pane_id} #{pane_pid}")); strings.Join(now, " ") != strings.Join(pid, " ") {
				t.Fatalf("the member was %q and is %q", pid, now)
			}
			if local := server.Run("show-options", "-t", server.Run("list-sessions", "-F", "#{session_id}")[:2]); strings.Contains(local, "status") || strings.Contains(local, "detach-on-destroy") {
				t.Fatalf("the session keeps options of the view:\n%s", local)
			}
		})
	}
}

// Somebody took the old name in the meantime, and a killed process left a view.
func TestALeftViewBecomesASessionUnderAFreeName(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	server.Run("new-session", "-d", "-t", "t", "-s", viewPrefix+"left", ";", "set-option", "-t", viewPrefix+"left", viewOfOption, "t")
	server.Run("kill-session", "-t", "=t")
	server.Run("new-session", "-d", "-s", "t", "cat")
	names, err := client.WorkspaceSessionNames(t.Context(), server.Socket)
	if err != nil || len(names) != 2 {
		t.Fatalf("sessions %q, %v", names, err)
	}
	topology, err := client.WorkspaceTopology(t.Context(), server.Socket)
	if err != nil || len(topology.Rows) != 2 || topology.Rows[0].SessionName == topology.Rows[1].SessionName {
		t.Fatalf("topology %+v, %v", topology.Rows, err)
	}
	client.endLeftViews(t.Context(), server.Socket)
	if now := strings.Fields(server.Run("list-sessions", "-F", "#{session_name}")); strings.Join(now, " ") != "t t-2" {
		t.Fatalf("sessions %q", now)
	}
}

func TestViewSessionsCountsEachGroupOnce(t *testing.T) {
	row := func(values ...string) string { return strings.Join(values, "\t") + "\n" }
	one, two, three := viewPrefix+"1", viewPrefix+"2", viewPrefix+"3"
	for name, test := range map[string]struct {
		text string
		want map[string]string
	}{
		"beside its session":    {row("team", "team", "") + row(one, "team", "team"), map[string]string{one: ""}},
		"listed first":          {row(one, "team", "team") + row("team", "team", ""), map[string]string{one: ""}},
		"two views alone":       {row(one, "team", "team") + row(two, "team", "team"), map[string]string{one: "team", two: ""}},
		"the name is taken":     {row("team", "", "") + row(one, "team", "team"), map[string]string{one: one}},
		"two teams of one name": {row(one, "a", "team") + row(two, "b", "team"), map[string]string{one: "team", two: two}},
		"an unknown name":       {row(three, "team", ""), map[string]string{three: three}},
	} {
		if got, err := parseViewSessions(test.text); err != nil || !maps.Equal(got, test.want) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
	if _, err := parseViewSessions("one field\n"); err == nil {
		t.Error("a row that is no row was read")
	}
}

func TestViewNeedsATmuxThatIsTested(t *testing.T) {
	for version, old := range map[string]bool{"2.9a": true, "3.2a": true, "3.5a": true, "3.6": false, "3.6a": false, "3.8": false, "3.10": false, "next-3.9": false, "4.0": false, "master": false} {
		if olderThan(version, 3, 6) != old {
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
