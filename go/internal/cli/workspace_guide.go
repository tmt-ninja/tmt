package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// guidedRows bounds the list a person chooses from; every snapshot stays in
// tmt workspace ls.
const guidedRows = 9

// savedChoice is one line of the list.
type savedChoice struct {
	host, socket string
	entry        workspace.SnapshotEntry
	fullest      bool
}

func (c savedChoice) selector() string {
	if c.entry.Generation != nil {
		return *c.entry.Generation
	}
	if c.entry.Name != nil {
		return *c.entry.Name
	}
	return ""
}

func (c savedChoice) origin(many bool) string {
	if c.host == "pty" {
		return "built-in"
	}
	if many {
		return c.host + " " + c.socket
	}
	return c.host
}

// savedChoices lists what every store can restore: per store the default choice, the
// fullest and the named ones, then the latest until the list is full.
// A store that cannot be read is named and does not hide the others.
func savedChoices(root home.Root) (choices []savedChoice, unread []string) {
	type store struct {
		host, socket string
		entries      []workspace.SnapshotEntry
	}
	var stores []store
	for _, server := range workspace.AllServers(root) {
		entries, err := workspace.Inventory(root, workspace.ServerAddress(server.Host, server.Socket))
		if err != nil {
			unread = append(unread, server.Host+" "+server.Socket+": "+err.Error())
			continue
		}
		stores = append(stores, store{server.Host, server.Socket, entries})
	}
	if entries, err := workspace.InventoryBuiltin(root); err != nil {
		unread = append(unread, "built-in: "+err.Error())
	} else {
		stores = append(stores, store{"pty", "", entries})
	}
	var first, rest []savedChoice
	for _, store := range stores {
		best := -1
		for i, entry := range store.entries {
			if entry.Agents == 0 {
				continue
			}
			// Entries come latest first, so the latest of equals is kept.
			if best < 0 || entry.Agents > store.entries[best].Agents ||
				entry.Agents == store.entries[best].Agents && entry.Panes > store.entries[best].Panes {
				best = i
			}
		}
		latest := true
		for i, entry := range store.entries {
			if entry.Agents == 0 {
				continue
			}
			choice := savedChoice{host: store.host, socket: store.socket, entry: entry, fullest: i == best}
			if choice.fullest || latest || entry.Name != nil && entry.Generation == nil {
				first = append(first, choice)
			} else {
				rest = append(rest, choice)
			}
			latest = false
		}
	}
	newest := func(a, b savedChoice) int { return cmp.Compare(b.entry.CapturedAtMs, a.entry.CapturedAtMs) }
	slices.SortStableFunc(first, newest)
	slices.SortStableFunc(rest, newest)
	choices = append(first, rest...)
	choices = choices[:min(len(choices), guidedRows)]
	slices.SortStableFunc(choices, newest)
	return choices, unread
}

// guide asks one question at a time on the person's terminal.
type guide struct {
	in  io.Reader
	out io.Writer
}

var errGuideStopped = errors.New("stopped")

// line reads one bounded answer; the end of input stops the restore.
func (g guide) line() (string, error) {
	var answer []byte
	var token [1]byte
	for {
		if _, err := io.ReadFull(g.in, token[:]); err != nil {
			fmt.Fprintln(g.out)
			return "", errGuideStopped
		}
		if token[0] == '\n' {
			return strings.TrimSpace(string(answer)), nil
		}
		if len(answer) < 256 {
			answer = append(answer, token[0])
		}
	}
}

// choose returns the index of the picked row; Enter takes the marked one.
func (g guide) choose(question string, count, marked int) (int, error) {
	for {
		if err := process.WriteQuestion(g.in, g.out, fmt.Sprintf("%s [%d, Enter = %d, q = stop] ", question, count, marked+1)); err != nil {
			return 0, err
		}
		answer, err := g.line()
		if err != nil {
			return 0, err
		}
		switch strings.ToLower(answer) {
		case "":
			return marked, nil
		case "q", "quit", "n", "no":
			return 0, errGuideStopped
		}
		if picked, err := strconv.Atoi(answer); err == nil && picked >= 1 && picked <= count {
			return picked - 1, nil
		}
		fmt.Fprintf(g.out, "Type a number from 1 to %d, Enter, or q.\n", count)
	}
}

// confirm asks whether to go on; Enter does.
func (g guide) confirm(question string) error {
	for {
		if err := process.WriteQuestion(g.in, g.out, question+" [Enter = yes, q = stop] "); err != nil {
			return err
		}
		answer, err := g.line()
		if err != nil {
			return err
		}
		switch strings.ToLower(answer) {
		case "", "y", "yes":
			return nil
		case "q", "quit", "n", "no":
			return errGuideStopped
		}
		question = "Press Enter to go on, or type q."
	}
}

func hostLabel(name string) string {
	if name == "pty" {
		return "built-in (no panes; open a member with " + flavor.Binary + " attach)"
	}
	return name
}

func counted(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// guideFor is the person's terminal, when there is one to ask on.
func (app application) guideFor(inv invocation, stderr io.Writer) (guide, bool) {
	diagnostic, terminal := stderr.(*os.File)
	interactive := !inv.json && app.stdin != nil && terminal &&
		clistyle.DetectInteraction(false, app.stdin, nil, diagnostic).Prompt() == clistyle.Interactive
	return guide{in: app.stdin, out: stderr}, interactive
}

func restoreDeclined() *output.Failure {
	return bindingFailure("WORKSPACE_RESTORE_DECLINED", "Nothing was restored.", 1)
}

// guidedSource is the snapshot the person names or picks. Picking one from the
// list, with its counts beside the others, is the consent for a smaller one.
func (app application) guidedSource(ask guide, root home.Root, inv invocation, stopped *output.Failure) (workspace.Source, *output.Failure) {
	if inv.selector() != "" || inv.has("expect") {
		source, failure := app.restoreSource(root, inv)
		if failure == nil && source.Document.RequiresConfirmation {
			describeHeadless(ask.out, source.Members(), inv.options["host"])
			if source.Host != "tmux" && source.Host != "pty" {
				// Only a tmux snapshot has a socket to name in the retry.
				inv.options = map[string]string{"host": source.Host}
			}
			failure = app.confirmSmallerWorkspace(inv, source.Document, inv.selector(), source.Socket, ask.out)
			source.Document.RequiresConfirmation = false
		}
		return source, failure
	}
	choices, unread := savedChoices(root)
	for _, reason := range unread {
		fmt.Fprintf(ask.out, "Could not read the saved workspaces of %s\n", reason)
	}
	if len(choices) == 0 {
		return workspace.Source{}, snapshotMissing("")
	}
	sockets := make(map[string]bool)
	for _, choice := range choices {
		if choice.socket != "" {
			sockets[choice.socket] = true
		}
	}
	now := wallClock{}.NowMs()
	marked := 0
	for i, choice := range choices {
		// The fullest snapshot of the store saved last: closing one session saves a
		// newer and smaller workspace, which is rarely the one to bring back.
		if choice.fullest && choice.host == choices[0].host && choice.socket == choices[0].socket {
			marked = i
		}
	}
	fmt.Fprintln(ask.out, "Saved workspaces:")
	if host := inv.options["host"]; host != "" {
		fmt.Fprintf(ask.out, "Members saved without a terminal will start with a terminal in %s.\n", hostLabel(host))
	}
	for i, choice := range choices {
		age := time.Duration(max(0, now-int64(choice.entry.CapturedAtMs))) * time.Millisecond
		note := ""
		if choice.entry.Name != nil && choice.entry.Generation == nil {
			note = "  named " + *choice.entry.Name
		}
		if choice.fullest {
			note += "  (most complete)"
		}
		fmt.Fprintf(ask.out, "  %d  %-9s %-11s %s, %s%s\n", i+1, clistyle.RelativeTime(age), choice.origin(len(sockets) > 1),
			counted(choice.entry.Agents, "member", "members"), counted(choice.entry.Panes, "pane", "panes"), note)
	}
	picked := marked
	if len(choices) > 1 {
		var err error
		if picked, err = ask.choose("Which one?", len(choices), marked); err != nil {
			return workspace.Source{}, stopped
		}
	}
	choice := choices[picked]
	selector := choice.selector()
	if choice.host == "pty" {
		source, err := workspace.AcquireBuiltinSource(root, selector, choice.entry.Digest)
		if err != nil {
			return workspace.Source{}, workspaceSnapshotFailure(err, "WORKSPACE_RESTORE_UNAVAILABLE", false)
		}
		source.Document.RequiresConfirmation = false
		return source, nil
	}
	source, err := workspace.AcquireSource(root, choice.host, choice.socket, selector, choice.entry.Digest)
	if err != nil {
		return workspace.Source{}, workspaceSnapshotFailure(err, "WORKSPACE_RESTORE_UNAVAILABLE", false)
	}
	source.Document.RequiresConfirmation = false
	if selector != "" {
		source.Name = &selector
	}
	return source, nil
}

// memberRunning tells who already runs when a restore begins. A pane that went on
// as a shell does not hold its member (#9137): tmt ls is asked once, for all.
func (app application) memberRunning(root home.Root) workspace.MemberRunning {
	var asked bool
	idle := make(map[core.BindingID]bool)
	return func(ctx context.Context, identity core.Identity, binding core.Binding) (bool, error) {
		holds, err := app.observeWorkspaceRestoreBinding(ctx, root, identity, binding)
		if !holds || err != nil {
			return holds, err
		}
		if !asked {
			asked = true
			rows, err := app.presentMembers(ctx, root)
			for _, row := range rows {
				if err == nil && row.presence == "active" && !memberRuns(row) {
					idle[row.binding.ID] = true
				}
			}
		}
		return !idle[binding.ID], nil
	}
}
