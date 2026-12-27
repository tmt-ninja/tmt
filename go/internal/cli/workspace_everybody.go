package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// askedServerAge bounds the tmux servers a person is offered. An older one is
// named with its command.
const askedServerAge = 7 * 24 * time.Hour

// restorePart is one snapshot of a restore: what one host saved.
type restorePart struct {
	source  workspace.Source
	members []workspace.SourceMember
	// note is who else the store knows; the first part of a store carries it.
	note workspace.StoreNote
	// failure is why this part cannot open; it never stops the others.
	failure *output.Failure
	// closed are the panes without a member that a restore in the part's own host
	// would not open now, so no other host opens them either.
	closed map[string]bool
	// where is the host the caller named for the whole restore.
	where string
}

func (p restorePart) origin() string {
	if p.source.Host == "tmux" && p.source.Socket == "" {
		return "A tmux server that no readable file names"
	}
	return hostOrigin(p.source.Host, p.source.Socket)
}

func hostOrigin(host, socket string) string {
	switch host {
	case "pty":
		return "built-in"
	case "tmux":
		return "tmux " + socket
	}
	return host
}

// into is this part as the named host opens it.
func (p restorePart) into(host string) restorePart {
	if p.failure == nil && host != "" && host != p.source.Host {
		p.source = p.source.LeaveClosed(p.closed)
	}
	return p
}

func (e everybody) into(host string) everybody {
	e.parts = slices.Clone(e.parts)
	for i := range e.parts {
		e.parts[i] = e.parts[i].into(host)
	}
	return e
}

// lookClosed asks each host which panes without a member its own restore would
// not open: they are open there, a person closed them, or the host does not run.
func (app application) lookClosed(ctx context.Context, root home.Root, found *everybody) {
	found.parts = slices.Clone(found.parts)
	for i := range found.parts {
		part := &found.parts[i]
		if part.failure != nil || part.plain() || part.source.Host == "pty" {
			continue
		}
		part.closed = part.source.Closed(ctx, root, templateHost{name: part.source.Host, socket: part.source.Socket, root: root})
	}
}

// plain says that this part holds only windows without a member.
func (p restorePart) plain() bool { return p.source.Document.PlainOf != "" }

func (p restorePart) savedAt() uint64 { return p.source.Document.Snapshot.CapturedAtMs }

// everybody is what a restore without options opens: for the built-in host and
// for each other server the snapshot that its own restore would take.
type everybody struct {
	parts []restorePart
	// later are saved servers that this restore only names.
	later []restorePart
	// notOpened are windows with a plain pane that stay closed.
	notOpened []*workspace.WindowsNotOpened
	// left are snapshots whose members all open from another one.
	left []restorePart
	// noAgents says that a snapshot was found but none holds a member.
	noAgents bool
}

// findEverybody reads every store.
func (app application) findEverybody(root home.Root, asked bool) everybody {
	var found everybody
	var servers []restorePart
	for _, server := range workspace.AllServers(root) {
		source, err := workspace.AcquireSource(root, server.Host, server.Socket, "", "")
		part := restorePart{source: source}
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			part.failure = storeFailure(root, server.Host, server.Socket, err, "WORKSPACE_RESTORE_UNAVAILABLE")
		}
		servers = append(servers, part)
	}
	newest := func(a, b restorePart) int { return cmp.Compare(b.savedAt(), a.savedAt()) }
	slices.SortStableFunc(servers, newest)
	// Each host opens one server: the one saved last, in tmux the caller's own.
	main := make(map[string]int)
	own := app.ownTmuxSocket()
	for i, part := range servers {
		if _, chosen := main[part.source.Host]; !chosen || part.source.Host == "tmux" && part.source.Socket == own {
			main[part.source.Host] = i
		}
	}
	now := wallClock{}.NowMs()
	for i, part := range servers {
		recent := now-int64(part.savedAt()) < askedServerAge.Milliseconds()
		if i == main[part.source.Host] || asked && recent || part.failure != nil {
			found.parts = append(found.parts, part)
		} else if len(part.source.Members()) != 0 {
			found.later = append(found.later, part)
		}
	}
	for _, folder := range workspace.UnnamedStores(root) {
		found.parts = append(found.parts, restorePart{source: workspace.Source{Host: "tmux"}, failure: bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE",
			"None of its saved files can be read. They stay in "+folder+". To start a member by itself, run "+flavor.Binary+" resume <name>.", 1)})
	}
	builtin, err := workspace.AcquireBuiltinSource(root, "", "")
	if err == nil {
		found.parts = append(found.parts, restorePart{source: builtin})
	} else if !errors.Is(err, fs.ErrNotExist) {
		found.parts = append(found.parts, restorePart{source: workspace.Source{Host: "pty"},
			failure: storeFailure(root, "pty", "", err, "WORKSPACE_RESTORE_UNAVAILABLE")})
	}
	found.withRest(root)
	return found
}

// withRest adds the owed members that the first workspace of each store lacks.
// Each member belongs to the store that saw it last, and there to its newest
// workspace, so nobody is started twice.
func (e *everybody) withRest(root home.Root) {
	found := e
	var parts []restorePart
	seen := make(map[string]uint64)
	for _, part := range found.parts {
		if part.failure == nil {
			part.note = workspace.SavedStore(root, part.source.Host, part.source.Socket)
			for id, at := range part.note.Seen {
				seen[id] = max(seen[id], at)
			}
		}
		parts = append(parts, part)
		if part.failure == nil {
			more := workspace.Rest(root, part.source)
			plain, left := workspace.PlainWindows(root, part.source, more)
			if left != nil {
				found.notOpened = append(found.notOpened, left)
			}
			if plain != nil {
				more = append(more, *plain)
			}
			for _, rest := range more {
				parts = append(parts, restorePart{source: rest, note: workspace.StoreNote{Seen: part.note.Seen}})
			}
		}
	}
	// The first workspace of a store opens before the rest of it joins.
	slices.SortStableFunc(parts, func(a, b restorePart) int {
		if a.source.Document.Rest != b.source.Document.Rest {
			if a.source.Document.Rest {
				return 1
			}
			return -1
		}
		if a.plain() != b.plain() {
			if a.plain() {
				return 1
			}
			return -1
		}
		return cmp.Compare(b.savedAt(), a.savedAt())
	})
	claimed := make(map[string]bool)
	kept := parts[:0]
	for _, part := range parts {
		if part.failure != nil || part.plain() {
			kept = append(kept, part)
			continue
		}
		saved := len(part.source.Members())
		moved := make(map[string]bool)
		for _, member := range part.source.Members() {
			at, listed := part.note.Seen[member.ID]
			moved[member.ID] = listed && at < seen[member.ID]
		}
		part.source = part.source.Without(moved).Without(claimed)
		if part.members = part.source.Members(); len(part.members) == 0 {
			found.noAgents = found.noAgents || saved == 0
			found.left = append(found.left, part)
			continue
		}
		for _, member := range part.members {
			claimed[member.ID] = true
		}
		kept = append(kept, part)
	}
	found.parts = kept
}

// ownTmuxSocket is the server the caller's pane is in, or nothing.
func (app application) ownTmuxSocket() string {
	lookup := app.caller.lookup
	if lookup == nil {
		lookup = invoke.LookupEnv
	}
	claim, _ := lookup("TMUX")
	socket, _, _, _ := parseTmuxClaim(claim)
	return socket
}

// missingMember is a member that TMT knows and that does not run.
type missingMember struct {
	IdentityID core.IdentityID `json:"identityId"`
	Name       string          `json:"name"`
	// Host is where the member was saved or recorded, nil without a pane.
	Host     *string `json:"host"`
	Reason   string  `json:"reason"`
	Message  string  `json:"message"`
	NextStep *string `json:"nextStep"`
	// anew is a member without a recorded conversation.
	anew bool
}

// memberOutcome is what a restore reported for one member.
type memberOutcome struct {
	status, message string
	retry           *string
}

func memberOutcomes(report output.Report, into map[string]memberOutcome) {
	switch report := report.(type) {
	case workspaceRestoreReport:
		for _, row := range report.Revival {
			into[row.Name] = memberOutcome{row.Status, row.Message, row.RetryCommand()}
		}
	case workspaceOpenReport:
		for _, row := range report.Panes {
			into[row.Name] = memberOutcome{row.Status, row.Message, row.RetryCommand()}
		}
	case builtinRestoreReport:
		for _, row := range report.Members {
			into[row.Name] = memberOutcome{row.Status, row.Message, row.Retry}
		}
	}
}

// presentMembers observes every member as tmt ls does, and changes nothing.
func (app application) presentMembers(ctx context.Context, root home.Root) (rows []bindingPresence, failure error) {
	if _, err := os.Stat(root.Database); app.store == nil && errors.Is(err, fs.ErrNotExist) {
		return nil, nil // Nobody was ever recorded here, and a restore creates no store.
	}
	cli := newBindingCLI(app.store, app.caller.lookup)
	cli.root = root
	if client, ok := cli.host.(tmux.Client); ok {
		cli.host = startClient(client) // After a restore the computer is busy.
	}
	report := withIdentityStoreError(ctx, root, cli.store, cli.openIdentityFailure, func(store ports.Store) output.Report {
		cli.store = store
		_, entries, err := cli.readListEntries(ctx, invocation{})
		if err == nil {
			rows, err = cli.listRows(ctx, invocation{}, nil, entries, listBoardSnapshot)
		}
		failure = err
		return nil
	})
	if failed, ok := report.(*output.Failure); ok && failure == nil {
		failure = failed
	}
	return rows, failure
}

// memberRuns doubts a pane that is there: it runs on as a shell when its agent
// has ended, was killed or never started.
func memberRuns(row bindingPresence) bool {
	if row.presence != "active" {
		return false
	}
	session, gone := row.binding.Session, row.session.Activity.State == "ended"
	switch {
	case row.program != nil || row.starting || row.runningDriver != nil:
		return true
	case session.RuntimeState == "ended":
		return false
	case session.RuntimeState == "running" && !gone, row.person, neverRan(row):
		return true
	case row.binding.Server.Host == "pty": // Its pane does not say what runs in it.
		return session.Runtime != nil && !gone
	}
	return row.pane == nil || !core.ShellCommand(row.pane.Command)
}

// neverRan is a name that no agent ever had.
func neverRan(row bindingPresence) bool { return row.resume == nil && row.driverSupport == "" }

// missingMembers compares the snapshots with the members that run now. The
// others are members that no opened snapshot holds.
func (e everybody) missingMembers(rows []bindingPresence, outcomes map[string]memberOutcome) (saved, others []missingMember) {
	current := make(map[string]bindingPresence, len(rows))
	for _, row := range rows {
		current[string(row.identity.ID)] = row
	}
	held := make(map[string]bool)
	for _, part := range e.parts {
		for _, member := range part.members {
			held[member.ID] = true
			host := part.source.Host
			row, exists := current[member.ID]
			if !exists {
				saved = append(saved, missingMember{IdentityID: core.IdentityID(member.ID), Name: member.Name, Host: &host,
					Reason: "identity_missing", Message: "it was removed from " + flavor.Binary + " after it was saved"})
				continue
			}
			if memberRuns(row) {
				continue
			}
			missing := newMissingMember(row)
			missing.Host = &host
			if row.conflict == nil {
				outcome, told := outcomes[missing.Name]
				switch {
				case told && outcome.status == "started":
					missing.Reason, missing.Message = "unconfirmed", "it was started, but does not run now"
				case told:
					missing.Reason, missing.Message = outcome.status, outcome.message
				case part.failure != nil:
					missing.Reason, missing.Message = "not_opened", "its snapshot did not open"
				}
				if outcome.retry != nil {
					missing.NextStep = outcome.retry
				}
				if member.Unnamed {
					missing.Message += "; it was found from its record, as an older release saved its pane without a name"
				} else if member.Unverified {
					missing.Message += "; it was saved from its record alone, as its pane could not prove it"
				}
			}
			saved = append(saved, missing)
		}
	}
	doubted := make(map[string]bool)
	for _, part := range e.parts {
		for _, member := range part.note.Doubted {
			doubted[member.ID] = true
		}
	}
	servers, saves := make(map[string]bool), make(map[string]bool)
	for _, part := range e.parts {
		saves[part.source.Host] = true
	}
	for _, part := range e.later {
		servers[workspace.ServerAddress(part.source.Host, part.source.Socket)] = true
	}
	for _, row := range rows {
		if held[string(row.identity.ID)] || memberRuns(row) {
			continue
		}
		missing := newMissingMember(row)
		switch binding := row.binding; {
		case row.conflict != nil:
		case binding == nil:
			if row.identity.Lifetime != core.LifetimeSaved || neverRan(row) {
				continue // No agent of this identity ever ran.
			}
			// A pane that is gone is not listed, so the text claims no more than that.
			missing.Reason, missing.Message = "no_pane", "it is in no pane now, and the saved workspace does not name it"
			if row.resume == nil {
				missing.Reason, missing.Message = "no_session", "it is in no pane now, and no conversation is recorded for it"
			}
		case row.presence == "active":
			missing.Reason, missing.Message = "pane_without_agent", "its pane is open, but no agent runs in it"
		case servers[workspace.ServerAddress(binding.Server.Host, binding.Server.Socket)]:
			missing.Reason, missing.Message = "server_not_opened", "its "+binding.Server.Host+" server was not opened"
		case binding.Server.Host == "tmux" || binding.Server.Host == "pty" || saves[binding.Server.Host]:
			missing.Reason, missing.Message = "not_in_snapshot", "it is not in the snapshot"
		default:
			missing.Reason, missing.Message = "host_not_saved", flavor.Binary+" does not save members of this host"
		}
		if doubted[string(row.identity.ID)] && row.conflict == nil {
			missing.Reason, missing.Message = "maybe_taken_out", "only an older saved workspace holds it, so it may have been taken out on purpose"
		}
		others = append(others, missing)
	}
	// A pane first, then the most recent members.
	updated := func(member missingMember) string { return current[string(member.IdentityID)].identity.UpdatedAt }
	slices.SortStableFunc(others, func(a, b missingMember) int {
		if (a.Host == nil) != (b.Host == nil) {
			if a.Host != nil {
				return -1
			}
			return 1
		}
		return cmp.Compare(updated(b), updated(a))
	})
	return saved, others
}

// newMissingMember names the command that brings the member back by itself.
func newMissingMember(row bindingPresence) missingMember {
	missing := missingMember{IdentityID: row.identity.ID, Name: string(row.identity.Name), Reason: "not_running", Message: "it does not run"}
	if row.binding != nil {
		missing.Host = &row.binding.Server.Host
	}
	if row.conflict != nil {
		missing.Reason = "conflict"
		missing.Message = "its process still runs in its pane, but the pane's mark is gone or not its own, so it was not started a second time"
		next := contestedNextStep(*row.identity, *row.binding)
		missing.NextStep = &next
		return missing
	}
	flag := ""
	if row.resume == nil {
		flag, missing.anew = "--new ", true
	}
	next := flavor.Binary + " resume " + flag + "-- " + core.CommandWord(missing.Name)
	missing.NextStep = &next
	return missing
}

func (m missingMember) line() string {
	where := "no pane"
	if m.Host != nil {
		where = hostOrigin(*m.Host, "")
	}
	line := fmt.Sprintf("  %s (%s): %s", clistyle.Escape(m.Name), strings.TrimSpace(where), clistyle.Escape(m.Message))
	switch {
	case m.NextStep == nil || strings.Contains(m.Message, *m.NextStep):
	case m.Reason == "conflict":
		line += ". " + clistyle.Escape(*m.NextStep)
	default:
		line += "; run " + clistyle.Escape(*m.NextStep)
	}
	return line + "\n"
}

// namedOthers bounds the names on one line; the JSON document holds them all.
const namedOthers = 10

// othersGroups are the reasons whose members share one line and one command.
var othersGroups = []struct {
	reason, text, next string
	anew               bool
}{
	{"pane_without_agent", "In an open pane, but without a running agent", "To bring one back, run " + flavor.Binary + " resume <name>", false},
	{"no_pane", "In no pane now, and not named in the saved workspace", "To bring one back, run " + flavor.Binary + " resume <name>", false},
	{"no_session", "In no pane now, and without a recorded conversation", "To start one anew, run " + flavor.Binary + " resume --new <name>", true},
}

// othersText names every member: in the line of its group, or else, for any
// other reason or command, in a line of its own.
func othersText(others []missingMember) string {
	var text strings.Builder
	grouped := make([][]string, len(othersGroups))
	for _, member := range others {
		group := -1
		for i, kind := range othersGroups {
			if kind.reason == member.Reason && kind.anew == member.anew {
				group = i
			}
		}
		if group < 0 {
			text.WriteString(member.line())
			continue
		}
		grouped[group] = append(grouped[group], clistyle.Escape(member.Name))
	}
	for i, kind := range othersGroups {
		names, more := grouped[i], ""
		if len(names) == 0 {
			continue
		}
		if len(names) > namedOthers {
			more = fmt.Sprintf(" and %d more, all in %s ls", len(names)-namedOthers, flavor.Binary)
		}
		fmt.Fprintf(&text, "  %s: %s%s. %s\n", kind.text, strings.Join(names[:min(len(names), namedOthers)], ", "), more, kind.next)
	}
	return text.String()
}

func (e everybody) laterText() string {
	var text strings.Builder
	for _, part := range e.later {
		fmt.Fprintf(&text, "  Not opened: %s, %s, saved %s; run %s\n", part.origin(), counted(len(part.source.Members()), "member", "members"),
			savedAge(part.savedAt()), laterCommand(part))
	}
	return text.String()
}

func laterCommand(part restorePart) string {
	command := flavor.Binary + " workspace restore " + serverChoice(workspace.RecordedServer{Host: part.source.Host, Socket: part.source.Socket})
	if part.where != "" {
		command += " --host " + part.where
	}
	return command
}

func savedAge(at uint64) string {
	return clistyle.RelativeTime(time.Duration(max(0, wallClock{}.NowMs()-int64(at))) * time.Millisecond)
}

func (p restorePart) damagedText() string {
	if p.note.Damaged == "" {
		return ""
	}
	return "the list of its members could not be read and was made again from the saved workspaces: " + p.note.Damaged
}

// endedMember is a saved member that no longer ran when its host was saved.
type endedMember struct {
	IdentityID core.IdentityID `json:"identityId"`
	Name       string          `json:"name"`
	NextStep   string          `json:"nextStep"`
}

func (e everybody) ended() []endedMember {
	var ended []endedMember
	for _, part := range e.parts {
		for _, member := range part.members {
			if member.Ended {
				ended = append(ended, endedMember{core.IdentityID(member.ID), member.Name, flavor.Binary + " stop " + core.CommandWord(member.Name)})
			}
		}
	}
	return ended
}

func (m endedMember) line() string {
	return fmt.Sprintf("  %s had ended before the last save. To leave it out of every restore, run %s\n", clistyle.Escape(m.Name), clistyle.Escape(m.NextStep))
}

func (e everybody) notOpenedText() string {
	var text strings.Builder
	for _, left := range e.notOpened {
		fmt.Fprintf(&text, "Not opened: %s with a plain pane beside a member, which only the workspace saved %s had (%s). The member opens elsewhere.\n",
			counted(left.Windows, "window", "windows"), savedAge(left.CapturedAtMs), left.Generation)
	}
	return text.String()
}

// indexText tells that a restore went on from the saved files alone.
func (p restorePart) indexText() string {
	if !p.source.Document.IndexRebuilt {
		return ""
	}
	return "the index of its saved workspaces is damaged, so this was found from the saved files themselves"
}

func (p restorePart) unreadableText() string {
	if p.source.Document.Unreadable == nil {
		return ""
	}
	return "the workspace saved " + savedAge(p.source.Document.Unreadable.CapturedAtMs) + " cannot be read, so this is the next one"
}

// everybodyReport is the result of every part, and who is still missing.
type everybodyReport struct {
	parts   []restorePart
	reports []output.Report
	found   everybody
	saved   []missingMember
	others  []missingMember
	// unchecked says why nobody could be compared with the snapshots.
	unchecked string
	// primary is the part whose document a script has always read.
	primary int
	stopped bool
}

func (r everybodyReport) HumanStream() output.Stream { return output.Stdout }

func (r everybodyReport) ExitStatus() int {
	if r.stopped {
		return restoreStopped
	}
	status := 0
	for _, report := range r.reports {
		status = max(status, report.ExitStatus())
	}
	for _, member := range r.saved {
		if member.Reason != "identity_missing" {
			status = 1 // A saved member does not run, whatever the reason.
		}
	}
	for _, member := range r.others {
		switch member.Reason {
		case "no_pane", "no_session", "pane_without_agent", "maybe_taken_out":
			// A person may have ended it or taken it out; it is only named.
		default:
			status = 1 // Its place is gone, and nothing brought it back.
		}
	}
	return min(status, 1)
}

func (r everybodyReport) Human(w io.Writer) error {
	var text strings.Builder
	for i, report := range r.reports {
		if failure, failed := report.(*output.Failure); failed {
			fmt.Fprintf(&text, "%s was not restored: %s\n", r.parts[i].origin(), clistyle.Escape(failure.Message))
			if failure.Suggestion != "" {
				fmt.Fprintf(&text, "  %s\n", clistyle.Escape(failure.Suggestion))
			}
			continue
		}
		if err := report.Human(&text); err != nil {
			return err
		}
		for _, note := range []string{r.parts[i].indexText(), r.parts[i].unreadableText(), r.parts[i].damagedText()} {
			if note != "" {
				fmt.Fprintf(&text, "  %s: %s\n", r.parts[i].origin(), note)
			}
		}
	}
	text.WriteString(r.found.laterText())
	total := 0
	for _, part := range r.parts {
		total += len(part.members)
	}
	switch {
	case r.unchecked != "":
		fmt.Fprintf(&text, "Could not check who runs now: %s. Run %s ls.\n", clistyle.Escape(strings.TrimRight(r.unchecked, ".")), flavor.Binary)
	case len(r.saved) == 0 && len(r.others) == 0:
		fmt.Fprintf(&text, "Every saved member runs (%d).\n", total)
	case len(r.saved) == 0:
		fmt.Fprintf(&text, "Not running, %s that no opened workspace names:\n", counted(len(r.others), "member", "members"))
	default:
		fmt.Fprintf(&text, "Not running, %d of %d saved members:\n", len(r.saved), total)
		for _, member := range r.saved {
			text.WriteString(member.line())
		}
	}
	for _, member := range r.found.ended() {
		text.WriteString(member.line())
	}
	if others := othersText(r.others); others != "" {
		if len(r.saved) != 0 || r.unchecked != "" {
			text.WriteString("Also not running:\n")
		}
		text.WriteString(others)
	}
	text.WriteString(r.found.notOpenedText())
	if r.stopped {
		text.WriteString(restoreStoppedText)
	}
	text.WriteString(r.plainAgainText())
	_, err := io.WriteString(w, text.String())
	return err
}

// plainAgainText is for windows without a member that this restore did not open:
// the next save can take their place, and then a plain restore no longer knows
// them. The command opens that whole workspace, so a person decides on it.
func (r everybodyReport) plainAgainText() string {
	var text strings.Builder
	for i, part := range r.parts {
		if part.plain() && r.reports[i].ExitStatus() != 0 {
			fmt.Fprintf(&text, "%s without a member did not open. To open the whole workspace that has them, run %s workspace restore %s --socket %s\n",
				counted(len(part.source.Document.Snapshot.Windows), "window", "windows"), flavor.Binary, part.source.Document.PlainOf, core.CommandWord(part.source.Socket))
		}
	}
	return text.String()
}

// notOpenedDocument is a saved tmux server that this restore only names.
type notOpenedDocument struct {
	Host     string `json:"host"`
	Socket   string `json:"socket"`
	Status   string `json:"status"`
	Members  int    `json:"members"`
	NextStep string `json:"nextStep"`
}

// JSON is the document of one host as it always was, with two more fields.
func (r everybodyReport) JSON() any {
	others := []any{}
	for i, report := range r.reports {
		if i == r.primary {
			continue
		}
		if failure, failed := report.(*output.Failure); failed {
			others = append(others, struct {
				openSource
				Status string `json:"status"`
				Error  struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}{openSource{r.parts[i].source.Host, r.parts[i].source.Socket}, "failed", struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}{failure.Code, failure.Message}})
			continue
		}
		others = append(others, report.JSON())
	}
	for _, part := range r.found.later {
		others = append(others, notOpenedDocument{part.source.Host, part.source.Socket, "not_opened", len(part.source.Members()), laterCommand(part)})
	}
	missing := append(append([]missingMember{}, r.saved...), r.others...)
	var damaged []string
	var rebuilt []openSource
	for _, part := range r.parts {
		if part.source.Document.IndexRebuilt {
			rebuilt = append(rebuilt, openSource{part.source.Host, part.source.Socket})
		}
		if part.note.Damaged != "" {
			damaged = append(damaged, part.note.Damaged)
		}
	}
	return joinedDocument{r.reports[r.primary].JSON(), others, missing, r.unchecked, r.found.ended(), damaged, rebuilt, r.found.notOpened}
}

// joinedDocument appends members to a finished document, in its own order.
type joinedDocument struct {
	first     any
	others    []any
	missing   []missingMember
	unchecked string
	ended     []endedMember
	damaged   []string
	rebuilt   []openSource
	notOpened []*workspace.WindowsNotOpened
}

func (d joinedDocument) MarshalJSON() ([]byte, error) {
	first, err := restoreJSON(d.first)
	if err != nil {
		return nil, err
	}
	more, err := restoreJSON(struct {
		Others    []any           `json:"others"`
		Missing   []missingMember `json:"missing"`
		Unchecked string          `json:"missingUnknown,omitempty"`
		Ended     []endedMember   `json:"endedBefore,omitempty"`
		Damaged   []string        `json:"damagedLists,omitempty"`
		Rebuilt   []openSource    `json:"damagedIndexes,omitempty"`

		NotOpened []*workspace.WindowsNotOpened `json:"windowsNotOpened,omitempty"`
	}{d.others, d.missing, d.unchecked, d.ended, d.damaged, d.rebuilt, d.notOpened})
	if err != nil {
		return nil, err
	}
	return append(append(first[:len(first)-1], ','), more[1:]...), nil
}

// restoreEverybody opens each part in its own host, or all of them in target.
// One part that is refused does not stop the others.
func (app application) restoreEverybody(ctx context.Context, root home.Root, inv invocation, found everybody, target *templateHost, progress func(name, message string), stderr io.Writer) output.Report {
	found = found.arranged(ctx, target)
	return app.openEverybody(ctx, root, inv, found, target, progress, stderr)
}

func (found everybody) arranged(ctx context.Context, target *templateHost) everybody {
	if target != nil && target.name != "tmux" {
		// Another host opens members only.
		found.parts = slices.DeleteFunc(slices.Clone(found.parts), func(part restorePart) bool { return part.plain() })
	}
	if target != nil && target.name != "pty" {
		// The built-in host counts what it leaves out by itself.
		found = found.into(target.name)
	}
	found.arrange(ctx, target)
	return found
}

func (app application) openEverybody(ctx context.Context, root home.Root, inv invocation, found everybody, target *templateHost, progress func(name, message string), stderr io.Writer) output.Report {
	var members []workspace.SourceMember
	for _, part := range found.parts {
		members = append(members, part.members...)
	}
	// One question for all parts.
	app.held = app.heldStarts(ctx, root, inv, members, stderr)
	app.earlier = app.tellFresh(ctx, root, inv, members, stderr)
	report := everybodyReport{parts: found.parts, found: found}
	whole := context.WithoutCancel(ctx)
	// One lock over all hosts: between two of them another restore could begin.
	ctx, end, failure := beginRestore(ctx, root)
	if failure != nil {
		return failure
	}
	defer end()
	outcomes := make(map[string]memberOutcome)
	own := app.ownTmuxSocket()
	report.primary = slices.IndexFunc(found.parts, func(part restorePart) bool { return own != "" && part.source.Socket == own })
	if report.primary < 0 {
		report.primary = max(0, slices.IndexFunc(found.parts, func(part restorePart) bool { return part.source.Host == "pty" }))
	}
	for _, part := range found.parts {
		var result output.Report = bindingFailure("WORKSPACE_RESTORE_STOPPED", "The restore was stopped before it came to this host.", restoreStopped)
		if ctx.Err() == nil {
			result = app.restorePart(ctx, root, inv, part, target, progress)
		}
		memberOutcomes(result, outcomes)
		report.reports = append(report.reports, result)
	}
	report.stopped = ctx.Err() != nil
	rows, err := app.presentMembers(whole, root)
	if err != nil {
		report.unchecked = err.Error()
	} else {
		report.saved, report.others = found.missingMembers(rows, outcomes)
	}
	named := make(map[string]bool)
	for _, member := range report.saved {
		named[member.Name] = true
	}
	for i, result := range report.reports {
		switch result := result.(type) {
		case workspaceRestoreReport:
			result.named = named
			report.reports[i] = result
		case workspaceOpenReport:
			result.named = named
			report.reports[i] = result
		case builtinRestoreReport:
			result.named = named
			report.reports[i] = result
		}
	}
	return report
}

func (app application) restorePart(ctx context.Context, root home.Root, inv invocation, part restorePart, target *templateHost, progress func(name, message string)) output.Report {
	if part.failure != nil {
		return part.failure
	}
	source, host := part.source, templateHost{name: part.source.Host, socket: part.source.Socket, root: root}
	if target != nil {
		host = *target
	} else if source.Host != "tmux" && source.Host != "pty" {
		hosts, _, unusable, failure := app.restoreHosts(ctx, root)
		if failure != nil {
			return failure
		}
		index := slices.IndexFunc(hosts, func(host templateHost) bool { return host.name == source.Host })
		if index < 0 {
			return hostUnusable(source.Host, unusable[source.Host], hosts, inv)
		}
		host = hosts[index]
	}
	source.Progress = progress
	inv.operands = nil
	inv.options = maps.Clone(inv.options)
	if target != nil {
		inv.options["host"] = target.name
	}
	if part.source.Document.RequiresConfirmation {
		// Nobody saw the counts. The refusal names the exact command.
		inv.json = true
		if _, named := inv.options["host"]; !named && source.Host != "tmux" && source.Host != "pty" {
			inv.options["host"] = source.Host
		}
		selector := ""
		if source.Name != nil {
			selector = *source.Name
		}
		return app.confirmSmallerWorkspace(inv, source.Document, selector, source.Socket, io.Discard)
	}
	return app.openSource(ctx, root, inv, source, host, io.Discard)
}

// unsavedText is for members whose host saves no workspace. To say that nothing
// was saved yet would promise that it will be.
func unsavedText(rows []bindingPresence) string {
	names := make(map[string][]string)
	for _, row := range rows {
		if row.identity == nil || row.binding == nil {
			continue
		}
		if name := row.binding.Server.Host; name != "tmux" && name != "pty" {
			names[name] = append(names[name], clistyle.Escape(string(row.identity.Name)))
		}
	}
	var text []string
	for _, name := range slices.Sorted(maps.Keys(names)) {
		members, more := names[name], ""
		if len(members) > namedOthers {
			members, more = members[:namedOthers], fmt.Sprintf(" and %d more", len(members)-namedOthers)
		}
		text = append(text, fmt.Sprintf("The place of these members is %s, and %s has saved no workspace of that host: %s%s.",
			strings.TrimSpace(hostOrigin(name, "")), flavor.Binary, strings.Join(members, ", "), more))
	}
	if len(text) == 0 {
		return ""
	}
	return strings.Join(text, " ") + " Nothing was restored. To start one again, run " + flavor.Binary + " resume -- <name> in a pane there."
}

// nothingToRestore names the members that TMT still knows, so that an empty
// store does not read as if they were gone.
func (app application) nothingToRestore(ctx context.Context, root home.Root, found everybody) *output.Failure {
	failure := snapshotMissing("")
	if found.noAgents {
		failure = bindingFailure("WORKSPACE_NO_AGENT_GENERATION",
			"No saved workspace records any agents. Nothing was restored. To restore only the layout, pick one from "+flavor.Binary+
				" workspace ls and run "+flavor.Binary+" workspace restore g:<generation> --layout-only.", 1)
	}
	var known strings.Builder
	known.WriteString(found.laterText())
	if rows, err := app.presentMembers(ctx, root); err == nil {
		if text := unsavedText(rows); text != "" && !found.noAgents {
			failure.Message = text
		}
		_, others := found.missingMembers(rows, nil)
		known.WriteString(othersText(others))
	}
	if known.Len() != 0 {
		failure.Message += "\n" + strings.TrimSuffix(known.String(), "\n")
	}
	return failure
}

func describeHeadless(out io.Writer, members []workspace.SourceMember, destination string) {
	var names []string
	for _, member := range members {
		if member.Headless {
			names = append(names, clistyle.Escape(member.Name))
		}
	}
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(out, "    Saved without a terminal: %s. ", strings.Join(names, ", "))
	if destination == "" {
		fmt.Fprintln(out, "Keep their saved places to start them without a terminal. Choosing a host gives them a terminal there.")
	} else {
		fmt.Fprintf(out, "Those that start will have a terminal in %s.\n", hostLabel(destination))
	}
}

// describe shows what a restore of these parts will do, before the question.
func (app application) describe(ctx context.Context, root home.Root, out io.Writer, found *everybody, destination string) {
	fmt.Fprintln(out, "Saved members:")
	for i := range found.parts {
		part := &found.parts[i]
		if part.plain() {
			fmt.Fprintf(out, "  %s, saved %s: %s without a member, if not open yet\n", part.origin(), savedAge(part.savedAt()),
				counted(len(part.source.Document.Snapshot.Windows), "window", "windows"))
			continue
		}
		var plan workspace.Plan
		if part.failure == nil {
			var err error
			plan, err = part.into(destination).source.Plan(ctx, root, app.memberRunning(root))
			if errors.Is(err, workspace.ErrRestoreMembersUnknown) {
				part.failure = workspaceMembersUnknown()
			} else if err != nil {
				part.failure = bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", err.Error(), 1)
			}
		}
		if part.failure != nil {
			fmt.Fprintf(out, "  %s: cannot open: %s\n", part.origin(), clistyle.Escape(part.failure.Message))
			continue
		}
		fmt.Fprintf(out, "  %s, saved %s: %s will start", part.origin(), savedAge(part.savedAt()), counted(plan.Resume, "member", "members"))
		if plan.Running != 0 {
			fmt.Fprintf(out, ", %d already running", plan.Running)
		}
		if plan.NeedYou != 0 {
			fmt.Fprintf(out, ", %d cannot start", plan.NeedYou)
		}
		closed := part.into(destination).source.NotOpened
		if destination == "pty" {
			plan.Others, closed = 0, closed+plan.Others
		}
		if plan.Others != 0 {
			fmt.Fprintf(out, ", with %s", countedPlain(plan.Others))
		}
		if closed != 0 {
			fmt.Fprintf(out, "; not opened in %s: %s", destination, countedPlain(closed))
		}
		fmt.Fprintln(out)
		notes := append([]string{part.indexText(), part.unreadableText(), part.damagedText()}, plan.Waiting...)
		describeHeadless(out, part.members, destination)
		if part.keepsPanes() && plan.Resume != 0 {
			notes = append(notes, oldPanesText(part.source.Host))
		}
		var unnamed []string
		for _, member := range part.members {
			if member.Ended {
				notes = append(notes, member.Name+" had ended before the last save. To leave it out of every restore, run "+
					flavor.Binary+" stop "+core.CommandWord(member.Name))
			}
			if member.Unnamed {
				unnamed = append(unnamed, member.Name)
			} else if member.Unverified {
				notes = append(notes, member.Name+": saved from its record alone, as its pane could not prove it")
			}
		}
		if len(unnamed) != 0 {
			notes = append(notes, fmt.Sprintf("%s found from %s's record, because an older release saved the pane without a name: %s",
				counted(len(unnamed), "member", "members"), flavor.Binary, strings.Join(unnamed, ", ")))
		}
		for _, note := range notes {
			if note != "" {
				fmt.Fprintf(out, "    %s\n", clistyle.Escape(note))
			}
		}
	}
	fmt.Fprint(out, found.laterText())
	if rows, err := app.presentMembers(ctx, root); err == nil {
		if _, others := found.missingMembers(rows, nil); len(others) != 0 {
			fmt.Fprint(out, "Not in these snapshots:\n"+othersText(others))
		}
	}
}

func countedPlain(n int) string {
	return counted(n, "plain shell or TMT command", "plain shells and TMT commands")
}

// runGuidedRestore is a restore without options. A person sees who will start
// and answers one question, where Enter brings everybody back to where they
// were. Without a terminal that is what happens.
func (app application) runGuidedRestore(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	ask, interactive := app.guideFor(inv, stderr)
	chosen := inv.selector() != "" || inv.has("expect")
	var found everybody
	one := func(source workspace.Source) everybody {
		return everybody{parts: []restorePart{{source: source, members: source.Members()}}}
	}
	switch {
	case chosen && interactive:
		source, failure := app.guidedSource(ask, root, inv, restoreDeclined())
		if failure != nil {
			return failure
		}
		found = one(source)
	case chosen:
		return app.runWorkspaceOpen(ctx, root, inv, stderr)
	default:
		if found = app.findEverybody(root, interactive); len(found.parts) == 0 {
			return app.nothingToRestore(ctx, root, found)
		}
	}
	if !interactive {
		return app.restoreEverybody(ctx, root, inv, found, nil, nil, stderr)
	}
	hosts, caller, unusable, failure := app.restoreHosts(ctx, root)
	if failure != nil {
		return failure
	}
	for {
		if !chosen {
			app.lookClosed(ctx, root, &found)
		}
		app.describe(ctx, root, stderr, &found, "")
		target, another, err := ask.place(found, hosts, caller, unusable, !chosen)
		if err != nil {
			return restoreDeclined()
		}
		if !another {
			fmt.Fprintln(stderr)
			found.seen()
			return app.restoreEverybody(ctx, root, inv, found, target,
				restoreProgress(stderr), stderr)
		}
		source, failure := app.guidedSource(ask, root, inv, restoreDeclined())
		if failure != nil {
			return failure
		}
		found, chosen = one(source), true
		fmt.Fprintln(stderr)
	}
}

// keepsPanes says that the host of this part still has its panes after a restart.
func (p restorePart) keepsPanes() bool {
	return p.source.Host != "tmux" && p.source.Host != "pty"
}

// seen says that the person saw what each part holds, and chose.
func (e everybody) seen() {
	for i := range e.parts {
		e.parts[i].source.Document.RequiresConfirmation = false
	}
}

// splitText says before the answer what another host does not keep.
func (e everybody) splitText(target string) string {
	panes := make(map[string]int)
	for i, part := range e.parts {
		if part.source.Host == target {
			continue
		}
		for _, pane := range part.source.Document.Snapshot.Panes {
			panes[fmt.Sprint(i, " ", pane.Window)]++
		}
	}
	split := 0
	for _, count := range panes {
		if count > 1 {
			split++
		}
	}
	if split == 0 {
		return ""
	}
	return "; the panes of " + counted(split, "split window", "split windows") + " become separate tabs"
}

// place asks the one question: where to open. No target means that everybody
// goes back to where they were.
func (g guide) place(found everybody, hosts []templateHost, caller string, unusable map[string]string, pick bool) (target *templateHost, another bool, _ error) {
	fmt.Fprintln(g.out, "\nOpen:")
	tabs := ""
	if at := slices.IndexFunc(found.parts, restorePart.keepsPanes); at >= 0 {
		tabs = "  (in " + found.parts[at].source.Host + " in new tabs)"
	}
	fmt.Fprintln(g.out, "  1  everybody, each where they were"+tabs)
	for i, host := range hosts {
		note := ""
		if host.name == caller {
			note = "  (you are here)"
		}
		if host.name != "pty" && slices.ContainsFunc(found.parts, func(part restorePart) bool { return part.source.Host != host.name }) {
			there, closed := found.into(host.name), 0
			for _, part := range there.parts {
				closed += part.source.NotOpened
			}
			note += "  (one tab for each member or pane of another host" + there.splitText(host.name)
			if closed != 0 {
				note += "; not opened: " + countedPlain(closed)
			}
			note += ")"
		}
		fmt.Fprintf(g.out, "  %d  everybody in %s%s\n", i+2, hostLabel(host.name), note)
	}
	count := len(hosts) + 1
	if pick {
		count++
		fmt.Fprintf(g.out, "  %d  another saved workspace\n", count)
	}
	if len(unusable) > 0 {
		fmt.Fprintln(g.out, "Not possible now:")
		for _, name := range slices.Sorted(maps.Keys(unusable)) {
			fmt.Fprintf(g.out, "  everybody in %s: %s\n", name, clistyle.Escape(unusable[name]))
		}
	}
	picked, err := g.choose("Which one?", count, 0)
	switch {
	case err != nil:
		return nil, false, err
	case picked == 0:
		return nil, false, nil
	case picked <= len(hosts):
		return &hosts[picked-1], false, nil
	}
	return nil, true, nil
}
