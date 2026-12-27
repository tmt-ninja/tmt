package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// shownUnsent is how much of an unsent text a question quotes.
const shownUnsent = 60

// confirmMove asks before a move stops an agent whose running turn or unsent text
// would be lost. Without a person at a terminal it refuses and names --now.
func (app application) confirmMove(ctx context.Context, root home.Root, store ports.Store, inv invocation,
	member core.ResumeSnapshot, stderr io.Writer,
) (asked bool, _ *output.Failure) {
	if inv.has("now") {
		return false, nil
	}
	view, err := readRestartView(ctx, store, member.Identity.ID)
	if err != nil {
		return false, bindingRejected(err)
	}
	if view == nil || view.binding == nil {
		return false, nil // The move itself says what changed.
	}
	name := string(member.Identity.Name)
	losses := app.moveLosses(ctx, root, view)
	if len(losses) == 0 {
		return false, nil
	}
	reason := fmt.Sprintf("Moving %s stops its agent: %s.", name, strings.Join(losses, ", and "))
	answer := notAsked
	if !inBuiltIn(app) {
		answer = app.askPerson(ctx, inv.json, stderr)(reason + " Move it now?")
	}
	switch answer {
	case saidYes:
		personAnswered(ctx)
		return true, nil
	case saidNo:
		failure := bindingFailure("MOVE_LOSES_WORK", name+" stays where it is.", 5)
		failure.Suggestion = "Go to it with: " + newBindingCLI(store, nil).reachCommand(member.Identity.Name, *view.binding)
		return false, failure
	}
	failure := bindingFailure("MOVE_LOSES_WORK", reason+" Nothing was stopped.", 5)
	failure.Suggestion = "Wait until it is idle with an empty input line, or move it now with: " + resumeWith(inv, "now", name)
	return false, failure
}

// confirmMoveFirst asks before a new terminal opens, in which nobody can answer.
func (app application) confirmMoveFirst(ctx context.Context, root home.Root, store ports.Store, inv invocation,
	member core.ResumeSnapshot, stderr io.Writer,
) *output.Failure {
	if !inv.has("move") || inv.has("driver") || member.PriorBinding == nil || !processAlive(ctx, member.PriorBinding.Session.Runtime) {
		return nil
	}
	asked, failure := app.confirmMove(ctx, root, store, inv, member, stderr)
	if asked {
		inv.options["now"] = ""
	}
	return failure
}

// moveLosses says what an agent that stops now does not finish.
func (app application) moveLosses(ctx context.Context, root home.Root, view *restartView) []string {
	working := memberWorking(ctx, root, view)
	var losses []string
	var screen string
	var err error
	read := false
	if classify := inputLineReader(view.current()); classify != nil && view.place() != core.HeadlessHost {
		read = true
		if screen, err = app.memberScreen(ctx, root, *view.binding); err == nil {
			// Its hooks can be late, or may not report at all.
			state := classify(ports.Screen{Text: screen})
			working = working || state == ports.DriverBusy || state == ports.DriverPrompt
		}
	}
	if working {
		losses = append(losses, "its running turn ends and does not go on")
	}
	if read && err != nil {
		losses = append(losses, "unsent text in its input line is lost, and its screen could not be read to see if there is any")
	} else if text := []rune(drivers.Unsent(screen)); len(text) != 0 {
		if len(text) > shownUnsent {
			text = append(text[:shownUnsent:shownUnsent], '…')
		}
		losses = append(losses, fmt.Sprintf("the unsent text in its input line is lost (%q)", string(text)))
	}
	return losses
}

func inputLineReader(driver core.DriverName) func(ports.Screen) ports.DriverState {
	switch driver {
	case core.DriverClaude:
		return claude.Driver{}.Classify
	case core.DriverCodex:
		return codex.Driver{}.Classify
	}
	return nil
}

func (app application) memberScreen(ctx context.Context, root home.Root, binding core.Binding) (string, error) {
	switch binding.Server.Host {
	case "tmux":
		client, err := app.tmux()
		if err != nil {
			return "", err
		}
		screen, err := client.Capture(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}, ports.CaptureOpts{Escape: true})
		return screen.Text, err
	case core.BuiltinHost:
		return pty.CapturePane(ctx, binding.Server.Socket, binding.PaneID, 0)
	}
	return host.CaptureExternalPane(ctx, root, process.Runner{}, binding.Server, binding.PaneID, 0)
}
