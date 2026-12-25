package cli

import (
	"context"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// A terminal that no host lends to a member, such as an extra terminal on the
// board: there is nothing to name, and an agent there runs in a terminal of its
// own. "this NAME" says so, and continues a stopped NAME once a person agrees.

const outsideMembers = "This terminal belongs to no member"

// outsideMembersHere: nothing says that the caller is in a member's place.
func (app application) outsideMembersHere(root home.Root) bool {
	if app.caller.lookup == nil || !app.callerOutsideAnyHost(root) {
		return false
	}
	_, job := app.caller.lookup("CLAUDE_JOB_DIR")
	return !job
}

// continueHere is "this NAME" of a stopped member that has a conversation. It
// asks, and a yes is the ordinary resume.
func (app application) continueHere(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) (int, bool) {
	if inv.path[0] != "name" || inv.json || inv.has("save") || len(inv.operands) != 1 || !app.outsideMembersHere(root) {
		return 0, false
	}
	if session, refused := callerSessionCoordinates(app.caller.lookup); session != nil || refused != "" {
		return 0, false
	}
	stopped, _ := app.namedOutside(ctx, root, inv.operands[0])
	if stopped == nil || stopped.Selected == nil ||
		app.askPerson(ctx, false, stderr)("Continue "+string(stopped.Identity.Name)+" here?") != saidYes {
		return 0, false
	}
	resume := invocation{path: []string{"resume"}, options: map[string]string{}, operands: []string{string(stopped.Identity.ID)}}
	defer app.watchClock(ctx, root)()
	return app.runMemberLaunch(ctx, root, resume, stdout, stderr, application.runResume), true
}

// namedOutside is a member that is stopped, or where its agent runs, and
// neither for a name that nobody has. A caller that is no member's leaves no
// database behind.
func (app application) namedOutside(ctx context.Context, root home.Root, name string) (stopped *core.ResumeSnapshot, running *output.Failure) {
	if app.store == nil {
		if _, err := os.Stat(root.Database); err != nil {
			return nil, nil
		}
	}
	if running = app.runningElsewhere(ctx, root, name); running != nil {
		return nil, running
	}
	stopped, _ = app.resumeSnapshot(ctx, root, name)
	return stopped, nil
}

// nameOutsideMembers words the refusal of "this" and "whoami" there, with the
// command that does what the caller wants.
func (app application) nameOutsideMembers(ctx context.Context, root home.Root, report output.Report, inv invocation) output.Report {
	failure, ok := report.(*output.Failure)
	if !ok || failure == nil || failure.Code != "PANE_NOT_FOUND" || !app.outsideMembersHere(root) {
		return report
	}
	worded := *failure
	if inv.path[0] == "whoami" {
		worded.Message = outsideMembers + "."
		return &worded
	}
	worded.Message = outsideMembers + ", so there is nothing to name here."
	if len(inv.operands) == 0 {
		worded.Suggestion = startCommand("<name>", "claude")
		return &worded
	}
	name := inv.operands[0]
	word := core.CommandWord(name)
	stopped, running := app.namedOutside(ctx, root, name)
	if running != nil {
		return running
	}
	resumable := stopped != nil && stopped.Selected != nil
	next := startCommand(word, "claude")
	if resumable {
		worded.Message = string(stopped.Identity.Name) + " is stopped, and this terminal belongs to no member. Nothing changed."
		next = "Continue it in a terminal of its own with: " + flavor.Binary + " resume -- " + word
	}
	if session, refused := callerSessionCoordinates(app.caller.lookup); session != nil || refused != "" {
		worded.Message = "TMT cannot take in the agent that already runs here: this terminal belongs to no member. Nothing changed."
		switch {
		case resumable || session == nil:
		case session.harness == core.DriverClaude:
			next = "Continue its conversation as " + name + " with: " + flavor.Binary + " run -- " + word +
				" claude --resume " + core.CommandWord(session.session.Session)
		default:
			next = startCommand(word, string(session.harness))
		}
		next = "Leave the agent first. " + next
	}
	worded.Suggestion = next
	return &worded
}

func startCommand(name, program string) string {
	return "Start an agent in a terminal of its own with: " + flavor.Binary + " run -- " + name + " " + program
}
