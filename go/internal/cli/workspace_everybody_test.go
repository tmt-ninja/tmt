package cli

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Every member that TMT knows and that does not run is named with a way back,
// also one without a recorded conversation. A name without any
// record is named too, because an old release could have lost it. A temporary
// name and a member that runs are not.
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
		"Left no_pane: resume -- Left", "Stale no_pane: resume --retry -- Stale", "Unlearned no_session: resume --new -- Unlearned", "Person no_agent: run Person <agent>",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("missing:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A failed start names one command, the one that works.
	retry := "cd /w && tmt resume --retry -- Failed"
	saved, _ = found.missingMembers(rows, map[string]memberOutcome{"Failed": {"failed", "failed (its conversation could not be opened; " + retry + ")", &retry}})
	if line := saved[0].line(); strings.Count(line, "resume") != 1 || *saved[0].NextStep != retry {
		t.Fatalf("a failed start names more than one command: %s", line)
	}
	if text := othersText(others); !strings.Contains(text, "Rex (rex)") || !strings.Contains(text, "In no pane now, and without a recorded conversation: Unlearned. To start one anew, run "+flavor.Binary+" resume --new <name>") {
		t.Fatalf("the text does not name them:\n%s", text)
	}
}
