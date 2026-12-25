package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// fakeOpenHost is a host without layouts that remembers what it was asked.
type fakeOpenHost struct {
	server core.ProcessIncarnation
	calls  []string
	panes  map[string]bool
	stops  int // the host stops answering at this call
}

func (h *fakeOpenHost) Observe(context.Context) (core.ProcessIncarnation, map[string]bool, bool, error) {
	if h.stops != 0 && len(h.calls) >= h.stops {
		return core.ProcessIncarnation{}, nil, false, errors.New("not running")
	}
	return h.server, h.panes, true, nil
}

func (h *fakeOpenHost) Open(_ context.Context, session, directory, command string) (string, error) {
	h.calls = append(h.calls, session+"|"+directory+"|"+command)
	if h.stops != 0 && len(h.calls) >= h.stops {
		return "", errors.New("connection refused")
	}
	pane := fmt.Sprintf("fake_%d", len(h.calls))
	h.panes[pane] = true
	return pane, nil
}

// openFixture is a tmux snapshot whose pane rectangles and layouts are useless:
// they are only hints, and no other host may fail on them.
func openFixture(t *testing.T) (Source, string) {
	t.Helper()
	folder := t.TempDir()
	pane := func(id, window string, index uint64) SnapshotPane {
		return SnapshotPane{ID: id, Window: window, Index: index, Left: 9999, Width: 1, Height: 1, Cwd: folder}
	}
	board := pane("%2", "@1", 1)
	board.Cwd = filepath.Join(folder, "gone", "deeper")
	command := pane("%3", "@2", 0)
	command.Command = &SnapshotCommand{Argv: []string{"tmt", "ops", "it's"}, Owner: core.ProcessIncarnation{PID: 1, StartIdentity: "x"}}
	snapshot := Snapshot{
		Server: SnapshotServer{Socket: "/tmp/example/socket", Process: core.ProcessIncarnation{PID: 42, StartIdentity: "then"}},
		Sessions: []SnapshotSession{
			{ID: "$2", Name: "web ops", Windows: []SnapshotLink{{Window: "@2", Active: true}}},
			{ID: "$1", Name: "core", Windows: []SnapshotLink{{Window: "@1", Active: true}}},
		},
		Windows: []SnapshotWindow{{ID: "@1", Layout: "nonsense"}, {ID: "@2", Layout: "nonsense"}},
		Panes:   []SnapshotPane{command, board, pane("%1", "@1", 0)},
	}
	allow := func([]string) string { return "" }
	return Source{Host: "tmux", Document: Document{Snapshot: snapshot}, Refuse: allow}, folder
}

func TestSnapshotOpensInAHostWithoutLayoutsAndOnlyOnce(t *testing.T) {
	source, folder := openFixture(t)
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	host := &fakeOpenHost{server: core.ProcessIncarnation{PID: 7, StartIdentity: "now"}, panes: map[string]bool{}}
	open := func() string {
		t.Helper()
		result, err := source.Open(t.Context(), root, "fake", host, "/opt/tmt", nil)
		if err != nil || result.Partial() {
			t.Fatalf("open = %+v, %v", result, err)
		}
		var rows []string
		for _, pane := range result.Panes {
			rows = append(rows, pane.Session+" "+pane.Recorded+" "+*pane.Native+" "+pane.Status)
		}
		return strings.Join(rows, "\n")
	}
	if got, want := open(), "core %1 fake_1 opened\ncore %2 fake_2 opened\nweb ops %3 fake_3 relaunched"; got != want {
		t.Fatalf("first open:\n%s\nwant\n%s", got, want)
	}
	want := []string{"core|" + folder + "|true", "core|" + folder + "|true",
		"web ops|" + folder + "|/usr/bin/env '" + home.EnvHome + "=" + root.Dir + `' '/opt/tmt' ops 'it'\''s'`}
	if strings.Join(host.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the host was asked\n%s\nwant\n%s", strings.Join(host.calls, "\n"), strings.Join(want, "\n"))
	}
	// The person closed one tab: only that one opens again.
	delete(host.panes, "fake_2")
	if got, want := open(), "core %1 fake_1 skipped\ncore %2 fake_4 opened\nweb ops %3 fake_3 skipped"; got != want {
		t.Fatalf("second open:\n%s\nwant\n%s", got, want)
	}
	// A restarted host gives the same IDs to other panes.
	host.server.StartIdentity = "later"
	if got := open(); strings.Contains(got, "skipped") {
		t.Fatalf("open after the host restarted:\n%s", got)
	}
}

// A pane whose command is held back opens as a plain shell, and says so.
func TestAHeldCommandIsNotReportedAsStarted(t *testing.T) {
	for name, test := range map[string]struct {
		hold func(source *Source)
		want string
	}{
		"not one that starts again": {func(source *Source) { source.Refuse = func([]string) string { return "only extensions start again" } },
			"needs you (only extensions start again)"},
		"its folder is gone": {func(source *Source) { source.Document.Snapshot.Panes[0].Cwd += "/gone" }, "is missing; recreate it, then run"},
	} {
		t.Run(name, func(t *testing.T) {
			source, _ := openFixture(t)
			test.hold(&source)
			root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
			host := &fakeOpenHost{panes: map[string]bool{}}
			result, err := source.Open(t.Context(), root, "fake", host, "/opt/tmt", nil)
			if err != nil || len(result.Panes) != 3 || !strings.HasSuffix(host.calls[2], "|true") {
				t.Fatalf("open = %+v, %v after %q", result, err, host.calls)
			}
			pane := result.Panes[2]
			if pane.Status != "needs_you" || !strings.Contains(pane.Message, test.want) || pane.Native == nil || !result.Partial() {
				t.Fatalf("only a shell opened, and the report says %+v", pane)
			}
		})
	}
}

func TestOpeningStopsWhenTheHostStopsAnswering(t *testing.T) {
	source, _ := openFixture(t)
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	host := &fakeOpenHost{panes: map[string]bool{}, stops: 2}
	result, err := source.Open(t.Context(), root, "fake", host, "/opt/tmt", nil)
	if err != nil || !result.Partial() || len(host.calls) != 2 || result.Panes[0].Status != "opened" ||
		!strings.Contains(result.Panes[1].Message, "connection refused") || !strings.Contains(result.Panes[2].Message, "not attempted") {
		t.Fatalf("open = %+v, %v after %q", result, err, host.calls)
	}
}

func TestOpeningUnknownMembersAsksTheHostNothing(t *testing.T) {
	source, _ := openFixture(t)
	source.Document.Snapshot.Panes[2].Identity = &SnapshotIdentity{ID: "00000000-0000-4000-8000-000000000009", Name: "Stranger"}
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	host := &fakeOpenHost{panes: map[string]bool{}}
	if _, err := source.Open(t.Context(), root, "fake", host, "/opt/tmt", nil); !errors.Is(err, ErrRestoreMembersUnknown) || len(host.calls) != 0 {
		t.Fatalf("open of unknown members = %v after %q", err, host.calls)
	}
}

func TestADamagedRecordOfOpenedPanesDoesNotStopAnOpen(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	record := filepath.Join(root.Dir, openedFile("fake"))
	if err := os.WriteFile(record, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	server := core.ProcessIncarnation{PID: 7, StartIdentity: "fake"}
	opened := readOpened(root, "fake", server)
	opened.Panes["old"] = "new"
	if err := writeOpened(root, "fake", opened); err != nil {
		t.Fatal(err)
	}
	if again := readOpened(root, "fake", server); again.Panes["old"] != "new" {
		t.Fatalf("the record was not replaced: %+v", again)
	}
}

// A member who opens elsewhere leaves no empty tab, and a tab for a plain pane
// is known in the next save, and again when the open had to start the server.
func TestATabStandsForItsPaneAndNobodysPaneOpens(t *testing.T) {
	source, _ := openFixture(t)
	source.Document.Snapshot.Panes[2].LeftBy = "moved"
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	host := &startingHost{fakeOpenHost{panes: map[string]bool{}}}
	now := core.ProcessIncarnation{PID: 7, StartIdentity: "now"}
	for _, want := range []string{"opened relaunched", "skipped skipped"} {
		result, err := source.Open(t.Context(), root, "fake", host, "/opt/tmt", nil)
		if err != nil || len(result.Panes) != 2 || result.Panes[0].Status+" "+result.Panes[1].Status != want {
			t.Fatalf("open = %+v, %v, want %s", result, err, want)
		}
	}
	saved := Snapshot{Panes: []SnapshotPane{{ID: "fake_1"}, {ID: "%9", Native: "fake_2"}, {ID: "fake_3"}}}
	saved.standsForOpened(root, "fake", now)
	server := source.Document.Snapshot.Server
	if got := [3]string{saved.Panes[0].StandsFor, saved.Panes[1].StandsFor, saved.Panes[2].StandsFor}; got != [3]string{restoredFrom(server, "%2"), restoredFrom(server, "%3"), ""} {
		t.Fatalf("the panes stand for %q", got)
	}
}

// startingHost runs only after its first pane opened.
type startingHost struct{ fakeOpenHost }

func (h *startingHost) Open(ctx context.Context, session, directory, command string) (string, error) {
	h.server = core.ProcessIncarnation{PID: 7, StartIdentity: "now"}
	return h.fakeOpenHost.Open(ctx, session, directory, command)
}
