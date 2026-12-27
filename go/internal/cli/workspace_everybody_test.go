package cli

import (
	"bufio"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func TestWorkspaceHeadlessNotice(t *testing.T) {
	members := []workspace.SourceMember{{Name: "ordinary"}, {Name: "worker", Headless: true}}
	for _, host := range []string{"", "pty", "tmux", "rex", "herdr"} {
		var out strings.Builder
		describeHeadless(&out, members, host)
		want := "Choosing a host gives them a terminal"
		if host != "" {
			want = "terminal in " + hostLabel(host)
		}
		if !strings.Contains(out.String(), "without a terminal: worker") || strings.Contains(out.String(), "ordinary") || !strings.Contains(out.String(), want) {
			t.Fatalf("%q: %s", host, out.String())
		}
	}
}

// Every member that TMT knows and that does not run is named with a way back,
// also one without a recorded conversation. A name that never ran an agent, a
// temporary name and a member that runs are not.
func TestMissingMembersAreNeverSilent(t *testing.T) {
	row := func(name string, change func(*bindingPresence)) bindingPresence {
		result := bindingPresence{presence: "offline", identity: &core.Identity{ID: core.IdentityID("id-" + name), Name: core.Name(name), Lifetime: core.LifetimeSaved}}
		change(&result)
		return result
	}
	bound := func(host, state string) *core.Binding {
		return &core.Binding{PaneID: "%7", Server: core.ServerEvidence{Host: host}, Session: core.BindingSessionState{RuntimeState: state}}
	}
	resume := &bindingResumeDocument{}
	shell := &bindingPaneDocument{ID: "%7", Command: "-zsh"}
	rows := []bindingPresence{
		row("Runs", func(r *bindingPresence) { r.binding, r.presence, r.resume = bound("tmux", "running"), "active", resume }),
		row("Failed", func(r *bindingPresence) { r.resume = resume }),
		row("Fresh", func(*bindingPresence) {}),
		row("Contested", func(r *bindingPresence) {
			r.binding, r.presence = bound("tmux", "running"), "unknown"
			r.conflict = newBindingConflict(*r.identity, *r.binding)
		}),
		row("Rex", func(r *bindingPresence) { r.binding, r.resume = bound("rex", "running"), resume }),
		row("Renamed", func(r *bindingPresence) { r.binding, r.resume = bound("tmux", "running"), resume }),
		row("Left", func(r *bindingPresence) { r.resume = resume }),
		row("Stale", func(r *bindingPresence) { r.resume = &bindingResumeDocument{StaleAtMs: new(uint64(1))} }),
		row("Unlearned", func(r *bindingPresence) { r.driverSupport = "full" }),
		row("Person", func(*bindingPresence) {}),
		row("Ended", func(r *bindingPresence) { r.binding, r.presence, r.resume = bound("tmux", "ended"), "active", resume }),
		row("EndedFresh", func(r *bindingPresence) { r.binding, r.presence = bound("tmux", "ended"), "active" }),
		row("Shell", func(r *bindingPresence) {
			r.binding, r.presence, r.resume, r.pane = bound("tmux", "unknown"), "active", resume, shell
		}),
		row("Killed", func(r *bindingPresence) {
			r.binding, r.presence, r.resume, r.pane = bound("tmux", "running"), "active", resume, shell
			r.session.Activity.State = "ended"
		}),
		row("BuiltinShell", func(r *bindingPresence) { r.binding, r.presence, r.resume = bound("pty", "unknown"), "active", resume }),
		row("Starting", func(r *bindingPresence) {
			r.binding, r.presence, r.resume, r.pane, r.starting = bound("tmux", "unknown"), "active", resume, shell, true
		}),
		row("Wrapped", func(r *bindingPresence) {
			r.binding, r.presence, r.resume, r.pane = bound("tmux", "running"), "active", resume, shell
		}),
		row("ByHand", func(r *bindingPresence) {
			r.binding, r.presence, r.resume = bound("tmux", "unknown"), "active", resume
			r.pane = &bindingPaneDocument{ID: "%7", Command: "claude"}
		}),
		row("NamedShell", func(r *bindingPresence) { r.binding, r.presence, r.pane = bound("tmux", "unknown"), "active", shell }),
		row("Temporary", func(r *bindingPresence) { r.identity.Lifetime = core.LifetimeTemporary }),
	}
	var members []workspace.SourceMember
	for _, name := range []string{"Runs", "Failed", "Fresh", "Contested", "Gone"} {
		members = append(members, workspace.SourceMember{ID: "id-" + name, Name: name})
	}
	found := everybody{parts: []restorePart{{source: workspace.Source{Host: "tmux"}, members: members}}}
	saved, others := found.missingMembers(rows, map[string]memberOutcome{
		"Failed": {"failed", "failed (it did not start)", nil}, "Fresh": {"needs_you", "needs you (no remembered conversation)", nil}})
	var got []string
	for _, member := range append(saved, others...) {
		next := "-"
		if member.NextStep != nil {
			next = strings.ReplaceAll(*member.NextStep, flavor.Binary+" ", "")
		}
		got = append(got, member.Name+" "+member.Reason+": "+next)
	}
	want := []string{
		"Failed failed: resume -- Failed", "Fresh needs_you: resume --new -- Fresh",
		"Contested conflict: If Contested is still in pane %7, run in it: name --save Contested. If not, run in it: unbind",
		"Gone identity_missing: -", "Rex host_not_saved: resume -- Rex", "Renamed not_in_snapshot: resume -- Renamed",
		"Ended pane_without_agent: resume -- Ended", "EndedFresh pane_without_agent: resume --new -- EndedFresh",
		"Shell pane_without_agent: resume -- Shell", "Killed pane_without_agent: resume -- Killed",
		"BuiltinShell pane_without_agent: resume -- BuiltinShell",
		"Left no_pane: resume -- Left", "Stale no_pane: resume -- Stale", "Unlearned no_session: resume --new -- Unlearned",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("missing:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A failed start names one command, the one that works.
	retry := "cd /w && tmt resume -- Failed"
	saved, _ = found.missingMembers(rows, map[string]memberOutcome{"Failed": {"failed", "failed (its conversation could not be opened; " + retry + ")", &retry}})
	if line := saved[0].line(); strings.Count(line, "resume") != 1 || *saved[0].NextStep != retry {
		t.Fatalf("a failed start names more than one command: %s", line)
	}
	if text := othersText(others); !strings.Contains(text, "without a running agent: Ended, Shell, Killed, BuiltinShell. To bring one back, run "+flavor.Binary+" resume <name>") ||
		!strings.Contains(text, "EndedFresh (tmux): its pane is open, but no agent runs in it; run "+flavor.Binary+" resume --new -- EndedFresh") {
		t.Fatalf("the text does not name who has no agent:\n%s", text)
	}
	if text := othersText(others); !strings.Contains(text, "Rex (rex)") || !strings.Contains(text, "In no pane now, and without a recorded conversation: Unlearned. To start one anew, run "+flavor.Binary+" resume --new <name>") {
		t.Fatalf("the text does not name them:\n%s", text)
	}
}

// Windows without a member that did not open are lost with the next saves, so
// the last line opens their workspace by its ID.
func TestARestoreThatEndsEarlyNamesTheWorkspaceOfItsPlainWindows(t *testing.T) {
	plain := restorePart{source: workspace.Source{Host: "tmux", Socket: "/tmp/a socket", Document: workspace.Document{
		PlainOf: "g:abc", Snapshot: workspace.Snapshot{Windows: []workspace.SnapshotWindow{{}, {}}}}}}
	report := everybodyReport{parts: []restorePart{plain}, stopped: true,
		reports: []output.Report{bindingFailure("WORKSPACE_RESTORE_STOPPED", "stopped", restoreStopped)}}
	var text strings.Builder
	if err := report.Human(&text); err != nil {
		t.Fatal(err)
	}
	want := "2 windows without a member did not open. To open the whole workspace that has them, run " + flavor.Binary + " workspace restore g:abc --socket '/tmp/a socket'\n"
	if !strings.HasSuffix(text.String(), want) {
		t.Fatalf("the last line is not the command:\n%s", text.String())
	}
	report.stopped, report.reports = false, []output.Report{workspaceRestoreReport{}}
	text.Reset()
	if err := report.Human(&text); err != nil || strings.Contains(text.String(), "g:abc") {
		t.Fatalf("windows that opened are named: %v\n%s", err, text.String())
	}
}

// Nobody is dropped from the text, whatever the reason, also one that the text
// does not know, and only a restore that leaves nobody says that everybody runs.
func TestEveryReasonIsInTheText(t *testing.T) {
	host := "tmux"
	reasons := []string{"not_running", "conflict", "no_pane", "no_session", "pane_without_agent", "server_not_opened",
		"not_in_snapshot", "host_not_saved", "maybe_taken_out", "a_new_reason"}
	for _, reason := range reasons {
		for _, where := range []*string{nil, &host} {
			for _, anew := range []bool{false, true} {
				row := bindingPresence{identity: &core.Identity{ID: "id", Name: "Someone"}, resume: &bindingResumeDocument{}}
				command := " resume "
				if anew {
					row.resume, command = nil, " resume --new "
				}
				member := newMissingMember(row)
				member.Host, member.Reason = where, reason
				report := everybodyReport{others: []missingMember{member}}
				var text strings.Builder
				if err := report.Human(&text); err != nil {
					t.Fatal(err)
				}
				if got := text.String(); strings.Count(got, "Someone") == 0 || !strings.Contains(got, flavor.Binary+command) ||
					strings.Contains(got, "--new") != anew || strings.Contains(got, "Every saved member runs") {
					t.Errorf("%s, in a pane %t, anew %t:\n%s", reason, where != nil, anew, got)
				}
			}
		}
	}
	var text strings.Builder
	if err := (everybodyReport{}).Human(&text); err != nil || !strings.Contains(text.String(), "Every saved member runs") {
		t.Errorf("nobody is missing: %v\n%s", err, text.String())
	}
}

// A member that only an older workspace holds is named with the command that
// works for it, with a recorded conversation or without.
func TestAMemberOfAnOlderWorkspaceIsNamed(t *testing.T) {
	rows := []bindingPresence{
		{presence: "offline", identity: &core.Identity{ID: "a", Name: "Known", Lifetime: core.LifetimeSaved}, resume: &bindingResumeDocument{}},
		{presence: "offline", identity: &core.Identity{ID: "b", Name: "Unlearned", Lifetime: core.LifetimeSaved}, driverSupport: "full"},
	}
	found := everybody{parts: []restorePart{{source: workspace.Source{Host: "tmux"}}}}
	found.parts[0].note.Doubted = []workspace.SourceMember{{ID: "a", Name: "Known"}, {ID: "b", Name: "Unlearned"}}
	_, others := found.missingMembers(rows, nil)
	text := othersText(others)
	for _, want := range []string{"Known (no pane)", "run " + flavor.Binary + " resume -- Known", "Unlearned (no pane)", "run " + flavor.Binary + " resume --new -- Unlearned"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
}

// What a restore into a named host leaves out names a command for that host.
func TestARestoreIntoAHostNamesItInEveryCommand(t *testing.T) {
	later := restorePart{source: workspace.Source{Host: "tmux", Socket: "/tmp/old.sock"}}
	if command := laterCommand(later); command != flavor.Binary+" workspace restore --socket '/tmp/old.sock'" {
		t.Errorf("without a host: %s", command)
	}
	later.where = "rex"
	if command := laterCommand(later); command != flavor.Binary+" workspace restore --socket '/tmp/old.sock' --host rex" {
		t.Errorf("with a host: %s", command)
	}
	smaller := restorePart{source: workspace.Source{Host: "pty", Document: workspace.Document{Digest: "d", RequiresConfirmation: true,
		Generation: &workspace.Generation{ID: "g:small"}, Baseline: &workspace.Generation{ID: "g:whole"}}}}
	report := application{}.restorePart(t.Context(), home.Root{}, invocation{options: map[string]string{"host": "tmux"}}, smaller, nil, nil)
	if failure, refused := report.(*output.Failure); !refused || !strings.Contains(failure.Message, " --host tmux.") {
		t.Errorf("the consent for the smaller workspace names another host: %+v", report)
	}
}

func TestARestoreInRexSaysWhatBecomesOfTheOldPanes(t *testing.T) {
	const old = "In rex members open in new tabs. The old panes stay as they are; close one when nothing in it is needed."
	for _, from := range []string{"rex", "tmux"} {
		report := workspaceOpenReport{Host: "rex", From: openSource{Host: from}, Panes: []workspace.OpenedPane{{Name: "a", Status: "started"}}}
		var text strings.Builder
		if err := report.Human(&text); err != nil || strings.Contains(text.String(), old) != (from == "rex") {
			t.Errorf("from %s (%v): %s", from, err, text.String())
		}
		text.Reset()
		found := everybody{parts: []restorePart{{source: savedPlaces(from, "/socket", "pty", "a")}}}
		ask := guide{in: strings.NewReader("\n"), out: &text}
		if _, _, err := ask.place(found, nil, "", nil, false); err != nil || strings.Contains(text.String(), "each where they were  (in rex in new tabs)") != (from == "rex") {
			t.Errorf("question for %s (%v): %s", from, err, text.String())
		}
	}
}

func TestARestoreDoesNotSayThatEverybodyRunsWhenOthersDoNot(t *testing.T) {
	part := restorePart{members: []workspace.SourceMember{{ID: "a", Name: "Alpha"}}}
	var text strings.Builder
	report := everybodyReport{others: []missingMember{{Name: "Bravo", Reason: "no_pane"}, {Name: "Charlie", Reason: "no_pane"}}}
	report.found.parts = []restorePart{part}
	report.parts = report.found.parts
	report.reports = []output.Report{builtinRestoreReport{}}
	if err := report.Human(&text); err != nil {
		t.Fatal(err)
	}
	if got := text.String(); !strings.Contains(got, "Not running, 2 members that no opened workspace names:\n  In no pane now, and not named in the saved workspace: Bravo, Charlie.") {
		t.Fatal(got)
	}
	herdr := "herdr"
	for _, test := range []struct {
		member missingMember
		want   int
	}{
		{missingMember{Name: "Bravo", Host: &herdr, Reason: "host_not_saved"}, 1},
		// A person may have taken these out.
		{missingMember{Name: "Bravo", Reason: "no_pane"}, 0},
		{missingMember{Name: "Bravo", Host: &herdr, Reason: "pane_without_agent"}, 0},
		{missingMember{Name: "Bravo", Host: &herdr, Reason: "maybe_taken_out"}, 0},
	} {
		report.others = []missingMember{test.member}
		if status := report.ExitStatus(); status != test.want {
			t.Fatalf("%s: exit %d, want %d", test.member.Reason, status, test.want)
		}
	}
}

func TestTheQuestionNamesAHostThatCannotOpenMembers(t *testing.T) {
	var asked strings.Builder
	ask := guide{in: bufio.NewReader(strings.NewReader("1\n")), out: &asked}
	if _, _, err := ask.place(everybody{}, []templateHost{{name: "pty"}}, "", map[string]string{"herdr": "its driver cannot open panes yet"}, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked.String(), "Not possible now:\n  everybody in herdr: its driver cannot open panes yet\n") {
		t.Fatal(asked.String())
	}
}

func TestTheQuestionSaysThatSplitsBecomeTabs(t *testing.T) {
	split := restorePart{source: workspace.Source{Host: "tmux", Document: workspace.Document{Snapshot: workspace.Snapshot{
		Panes: []workspace.SnapshotPane{{Window: "@1"}, {Window: "@1"}, {Window: "@2"}},
	}}}}
	var asked strings.Builder
	ask := guide{in: bufio.NewReader(strings.NewReader("1\n")), out: &asked}
	if _, _, err := ask.place(everybody{parts: []restorePart{split}}, []templateHost{{name: "tmux"}, {name: "rex"}}, "", nil, false); err != nil {
		t.Fatal(err)
	}
	if text := asked.String(); strings.Count(text, "; the panes of 1 split window become separate tabs)") != 1 || !strings.Contains(text, "everybody in tmux\n") {
		t.Fatal(text)
	}
}

// The question counts what another host leaves closed, and only for that host.
func TestTheQuestionSaysWhatAnotherHostLeavesClosed(t *testing.T) {
	part := restorePart{source: savedPlaces("tmux", "/tmux/socket", "rex", "ann", ".", ".+bob"), closed: map[string]bool{"%1": true, "%2": true}}
	found := everybody{parts: []restorePart{part}}
	var asked strings.Builder
	ask := guide{in: bufio.NewReader(strings.NewReader("1\n")), out: &asked}
	if _, _, err := ask.place(found, []templateHost{{name: "tmux"}, {name: "rex"}}, "", nil, false); err != nil {
		t.Fatal(err)
	}
	if text := asked.String(); !strings.Contains(text, "everybody in tmux\n") ||
		!strings.Contains(text, "everybody in rex  (one tab for each member or pane of another host; not opened: 2 plain shells and TMT commands)\n") {
		t.Fatal(text)
	}
	if got := placesOf(found.into("rex").parts[0].source); got != "ann@tmux/tmux bob@tmux/tmux" {
		t.Fatalf("rex opens %q", got)
	}
	if got := placesOf(found.into("tmux").parts[0].source); got != placesOf(part.source) {
		t.Fatalf("tmux opens %q", got)
	}
}

// "No workspace has been saved yet" is not true advice for members of a host
// whose workspace is never saved (#8731).
func TestMembersOfAHostThatIsNotSavedAreNamedAsThat(t *testing.T) {
	row := func(name, host string) bindingPresence {
		return bindingPresence{identity: &core.Identity{ID: core.IdentityID(name), Name: core.Name(name)},
			binding: &core.Binding{Server: core.ServerEvidence{Host: host}}}
	}
	want := "The place of these members is herdr, and " + flavor.Binary + " has saved no workspace of that host: Alpha, Bravo. Nothing was restored. To start one again, run " +
		flavor.Binary + " resume -- <name> in a pane there."
	if text := unsavedText([]bindingPresence{row("Alpha", "herdr"), row("Bravo", "herdr"), row("Charlie", "tmux"), {identity: &core.Identity{Name: "Delta"}}}); text != want {
		t.Errorf("text = %q\nwant   %q", text, want)
	}
	if text := unsavedText([]bindingPresence{row("Alpha", "tmux"), row("Bravo", "pty")}); text != "" {
		t.Errorf("hosts that are saved: %q", text)
	}
}
