package workspace

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// OpenHost is a terminal host that opens one pane at a time. It needs no
// layout support: every saved pane becomes its own tab.
type OpenHost interface {
	// Observe names the running server, or none when only an open can tell, and
	// the panes it has now. Complete is
	// false when the host has more panes than it listed.
	Observe(ctx context.Context) (server core.ProcessIncarnation, panes map[string]bool, complete bool, err error)
	// Open runs one shell command line in a new pane of the named session,
	// which it creates when missing, and answers the pane's ID.
	Open(ctx context.Context, session, directory, command string) (string, error)
}

// RestartedHost keeps its panes over a restart of its server.
type RestartedHost interface {
	OpenHost
	// SameServer reports whether the server that Open uses is the saved one.
	SameServer(ctx context.Context, saved SnapshotServer) bool
}

// AgainHost can start a member once more in the pane where an earlier open
// failed to, because it can prove that only a waiting shell is left there.
type AgainHost interface {
	OpenHost
	StartAgain(ctx context.Context, pane, directory, command string, ready func(context.Context) bool) (started bool, err error)
}

// Source is an acquired snapshot of any host, as every other host can open it.
type Source struct {
	Host     string
	Socket   string
	Document Document
	// Progress, when set, hears each member's result as soon as it is known.
	Progress func(name, message string)
	// Held are members that do not start before a person agreed to it.
	Held map[core.IdentityID]bool
	// Refuse decides about the commands that panes were saved with.
	Refuse RefuseCommand
	// Name is the selector the person gave, nil for the default choice.
	Name *string
	// NotOpened counts the panes without a member that LeaveClosed left out.
	NotOpened int
	// builtin is the exact choice of a built-in snapshot.
	builtin *BuiltinRestoreChoice
}

// SourceMember is a member that a snapshot can start.
type SourceMember struct {
	ID, Name string
	Headless bool
	// Folder is where it was saved, nil when that is not known.
	Folder *string
	// Unverified says that TMT saved the member from its record alone.
	Unverified bool
	// Unnamed says that an older release saved its pane without a name, and
	// that TMT found the member from its record.
	Unnamed bool
	// Ended says that its agent had ended before the last save.
	Ended bool
}

// Members lists the members once each, in the saved order.
func (s Source) Members() []SourceMember {
	var members []SourceMember
	for _, pane := range s.Document.Snapshot.Panes {
		identity := pane.Identity
		if identity == nil || pane.Command != nil ||
			slices.ContainsFunc(members, func(member SourceMember) bool { return member.ID == identity.ID }) {
			continue
		}
		members = append(members, SourceMember{ID: identity.ID, Name: identity.Name, Folder: &pane.Cwd, Headless: identity.Headless, Unverified: identity.Unverified != nil,
			Unnamed: identity.Unverified != nil && *identity.Unverified == paneUnnamed, Ended: identity.Ended})
	}
	return members
}

// Without leaves out members that another snapshot opens. Their panes stay as
// plain shells in a layout, and get no tab of their own.
func (s Source) Without(claimed map[string]bool) Source {
	panes := slices.Clone(s.Document.Snapshot.Panes)
	for i := range panes {
		if pane := &panes[i]; pane.Identity != nil && pane.Command == nil && claimed[pane.Identity.ID] {
			pane.Identity, pane.LeftBy = nil, pane.Identity.ID
		}
	}
	s.Document.Snapshot.Panes = panes
	if s.builtin != nil {
		choice := *s.builtin
		choice.document.snapshot.Members = slices.DeleteFunc(slices.Clone(choice.document.snapshot.Members),
			func(member BuiltinMember) bool { return claimed[member.Identity.ID] })
		s.builtin = &choice
	}
	return s
}

// OpenedPane is what happened to one saved pane.
type OpenedPane struct {
	RestoreOmission
	Session string `json:"session"`
}

// OpenResult is the outcome of opening a snapshot in another host.
type OpenResult struct {
	Panes    []OpenedPane
	Failures []string
}

// Partial reports a pane that should have opened and did not.
func (r OpenResult) Partial() bool {
	return len(r.Failures) != 0 || slices.ContainsFunc(r.Panes, func(pane OpenedPane) bool {
		return pane.Status == "failed" || pane.Status == "unconfirmed" || pane.notRunning()
	})
}

// builtinSession is the session a built-in snapshot opens in: that host has none.
const builtinSession = "tmt"

// AcquireBuiltinSource reads a built-in snapshot as one session with a pane for
// each member.
func AcquireBuiltinSource(root home.Root, selector, expect string) (Source, error) {
	choice, err := PrepareBuiltinRestore(root, selector, expect)
	if err != nil {
		return Source{}, err
	}
	return builtinSource(choice), nil
}

func builtinSource(choice BuiltinRestoreChoice) Source {
	saved := choice.document
	snapshot := Snapshot{CapturedAtMs: saved.snapshot.CapturedAtMs}
	session := SnapshotSession{ID: "$0", Name: builtinSession}
	for i, member := range saved.snapshot.Members {
		cwd := homeDirectory()
		if member.Cwd != nil {
			cwd = *member.Cwd
		}
		window := "@" + strconv.Itoa(i)
		session.Windows = append(session.Windows, SnapshotLink{Index: uint64(i), Window: window, Active: i == 0})
		snapshot.Panes = append(snapshot.Panes, SnapshotPane{ID: member.Identity.Binding, Window: window, Cwd: cwd, Identity: &member.Identity})
	}
	snapshot.Sessions = []SnapshotSession{session}
	document := Document{Snapshot: snapshot, Bytes: saved.bytes, Digest: saved.entry.Digest,
		Baseline: saved.baseline, Unreadable: saved.unreadable, IndexRebuilt: saved.rebuilt, RequiresConfirmation: choice.RequiresConsent}
	if saved.entry.Generation != nil {
		document.Generation = &Generation{ID: *saved.entry.Generation, Agents: uint16(saved.entry.Agents), Panes: uint16(saved.entry.Panes)}
	}
	return Source{Host: builtinStoreKey, Document: document, Name: saved.entry.Name, builtin: &choice}
}

// BuiltinMembers is the same snapshot for the built-in host, which has members
// and no layout. It also counts the panes that hold no member.
func (s Source) BuiltinMembers() (choice BuiltinRestoreChoice, others int) {
	if s.builtin != nil {
		return *s.builtin, 0
	}
	seen := make(map[string]bool)
	members := []BuiltinMember{}
	rows := s.panes(nil, "", "")
	for _, row := range rows {
		identity := row.saved.Identity
		if identity == nil || row.saved.Command != nil {
			others++
			continue
		}
		if seen[identity.ID] {
			continue
		}
		seen[identity.ID] = true
		member := BuiltinMember{Identity: *identity}
		if row.saved.Cwd != "" {
			member.Cwd = &row.saved.Cwd
		}
		members = append(members, member)
	}
	entry := SnapshotEntry{Digest: s.Document.Digest, CapturedAtMs: s.Document.Snapshot.CapturedAtMs, Name: s.Name,
		Panes: len(members), Agents: len(members)}
	if s.Document.Generation != nil {
		entry.Generation = &s.Document.Generation.ID
	}
	return BuiltinRestoreChoice{document: BuiltinDocument{entry: entry,
		snapshot: BuiltinSnapshot{CapturedAtMs: entry.CapturedAtMs, Members: members}}}, others
}

// panes plans every saved pane in the order the person sees them. A tab of its
// own holds any pane, so a floating pane needs no special case here. The pane of
// a member who opens elsewhere would only be an empty tab.
func (s Source) panes(records []PreviewRecord, executable, destination string) []preparedRevival {
	snapshot := s.Document.Snapshot
	snapshot.Windows = nil
	snapshot.Panes = slices.DeleteFunc(slices.Clone(snapshot.Panes), func(pane SnapshotPane) bool { return pane.LeftBy != "" })
	rows := prepareRevival(snapshot, records, executable, destination)
	orderAsShown(snapshot, rows)
	return rows
}

func (s Source) sessionOf(window string) string {
	for _, session := range s.Document.Snapshot.Sessions {
		if slices.ContainsFunc(session.Windows, func(link SnapshotLink) bool { return link.Window == window }) {
			return session.Name
		}
	}
	return builtinSession
}

// Plan counts what an open would do now.
type Plan struct {
	Resume, Running, NeedYou, Others int
	// Waiting names the members that need the person, with the reason.
	Waiting []string
}

func (s Source) plan(ctx context.Context, root home.Root, executable, destination string, running MemberRunning) ([]preparedRevival, []PreviewRecord, error) {
	snapshot := s.Document.Snapshot
	records, err := readSettled(ctx, func(ctx context.Context) ([]PreviewRecord, error) { return ReadPreviewRecords(ctx, root, snapshot) })
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrRestoreIdentities, err)
	}
	if len(records) == 0 && slices.ContainsFunc(snapshot.Panes, func(pane SnapshotPane) bool { return pane.Identity != nil }) {
		return nil, nil, ErrRestoreMembersUnknown
	}
	rows := s.panes(records, executable, destination)
	startFailedAgain(ctx, rows, records, executable)
	skipRunningMembers(ctx, rows, records, running)
	holdMembers(rows, s.Held)
	holdCommands(rows, s.Refuse)
	return rows, records, nil
}

// Plan reads current identities and hosts without changing anything.
func (s Source) Plan(ctx context.Context, root home.Root, running MemberRunning) (Plan, error) {
	rows, _, err := s.plan(ctx, root, "", "", running)
	if err != nil {
		return Plan{}, err
	}
	var plan Plan
	seen := make(map[string]bool)
	for _, row := range rows {
		identity := row.saved.Identity
		switch {
		case identity == nil || row.saved.Command != nil:
			plan.Others++
		case seen[identity.ID]:
		case row.Status == "started":
			plan.Resume++
		case row.Status == "needs_you":
			plan.NeedYou++
			plan.Waiting = append(plan.Waiting, row.Name+": "+row.Message)
		default:
			plan.Running++
		}
		if identity != nil {
			seen[identity.ID] = true
		}
	}
	return plan, nil
}

// keptBy says that this host is the saved server, which keeps its panes over a
// restart, and whether it ran on since the save.
func (s Source) keptBy(ctx context.Context, hostName string, host OpenHost, server core.ProcessIncarnation) (keeps, sameRun bool) {
	saved := s.Document.Snapshot.Server
	keeper, keeps := host.(RestartedHost)
	keeps = keeps && s.Host == hostName && saved.ID != nil && keeper.SameServer(ctx, saved)
	return keeps, keeps && server == saved.Process
}

// Open opens the snapshot in a host, pane by pane. A member that runs anywhere
// stays there. Panes an earlier open made and that still exist are not made
// again. The host that saved it can keep its panes: there a plain pane that is
// still open is not opened twice. A member always gets a new pane: nobody can
// prove that no person typed in the old one, so nothing is ever typed there.
func (s Source) Open(ctx context.Context, root home.Root, hostName string, host OpenHost, executable string, running MemberRunning) (OpenResult, error) {
	rows, records, err := s.plan(ctx, root, executable, hostName, running)
	if err != nil {
		return OpenResult{}, err
	}
	before := make(map[core.IdentityID]*core.ProcessIncarnation, len(records))
	for _, record := range records {
		if record.Binding != nil {
			before[record.Identity.ID] = record.Binding.Session.Runtime
		}
	}
	caller := ctx
	ctx = context.WithoutCancel(ctx)
	server, live, complete, err := host.Observe(ctx)
	if err != nil {
		return OpenResult{}, err
	}
	opened := readOpened(root, hostName, server)
	keeps, sameRun := s.keptBy(ctx, hostName, host, server)
	againHost, canAgain := host.(AgainHost)
	keys := make(map[int]string)
	// A start that ends with an error says so here, whatever shell the host runs.
	ended, err := os.MkdirTemp("", "tmt-open-")
	if err != nil {
		return OpenResult{}, err
	}
	defer os.RemoveAll(ended)
	result := OpenResult{Panes: make([]OpenedPane, 0, len(rows)), Failures: []string{}}
	attempted := make(map[string]bool)
	var started []startedMember
	lost := false
	for _, row := range rows {
		pane := OpenedPane{RestoreOmission: row.RestoreOmission, Session: s.sessionOf(row.saved.Window)}
		member := row.saved.Identity != nil && row.saved.Command == nil
		key := s.openKey(row.Recorded)
		earlier, known := opened.lookup(key, live, complete)
		if known {
			pane.Native = &earlier
		}
		switch {
		case member && len(row.argv) == 0:
			// It runs, or needs the person; the row already says which.
		case member && attempted[row.saved.Identity.ID]:
			pane.Status, pane.Message = "skipped", "skipped (identity already selected)"
		case caller.Err() != nil:
			pane.Status, pane.Message = "failed", "failed (not attempted: the restore was stopped; restore again, which opens only what is missing)"
		case lost:
			pane.Status, pane.Message = "failed", "failed (not attempted: the host stopped answering; start it and restore again, which opens only what is missing)"
		case member && known && !(canAgain && opened.Failed[key] == earlier):
			pane.Status, pane.Message = "needs_you", "needs you (its pane is open, but it is not running; "+row.retry("")+")"
		case known && !member || !member && keeps && (sameRun || live[row.saved.Native] || !complete):
			pane.Status, pane.Message = "skipped", "skipped (already open)"
		default:
			command, mark := openCommand(root, row.argv), ""
			if member {
				mark = filepath.Join(ended, strconv.Itoa(len(result.Panes)))
				command += " || touch " + core.CommandWord(mark) + " 2>/dev/null"
			}
			asked := stepTime(time.Now())
			native, there := row.saved.Native, false
			if member && known {
				id := core.IdentityID(row.saved.Identity.ID)
				native = earlier
				if there, _ = againHost.StartAgain(ctx, native, restoreDirectory(row.saved.Cwd), command, func(ctx context.Context) bool { return stillOver(ctx, root, id, before[id]) }); !there {
					pane.Status, pane.Message = "needs_you", "needs you (its pane is open, but it is not running; "+row.retry("")+")"
					break
				}
				delete(opened.Failed, key)
			} else if member && row.again && !stillOver(ctx, root, core.IdentityID(row.saved.Identity.ID), row.agent) {
				pane.Status, pane.Message = "needs_you", "needs you (its last start failed, and another one may be under way; check tmt ls, then "+row.retry("")+")"
				break
			}
			var err error
			if !there {
				native, err = host.Open(ctx, pane.Session, restoreDirectory(row.saved.Cwd), command)
			}
			if err != nil {
				pane.Status, pane.Message = "failed", "failed (its pane did not open: "+strings.TrimRight(err.Error(), ".")+")"
				_, _, _, observeErr := host.Observe(ctx)
				lost = observeErr != nil
				break
			}
			pane.Native = &native
			if server.PID == 0 {
				// The first pane started the server.
				if now, _, _, err := host.Observe(ctx); err == nil {
					server, opened.Server = now, snapshotProcessWire(now)
				}
			}
			opened.Panes[key] = native
			if err := writeOpened(root, hostName, opened); err != nil && len(result.Failures) == 0 {
				result.Failures = append(result.Failures, "Could not record the opened panes, so opening again would open plain panes twice: "+err.Error())
			}
			switch {
			case member:
				attempted[row.saved.Identity.ID] = true
				id := core.IdentityID(row.saved.Identity.ID)
				keys[len(result.Panes)] = key
				started = append(started, startedMember{row: len(result.Panes), id: id, name: row.Name, before: before[id],
					here: func(binding core.Binding) bool {
						return binding.Server.Host == hostName && (server.PID == 0 || binding.Server.PID == server.PID) && binding.PaneID == native
					},
					ended: func() bool { _, err := os.Stat(mark); return err == nil }, look: "its pane shows why", retry: row.retry,
					// This host opens a pane with its command in it.
					steps: StartSteps{PaneOpenedAtMs: stepTime(time.Now()), CommandSentAtMs: asked}})
				pane.Status, pane.Message = "unconfirmed", "still starting (not confirmed yet; look in its pane)"
			case row.saved.Command != nil:
				// The row already says "relaunched", or why its command was held
				// back and only a shell opened.
			default:
				pane.Status, pane.Message = "opened", "opened"
			}
		}
		result.Panes = append(result.Panes, pane)
	}
	failed := false
	for index, start := range confirmStarts(caller, root, started, func(row int, message string) {
		if s.Progress != nil {
			s.Progress(result.Panes[row].Name, message)
		}
	}) {
		pane := &result.Panes[index]
		pane.Status, pane.Message, pane.retry, pane.Steps = start.Status, start.Message, start.Retry, start.Steps
		if start.Status == "failed" && pane.Native != nil {
			opened.Failed[keys[index]] = *pane.Native
			failed = true
		}
	}
	if failed {
		// Without the note the next open only names them.
		_ = writeOpened(root, hostName, opened)
	}
	return result, nil
}

// MemberLaunch asks for a single pane. A new member only gets its ID when
// the command binds the pane. Existing members stay pinned to their ID.
type MemberLaunch struct {
	Name, Session, Directory string
	ID                       core.IdentityID
	Argv                     []string
	Server                   core.ServerEvidence
	Confirm                  func(context.Context, core.Binding, core.Identity) error
}

// Open opens once. A returned pane is never retried, even if the member
// cannot be confirmed there before the deadline.
func (m MemberLaunch) Open(ctx context.Context, root home.Root, host OpenHost) (string, bool, error) {
	dir, err := os.MkdirTemp("", "tmt-open-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(dir)
	mark := filepath.Join(dir, "ended")
	command := openCommand(root, m.Argv) + " || touch " + core.CommandWord(mark) + " 2>/dev/null"
	pane, err := host.Open(ctx, m.Session, m.Directory, command)
	if err != nil {
		return "", false, err
	}
	ctx, cancel := context.WithTimeout(ctx, startConfirmWithin)
	defer cancel()
	ended := func() bool { _, err := os.Stat(mark); return err == nil }
	for m.ID == "" {
		if rows, err := storage.ReadWorkspaceMember(ctx, root, m.Name); err == nil && len(rows) == 1 {
			m.ID = rows[0].Identity.ID
			break
		}
		if ended() || !pause(ctx, startConfirmPoll) {
			return pane, false, nil
		}
	}
	var confirmed core.Binding
	here := func(b core.Binding) bool {
		if b.PaneID != pane || b.Server.Host != m.Server.Host || b.Server.PID != m.Server.PID ||
			b.Server.StartTime != m.Server.StartTime || m.Server.Socket != "" && b.Server.Socket != m.Server.Socket {
			return false
		}
		confirmed = b
		return true
	}
	results := confirmStarts(ctx, root, []startedMember{{
		id: m.ID, here: here, ended: ended,
		retry: func(string) string { return "" },
	}}, nil)
	started := results[0].Status == "started"
	if started && m.Confirm != nil {
		rows, err := storage.ReadWorkspacePreview(ctx, root, []core.IdentityID{m.ID})
		if err != nil {
			return pane, false, err
		}
		if len(rows) != 1 || rows[0].Binding == nil || rows[0].Binding.ID != confirmed.ID {
			return pane, false, errors.New("the launched member changed panes")
		}
		if err := m.Confirm(ctx, confirmed, rows[0].Identity); err != nil {
			return pane, false, err
		}
	}
	return pane, started, nil
}

// homeDirectory stands in for a folder that was not recorded.
func homeDirectory() string {
	if directory, err := invoke.HomeDir(); err == nil {
		return directory
	}
	return "/"
}

// openCommand is one command line for the new pane's shell. A plain pane gets
// a command that ends at once, which leaves the person's own shell there.
func openCommand(root home.Root, argv []string) string {
	if len(argv) == 0 {
		return "true"
	}
	words := []string{"/usr/bin/env", core.CommandWord(home.EnvHome + "=" + root.Dir)}
	for _, word := range argv {
		words = append(words, core.CommandWord(word))
	}
	return strings.Join(words, " ")
}

// openedPanes remembers which panes an open made on one server incarnation, for
// hosts whose panes hold no mark. It is never authority over a pane: it only
// stops a second open from making the same plain pane twice.
type openedPanes struct {
	Version int                 `json:"version"`
	Server  snapshotProcessWire `json:"server"`
	Panes   map[string]string   `json:"panes"`
	// Failed holds the panes in which a member's start was seen to end.
	Failed map[string]string `json:"failed,omitempty"`
}

func openedFile(hostName string) string { return "restore-opened-" + hostName + ".json" }

// standsForLimit bounds the name of the saved pane that another one stands for.
const standsForLimit = 256

// readOpened starts afresh for another server, whose panes are gone, and for a
// record it cannot read: the worst that follows is a plain pane opened twice.
func readOpened(root home.Root, hostName string, server core.ProcessIncarnation) openedPanes {
	fresh := openedPanes{Version: 1, Server: snapshotProcessWire(server), Panes: map[string]string{}, Failed: map[string]string{}}
	directory, err := os.Open(root.Dir)
	if err != nil {
		return fresh
	}
	defer directory.Close()
	data, err := readPrivateDocument(directory, openedFile(hostName), errors.New("not a private document"))
	var saved openedPanes
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.Version != 1 || saved.Server != fresh.Server || saved.Panes == nil {
		return fresh
	}
	if saved.Failed == nil {
		saved.Failed = map[string]string{}
	}
	return saved
}

func writeOpened(root home.Root, hostName string, opened openedPanes) error {
	_, err := writeRestoreReport(root, openedFile(hostName), opened)
	return err
}

// WriteOpenReport replaces the private report of the last open in this host.
func WriteOpenReport(root home.Root, hostName string, value any) (string, error) {
	return writeRestoreReport(root, "restore-last-"+hostName+".json", value)
}

// SelectorSources lists the stores that hold a selector: servers, and whether
// the built-in store does. A generation names its bytes, so any one of its
// stores is right; a manual name can mean different snapshots.
func SelectorSources(root home.Root, selector string) (servers []RecordedServer, builtin bool, err error) {
	for _, server := range AllServers(root) {
		if _, err := AcquireSource(root, server.Host, server.Socket, selector, ""); err == nil {
			servers = append(servers, server)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, false, err
		}
	}
	_, err = AcquireBuiltin(root, selector)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}
	return servers, err == nil, nil
}

// MemberPlan is the pre-launch decision for one saved member. Session is the
// saved session name used to open a tab, including the built-in fallback.
type MemberPlan struct {
	Session string
	Name    string
	Status  string
	Message string
	Retry   *string
}

// PlanMembers shares the checks used immediately before opening a pane.
// The built-in host is given no launcher: reaching the start boundary is
// enough to report a planned start.
func (s Source) PlanMembers(ctx context.Context, root home.Root, destination string, running MemberRunning) (map[string]MemberPlan, error) {
	result := make(map[string]MemberPlan)
	for _, p := range s.Document.Snapshot.Panes {
		if p.Identity != nil && p.Command == nil {
			if _, ok := result[p.Identity.ID]; !ok {
				result[p.Identity.ID] = MemberPlan{Session: s.sessionOf(p.Window)}
			}
		}
	}
	if destination == "pty" {
		choice, _ := s.BuiltinMembers()
		choice.Held = s.Held
		for _, row := range choice.Restore(ctx, root, false, running, func(context.Context, core.IdentityID, string, bool, bool) BuiltinRestoreStart {
			return BuiltinRestoreStart{}
		}) {
			id := string(row.IdentityID)
			status := row.Status
			if row.Reason == "ended" {
				status = "ended"
			}
			result[id] = MemberPlan{result[id].Session, row.Name, status, row.Message, row.Retry}
		}
		return result, ctx.Err()
	}
	rows, _, err := s.plan(ctx, root, "", destination, running)
	if err != nil && !errors.Is(err, ErrRestoreMembersUnknown) {
		return nil, err
	}
	for _, row := range rows {
		if row.saved.Identity == nil || row.saved.Command != nil {
			continue
		}
		id := row.saved.Identity.ID
		if result[id].Status == "" {
			result[id] = MemberPlan{result[id].Session, row.Name, row.Status, row.Message, row.RetryCommand()}
		}
	}
	return result, ctx.Err()
}

func (s Source) openKey(recorded string) string {
	if s.Host == builtinStoreKey {
		return builtinStoreKey + "/" + recorded
	}
	return restoredFrom(s.Document.Snapshot.Server, recorded)
}

func (opened openedPanes) lookup(key string, live map[string]bool, complete bool) (string, bool) {
	earlier, known := opened.Panes[key]
	return earlier, known && (live[earlier] || !complete)
}

// PendingTabs accounts for a previous open in a host that opens a tab per
// pane. It observes only. No command is built or sent to a pane.
func (s Source) PendingTabs(ctx context.Context, root home.Root, destination string, host OpenHost, decisions map[string]MemberPlan) (map[string]bool, error) {
	server, live, complete, err := host.Observe(ctx)
	if err != nil {
		return nil, err
	}
	opened := readOpened(root, destination, server)
	keeps, sameRun := s.keptBy(ctx, destination, host, server)
	windows := map[string]bool{}
	for _, pane := range s.Document.Snapshot.Panes {
		if pane.LeftBy != "" {
			continue
		}
		key := s.openKey(pane.ID)
		earlier, known := opened.lookup(key, live, complete)
		if pane.Identity == nil || pane.Command != nil {
			if !known && !(keeps && (sameRun || live[pane.Native] || !complete)) {
				windows[pane.Window] = true
			}
			continue
		}
		id := pane.Identity.ID
		d := decisions[id]
		if known && d.Status == "started" && !(destination == "tmux" && opened.Failed[key] == earlier) {
			d.Status, d.Message = "needs_you", "its pane is open, but it is not running"
			decisions[id] = d
		}
	}
	return windows, nil
}
