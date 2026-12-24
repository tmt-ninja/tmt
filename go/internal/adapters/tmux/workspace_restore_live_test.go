package tmux

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Native tmux/workspace_restore/tests.rs:784
// live_sessions_are_told_apart_by_what_is_in_them: only a session of one
// window and one pane with nothing bound is the server's fresh default. A
// lone pane an agent lives in, a lone pane running a recorded command, a
// window of two panes and a session a restore made are not fresh. Native's
// sixth row (a name with a control character, dropped by native) and Go's
// extra condition (the lone pane's process is alive) are labelled
// divergences in PORTING and have no row here; every pane is this test's
// own process.
func TestWorkspaceRestoreLiveSessionsAreToldApartByWhatIsInThem(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "socket")
	if err := os.WriteFile(socket, nil, 0600); err != nil {
		t.Fatal(err)
	}
	self := fmt.Sprint(os.Getpid())
	row := func(values ...string) string { return strings.Join(values, "\t") + "\n" }
	live := func(name string, session, index, pane int, agent, command, marker string) string {
		return row(self, "22", fmt.Sprintf("$%d", session), name, fmt.Sprintf("@%d", session), fmt.Sprint(index),
			fmt.Sprintf("%%%d", pane), self, agent, command, marker, "", "")
	}
	tmux := &scriptedRestoreTmux{answers: []string{row(socket, self, "22"),
		live("0", 0, 4, 0, "", "", "") +
			live("agent", 1, 0, 1, "alice", "", "") +
			live("split", 2, 0, 2, "", "", "") +
			live("split", 2, 0, 3, "", "", "") +
			live("work-restored", 3, 0, 4, "", "", "7/$1") +
			live("command", 5, 0, 6, "", "recorded", "")}}
	host, err := Client{Path: scriptedTmuxPath, Process: tmux}.BeginWorkspaceRestore(t.Context(), socket)
	if err != nil {
		t.Fatal(err)
	}
	found, err := host.RestoreSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, session := range found {
		kind := "in use"
		switch {
		case session.Fresh != nil:
			kind = fmt.Sprintf("fresh %s %s index %d", session.Fresh.Session, session.Fresh.Pane, session.Fresh.Index)
		case session.Marker != "":
			kind = "restored " + session.Marker
		}
		got = append(got, session.Name+": "+kind)
	}
	want := []string{"0: fresh $0 %0 index 4", "agent: in use", "split: in use", "work-restored: restored 7/$1", "command: in use"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("live sessions:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(host.owned) != 1 {
		t.Fatalf("the restore may write to %d panes, want the fresh default's alone: %+v", len(host.owned), host.owned)
	}
	if _, fresh := host.owned["%0"]; !fresh {
		t.Fatalf("the fresh default's pane is not the one the restore may write to: %+v", host.owned)
	}
}
