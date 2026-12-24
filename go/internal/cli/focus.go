package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

var focusDirections = []string{
	string(tmux.SwapLeft), string(tmux.SwapRight), string(tmux.SwapUp), string(tmux.SwapDown),
}

func focusUsage(inv invocation, args []string) string {
	direction, into := inv.options["into"]
	if into && !slices.Contains(focusDirections, direction) {
		message := fmt.Sprintf("error: invalid value '%s' for '--into <into>'\n  [possible values: %s]\n",
			direction, strings.Join(focusDirections, ", "))
		if nearest := focusDirectionSuggestion(direction); nearest != "" {
			message += fmt.Sprintf("\n  tip: a similar value exists: '%s'\n", nearest)
		}
		return message
	}
	client, target := inv.has("client"), len(inv.operands) != 0
	if client && !into && !target || target && !client {
		return ""
	}
	// The native diagnostic shows the first conflicting argument as typed and
	// keeps the order of the retained flags in its usage line.
	first := ""
	var conflicting []string
	for _, arg := range args {
		if arg != "json" && first == "" {
			first = arg
		}
		if arg == "into" || arg == "target" {
			conflicting = append(conflicting, focusArgumentLabel(arg))
		}
	}
	usage := flavor.Binary + " focus"
	for _, arg := range args {
		if arg == "json" || arg == "client" && first == "client" || arg == "into" && first != "client" {
			usage += " " + focusArgumentLabel(arg)
		}
	}
	if !client {
		return "error: the following required arguments were not provided:\n  <target>\n\nUsage: " + usage + " <target>\n"
	}
	operand := "[target]"
	var message string
	switch {
	case first != "client":
		message = fmt.Sprintf("error: the argument '%s' cannot be used with '--client'\n", focusArgumentLabel(first))
		if target {
			operand = "<target>"
		}
	case len(conflicting) == 1:
		message = fmt.Sprintf("error: the argument '--client' cannot be used with '%s'\n", conflicting[0])
	default:
		message = "error: the argument '--client' cannot be used with:\n  " + strings.Join(conflicting, "\n  ") + "\n"
	}
	return message + "\nUsage: " + usage + " " + operand + "\n"
}

func focusArgumentLabel(arg string) string {
	switch arg {
	case "target":
		return "[target]"
	case "into":
		return "--into <into>"
	default:
		return "--" + arg
	}
}

func focusDirectionSuggestion(value string) string {
	nearest, best := "", 0.7
	text := []rune(value)
	for _, direction := range focusDirections {
		score := jaroSimilarity(text, []rune(direction))
		if score > 0.7 && score >= best {
			nearest, best = direction, score
		}
	}
	return nearest
}

// Native Clap compares possible values by Jaro similarity.
func jaroSimilarity(value, candidate []rune) float64 {
	window := max(max(len(value), len(candidate))/2-1, 0)
	matched := make([]bool, len(candidate))
	inOrder := make([]rune, 0, len(candidate))
	for i, ch := range value {
		for j := max(0, i-window); j < min(len(candidate), i+window+1); j++ {
			if !matched[j] && ch == candidate[j] {
				matched[j] = true
				inOrder = append(inOrder, ch)
				break
			}
		}
	}
	matches := len(inOrder)
	if matches == 0 {
		return 0
	}
	var index, reordered int
	for i, ch := range candidate {
		if matched[i] {
			if ch != inOrder[index] {
				reordered++
			}
			index++
		}
	}
	count := float64(matches)
	return (count/float64(len(value)) + count/float64(len(candidate)) + float64(matches-reordered/2)/count) / 3
}

func focusHostUnsupported(swap bool) *output.Failure {
	message := "No tmux client can be focused for this invocation: run it inside tmux, from a pane with an attached client. Nothing changed."
	if swap {
		message = "This host cannot swap panes for this invocation: use a verified caller pane and another target on the same server. Nothing changed."
	}
	return bindingFailure("HOST_UNSUPPORTED", message, 1)
}

// focusElsewhere refuses a member that this client cannot show, and names the
// command that does.
func (app application) focusElsewhere(entry bindingEntry) *output.Failure {
	if entry.identity == nil || entry.binding == nil {
		return focusHostUnsupported(false)
	}
	failure := bindingFailure("HOST_UNSUPPORTED", fmt.Sprintf("%s runs in %s, which this command cannot show from here. Nothing changed.",
		entry.identity.Name, entry.binding.Server.Host), 1)
	switch entry.binding.Server.Host {
	case "tmux", "pty":
		failure.Suggestion = "Go to it in a terminal with: " + newBindingCLI(app.store, app.caller.lookup).reachCommand(entry.identity.Name, *entry.binding)
	default:
		failure.Suggestion = "Go to it inside " + entry.binding.Server.Host + " with: " + flavor.Binary + " focus -- " + core.CommandWord(string(entry.identity.Name))
	}
	return failure
}

// askToActivate asks the person at this terminal once. The board shows the same
// question with keys of its own and answers it here (ptyprotocol.ActivateQuestion).
func (app application) askToActivate(name core.Name, stderr io.Writer) (bool, *output.Failure) {
	text := fmt.Sprintf("%s is not the active pane of its tmux window. To show it here, that pane becomes the active one for everybody who looks at this window.\n"+
		"Or go to it in a terminal with: %s focus -- %s\n%s", name, flavor.Binary, core.CommandWord(string(name)), ptyprotocol.ActivateQuestion)
	// What was typed before the question is not its answer.
	if err := process.DropTerminalInput(app.stdin); err != nil {
		return false, bindingFailure("INPUT_ERROR", "Could not ask at this terminal. Nothing changed.", 1)
	}
	if _, err := io.WriteString(stderr, text); err != nil {
		return false, bindingFailure("OUTPUT_ERROR", "Could not ask at this terminal. Nothing changed.", 1)
	}
	agreed, err := readConsentAnswer(app.stdin, false)
	if err != nil {
		return false, bindingFailure("INPUT_ERROR", "Could not read the answer. Nothing changed.", 1)
	}
	return agreed, nil
}

// showFailure says why tmux showed the member no longer, or not at all.
func (app application) showFailure(entry bindingEntry, err error) *output.Failure {
	name := entry.identity.Name
	command := newBindingCLI(app.store, app.caller.lookup).reachCommand(name, *entry.binding)
	message := fmt.Sprintf("tmux could not show %s here, or its client ended early. The member was not stopped.", name)
	if errors.Is(err, tmux.ErrViewOldTmux) {
		message = fmt.Sprintf("%s can be shown here without a change for its other clients only by tmux 3.6 or newer. Nothing changed.", name)
	}
	failure := bindingFailure("ATTACH_FAILED", message, 1)
	failure.Suggestion = "Go to it in a terminal with: " + command
	return failure
}

func focusChanged() *output.Failure {
	return bindingFailure("RECONCILIATION_FAILED", "Could not verify the selected pane. Inspect the client before retrying.", 1)
}

func focusInactive(target string) *output.Failure {
	return bindingFailure("NAME_NOT_FOUND", fmt.Sprintf("Identity '%s' is not active.", target), 3)
}

func focusStoreFailure() *output.Failure {
	return bindingFailure("IDENTITY_ERROR", "Could not read identity storage.", 1)
}

func (app application) runFocus(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	return app.focusOrView(ctx, root, inv, false, stdout, stderr)
}

// focusOrView goes to a member. From outside tmux, separate shows a tmux
// member without a change for its other clients; otherwise its session goes there.
func (app application) focusOrView(ctx context.Context, root home.Root, inv invocation, separate bool, stdout, stderr io.Writer) int {
	swap := inv.has("into")
	external, failure := app.externalFocusSelection(ctx, root)
	if failure != nil {
		return publish(stdout, stderr, failure, inv.json)
	}
	if selected := external.Caller; selected != nil {
		switch {
		case swap:
			return publish(stdout, stderr, focusHostUnsupported(true), inv.json)
		case inv.has("client"):
			return publish(stdout, stderr, focusClientReport(selected.Viewer, selected.PaneID), inv.json)
		}
	}
	var caller tmux.TmuxCaller
	var hasCaller bool
	if app.caller.lookup != nil && app.tmux != nil {
		caller, hasCaller = focusCaller(app.caller.lookup)
	}
	outside := external.Caller == nil && !hasCaller
	if outside && (swap || inv.has("client")) || swap && caller.PaneID == "" {
		return publish(stdout, stderr, focusHostUnsupported(swap), inv.json)
	}
	var client tmux.Client
	var view tmux.ClientView
	if swap || inv.has("client") {
		var err error
		client, view, err = app.focusClient(ctx, caller, swap)
		if err != nil {
			return publish(stdout, stderr, focusHostUnsupported(swap), inv.json)
		}
		if inv.has("client") {
			return publish(stdout, stderr, focusClientReport(view.Name, view.PaneID), inv.json)
		}
	}

	selector := inv.operands[0]
	var terminal bindingEntry
	interactive := !inv.json && app.interactiveTerminal(stdout, stderr)
	if outside && !interactive && app.store == nil {
		// Nothing is recorded yet, and this refusal records nothing.
		if _, err := os.Lstat(root.Database); err != nil {
			return publish(stdout, stderr, focusHostUnsupported(false), inv.json)
		}
	}
	report := withIdentityStore(ctx, root, app.store, focusStoreFailure(), func(store ports.Store) output.Report {
		entry, direct, failure := focusSelectionWithTargets(ctx, store, selector, external.Targets)
		if failure != nil {
			return failure
		}
		if outside && !interactive {
			return app.focusElsewhere(entry)
		}
		if entry.binding != nil && entry.binding.Server.Host == "pty" {
			if swap {
				return focusHostUnsupported(true)
			}
			if failure := app.attachInteraction(inv.json, stdout, stderr); failure != nil {
				return failure
			}
			terminal = entry
			return nil
		}
		if external.Caller != nil {
			return focusExternalTarget(ctx, root, external, selector, entry, direct, app.caller.lookup)
		}
		if !hasCaller {
			switch {
			case !direct && entry.identity == nil:
				return identityMissing(selector)
			case !direct && entry.binding == nil:
				return focusInactive(selector)
			case entry.binding == nil || entry.binding.Server.Host != "tmux":
				return app.focusElsewhere(entry)
			}
			var err error
			if client, err = app.tmux(); err != nil {
				return app.focusElsewhere(entry)
			}
			if _, failure := plainFocusTarget(ctx, root, store, client, entry.binding.Server.Socket, selector, entry, direct); failure != nil {
				return failure
			}
			terminal = entry
			return nil
		}
		if !swap {
			// Native resolves the target before it looks for the invoking
			// client (focus_command.rs run :131, tmux/focus.rs focus_pane
			// :174-189): a missing target is reported as such even when no
			// client shows the caller's session.
			var err error
			if client, err = app.tmux(); err != nil {
				return focusHostUnsupported(false)
			}
		}
		if !swap && !direct && entry.binding != nil && entry.binding.Server.Host == "tmux" && entry.binding.Server.Socket != caller.Socket {
			return app.focusElsewhere(entry)
		}
		return focusTmux(ctx, root, store, inv, client, caller, view, entry, direct)
	})
	if report != nil {
		return publish(stdout, stderr, report, inv.json)
	}
	out, _ := stdout.(*os.File)
	if terminal.binding.Server.Host == "tmux" {
		diagnostics, _ := stderr.(*os.File)
		pane := ports.PaneRef{Server: terminal.binding.Server.Socket, PaneID: terminal.binding.PaneID}
		var err error
		switch {
		case separate:
			err = client.View(ctx, pane, false, app.stdin, out, diagnostics)
		default:
			err = client.Attach(ctx, pane, app.stdin, out, diagnostics)
		}
		if errors.Is(err, tmux.ErrViewOtherPane) {
			agreed, failure := app.askToActivate(terminal.identity.Name, stderr)
			if failure != nil {
				return publish(stdout, stderr, failure, false)
			}
			if !agreed {
				_, _ = io.WriteString(stderr, "Nothing changed.\n")
				return 0
			}
			// The person took a while: the pane has to be the member's still.
			report := withIdentityStore(ctx, root, app.store, focusStoreFailure(), func(store ports.Store) output.Report {
				entry, direct, failure := focusSelectionWithTargets(ctx, store, selector, external.Targets)
				if failure != nil {
					return failure
				}
				if entry.binding == nil || entry.binding.Server != terminal.binding.Server || entry.binding.PaneID != terminal.binding.PaneID {
					return focusChanged()
				}
				if _, failure := plainFocusTarget(ctx, root, store, client, pane.Server, selector, entry, direct); failure != nil {
					return failure
				}
				return nil
			})
			if report != nil {
				return publish(stdout, stderr, report, false)
			}
			err = client.View(ctx, pane, true, app.stdin, out, diagnostics)
		}
		var kept *tmux.ViewKept
		if errors.As(err, &kept) {
			// Its end would have ended the member.
			name := terminal.identity.Name
			_, _ = fmt.Fprintf(stderr, "The tmux session of %s was closed in the meantime. %s runs on in the tmux session %s.\n", name, name, kept.Session)
			_ = clistyle.WriteHint(stderr, outputTerminal(stderr), "go to it with: "+flavor.Binary+" attach -- "+core.CommandWord(string(name)))
			return 0
		}
		if err != nil {
			return publish(stdout, stderr, app.showFailure(terminal, err), false)
		}
		return 0
	}
	return app.attachEntry(ctx, root, terminal, false, out, stdout, stderr)
}

func focusSelection(ctx context.Context, store ports.Store, selector string) (bindingEntry, bool, *output.Failure) {
	return focusSelectionWithTargets(ctx, store, selector, core.HostTargets{})
}

func focusSelectionWithTargets(ctx context.Context, store ports.Store, selector string,
	targets core.HostTargets,
) (bindingEntry, bool, *output.Failure) {
	var direct bool
	var entry bindingEntry
	pane := core.TargetText(selector)
	paneHost, _ := targets.PaneIDHost(pane)
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		direct, err = targets.AddressesPane(tx.Identities(), selector)
		if err != nil {
			return err
		}
		if !direct {
			entry.identity, err = targets.ResolveIdentity(tx.Identities(), selector)
			if err != nil {
				return err
			}
			if entry.identity != nil {
				entry.binding, err = tx.Bindings().FindByIdentity(entry.identity.ID)
			} else {
				// As in native resolve_focus_target, existing names win over
				// a host driver's opaque pane ID.
				direct = paneHost != "" && paneHost != "tmux" && paneHost != "pty"
			}
		} else if paneHost == "pty" {
			entry, err = readPTYBindingEntry(tx, pane)
		}
		return err
	})
	if err != nil {
		return bindingEntry{}, false, focusStoreFailure()
	}
	if direct && paneHost == "pty" && entry.identity == nil {
		return bindingEntry{}, false, bindingPaneMissing(selector)
	}
	return entry, direct, nil
}

func (app application) focusClient(ctx context.Context, caller tmux.TmuxCaller, swap bool) (tmux.Client, tmux.ClientView, error) {
	client, err := app.tmux()
	if err != nil {
		return tmux.Client{}, tmux.ClientView{}, err
	}
	if swap {
		view, err := client.SwapInvokerClient(ctx, caller)
		return client, view, err
	}
	view, err := client.InvokerClient(ctx, caller)
	return client, view, err
}

func focusTmux(ctx context.Context, root home.Root, store ports.Store, inv invocation, client tmux.Client, caller tmux.TmuxCaller,
	view tmux.ClientView, entry bindingEntry, direct bool,
) output.Report {
	if inv.has("into") {
		target, failure := focusTarget(ctx, root, store, client, caller.Socket, inv.operands[0], entry, direct)
		if failure != nil {
			if failure.Code == "HOST_UNSUPPORTED" {
				return focusHostUnsupported(true)
			}
			return failure
		}
		if target.Pane.PaneID == caller.PaneID {
			return focusHostUnsupported(true)
		}
		moved, err := client.SwapInto(ctx, caller, view, target, tmux.SwapDirection(inv.options["into"]))
		switch {
		case errors.Is(err, tmux.ErrInvokerClient):
			return focusHostUnsupported(true)
		case errors.Is(err, tmux.ErrNoNeighbour):
			return bindingFailure("PANE_NOT_FOUND", "No visible neighbouring pane in that direction; nothing changed.", 3)
		case err != nil:
			return focusChanged()
		default:
			return focusSwapReport(moved)
		}
	}

	pane, failure := plainFocusTarget(ctx, root, store, client, caller.Socket, inv.operands[0], entry, direct)
	if failure != nil {
		return failure
	}
	before, err := client.FocusPane(ctx, caller, pane)
	switch {
	case errors.Is(err, tmux.ErrInvokerClient):
		return focusHostUnsupported(false)
	case errors.Is(err, tmux.ErrPaneNotFound):
		return bindingFailure("PANE_NOT_FOUND", fmt.Sprintf("Pane '%s' was not found.", pane), 3)
	case err != nil:
		return focusChanged()
	default:
		return focusPaneReport(pane, &before.PaneID, before.Name)
	}
}

// plainFocusTarget takes the ordinary scoped snapshot for a pane and the
// recorded presence read for a name (native target.rs:95–113,135–168).
// Only a bound target needs the additional presence probe before focus.
func plainFocusTarget(ctx context.Context, root home.Root, store ports.Store, client tmux.Client, socket, selector string,
	entry bindingEntry, direct bool,
) (string, *output.Failure) {
	if !direct && entry.identity == nil {
		return "", identityMissing(selector)
	}
	if !direct && entry.binding == nil {
		return "", focusInactive(selector)
	}
	var pane ports.PaneRef
	var proof core.EndpointProbe
	if direct {
		ref, err := client.ResolvePane(ctx, socket, selector)
		if errors.Is(err, tmux.ErrPaneNotFound) {
			return "", bindingPaneMissing(selector)
		}
		if err != nil {
			return "", focusChanged()
		}
		pane = ref
		proof, err = client.SnapshotPane(ctx, pane)
		if err != nil {
			return "", focusChanged()
		}
		if proof.State != core.EndpointProbeLive || len(proof.Panes) != 1 {
			return "", bindingPaneMissing(selector)
		}
		if proof.Panes[0].Marker == nil {
			return pane.PaneID, nil
		}
		entry, err = focusBindingAt(ctx, store, proof.Server, pane.PaneID)
		if err != nil {
			return "", focusStoreFailure()
		}
	} else {
		if entry.binding.Server.Host != "tmux" || entry.binding.Server.Socket != socket {
			return "", focusHostUnsupported(false)
		}
		pane = ports.PaneRef{Server: socket, PaneID: entry.binding.PaneID}
		var err error
		proof, err = client.ProbeBindings(ctx, entry.binding.Server, []string{pane.PaneID})
		if err != nil {
			return "", focusChanged()
		}
	}
	if entry.identity == nil || entry.binding == nil {
		return "", focusChanged()
	}
	state, _ := core.EvaluateBinding(*entry.identity, entry.binding, proof)
	if state != core.BindingActive {
		if !direct && state == core.BindingEndpointLost {
			return "", reconcileObservedMissingFocusTarget(ctx, root, store, selector, entry, proof)
		}
		return "", focusChanged()
	}
	if !direct {
		current, err := focusBindingAt(ctx, store, proof.Server, pane.PaneID)
		if err != nil {
			return "", focusStoreFailure()
		}
		if current.identity == nil || current.binding == nil || !sameBindingEntryForCLI(entry, current) {
			return "", focusChanged()
		}
	}
	// Native verifies the binding is present once before the switch
	// (host/driver.rs:346–368). This is still target proof, not a client reread.
	present, err := client.ProbeBindings(ctx, entry.binding.Server, []string{pane.PaneID})
	if err != nil {
		return "", focusChanged()
	}
	if state, _ := core.EvaluateBinding(*entry.identity, entry.binding, present); state != core.BindingActive {
		return "", focusChanged()
	}
	return pane.PaneID, nil
}

func focusCaller(lookup func(string) (string, bool)) (tmux.TmuxCaller, bool) {
	value, _ := lookup("TMUX")
	pane, _ := lookup("TMUX_PANE")
	socket, pid, session, ok := parseTmuxClaim(value)
	if !ok || pane != "" && !validCallerPane(pane) {
		return tmux.TmuxCaller{}, false
	}
	return tmux.TmuxCaller{Socket: socket, ServerPID: pid, PaneID: pane, SessionID: "$" + session}, true
}

func focusTarget(ctx context.Context, root home.Root, store ports.Store, client tmux.Client, socket, selector string,
	entry bindingEntry, direct bool,
) (tmux.PaneSnapshot, *output.Failure) {
	var err error
	var pane ports.PaneRef
	if direct {
		pane, err = client.ResolvePane(ctx, socket, core.TargetText(selector))
		if errors.Is(err, tmux.ErrPaneNotFound) {
			return tmux.PaneSnapshot{}, bindingPaneMissing(selector)
		}
		if err != nil {
			return tmux.PaneSnapshot{}, focusChanged()
		}
	} else {
		if entry.identity == nil {
			return tmux.PaneSnapshot{}, identityMissing(selector)
		}
		if entry.binding == nil {
			return tmux.PaneSnapshot{}, focusInactive(selector)
		}
		if entry.binding.Server.Host != "tmux" || entry.binding.Server.Socket != socket {
			return tmux.PaneSnapshot{}, focusHostUnsupported(false)
		}
		pane = ports.PaneRef{Server: socket, PaneID: entry.binding.PaneID}
	}
	seen, err := client.Discover(ctx, socket, pane.PaneID)
	if err == nil && !seen.Truncated && len(seen.Candidates) == 0 {
		if direct {
			return tmux.PaneSnapshot{}, bindingPaneMissing(selector)
		}
		return tmux.PaneSnapshot{}, reconcileMissingFocusTarget(ctx, root, store, client, selector, entry)
	}
	if err != nil || seen.Truncated || len(seen.Candidates) != 1 {
		return tmux.PaneSnapshot{}, focusChanged()
	}
	target := seen.Candidates[0]
	if target.Pane != pane || target.Linked || target.Reason != "" {
		return tmux.PaneSnapshot{}, focusChanged()
	}
	if direct && target.Marker == nil {
		return target, nil
	}
	verified, err := focusBindingAt(ctx, store, target.Server, pane.PaneID)
	if err != nil {
		return tmux.PaneSnapshot{}, focusStoreFailure()
	}
	if verified.identity == nil || verified.binding == nil || !direct && !sameBindingEntryForCLI(entry, verified) {
		return tmux.PaneSnapshot{}, focusChanged()
	}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: target.Server, Panes: []core.PaneObservation{{
		ID: pane.PaneID, PID: target.Process.PID, Incarnation: &target.Process.StartIdentity, Marker: target.Marker,
	}}}
	state, _ := core.EvaluateBinding(*verified.identity, verified.binding, probe)
	if state != core.BindingActive {
		return tmux.PaneSnapshot{}, focusChanged()
	}
	return target, nil
}

func focusBindingAt(ctx context.Context, store ports.Store, server core.ServerEvidence, pane string) (bindingEntry, error) {
	var verified bindingEntry
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		verified.binding, err = tx.Bindings().FindByEndpoint(core.EndpointKey{
			Host: server.Host, ServerID: server.ID, PaneID: pane,
		})
		if err != nil || verified.binding == nil {
			return err
		}
		verified.identity, err = tx.Identities().FindByID(verified.binding.IdentityID)
		return err
	})
	return verified, err
}

// An empty pane lookup alone does not prove loss. Use the recorded server
// and exact pane to reconcile, then classify against the committed record.
func reconcileMissingFocusTarget(ctx context.Context, root home.Root, store ports.Store, client tmux.Client, selector string, entry bindingEntry) *output.Failure {
	probe, err := client.ProbeBindings(ctx, entry.binding.Server, []string{entry.binding.PaneID})
	if err != nil {
		return focusChanged()
	}
	return reconcileObservedMissingFocusTarget(ctx, root, store, selector, entry, probe)
}

func reconcileObservedMissingFocusTarget(ctx context.Context, root home.Root, store ports.Store, selector string, entry bindingEntry, probe core.EndpointProbe) *output.Failure {
	state, _ := core.EvaluateBinding(*entry.identity, entry.binding, probe)
	if state != core.BindingEndpointLost {
		return focusChanged()
	}
	current, err := reconcileTargetEntry(ctx, root, store, entry, probe)
	if err != nil {
		return focusStoreFailure()
	}
	if current.entry.identity == nil {
		return identityMissing(selector)
	}
	if current.entry.binding != nil {
		return focusChanged()
	}
	return focusInactive(selector)
}

func focusClientReport(viewer, pane string) output.Report {
	return bindingReport{document: struct {
		Client string `json:"client"`
		Pane   string `json:"pane"`
	}{viewer, pane}, render: func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "Client %s shows %s.\n", viewer, pane)
		return err
	}}
}

type focusPaneDocument struct {
	Pane string `json:"pane"`
}

func focusPaneReport(pane string, previous *string, viewer string) output.Report {
	var from *focusPaneDocument
	if previous != nil {
		from = &focusPaneDocument{*previous}
	}
	return bindingReport{document: struct {
		Focused focusPaneDocument  `json:"focused"`
		From    *focusPaneDocument `json:"from"`
		Client  string             `json:"client"`
	}{focusPaneDocument{pane}, from, viewer}, render: func(w io.Writer) error {
		return success(w, "Focused "+pane)
	}}
}

func focusSwapReport(result tmux.SwapResult) output.Report {
	document := struct {
		Swapped *focusPaneDocument `json:"swapped"`
		With    focusPaneDocument  `json:"with"`
		Already bool               `json:"already,omitempty"`
	}{With: focusPaneDocument{result.Neighbour}, Already: result.Already}
	message := result.Target + " is already beside this pane"
	if !result.Already {
		document.Swapped = &focusPaneDocument{result.Target}
		message = fmt.Sprintf("Swapped %s with %s", result.Target, result.Neighbour)
	}
	return bindingReport{document: document, render: func(w io.Writer) error {
		return success(w, message)
	}}
}
