package workspace

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

type LayoutRestoreResult struct {
	Sessions  []RestoreSessionResult `json:"sessions"`
	Windows   []RestoreCoordinate    `json:"windows"`
	Panes     []RestoreCoordinate    `json:"panes"`
	Fallbacks []RestoreFallback      `json:"fallbacks"`
	Failures  []string               `json:"failures"`
	Revival   []RestoreOmission      `json:"revival,omitempty"`
	// Stopped says that the person ended the restore before it was done.
	Stopped       bool `json:"stopped,omitempty"`
	revivalFailed bool
	// notRunning says that a saved member does not run, whatever the reason. One
	// that was removed from TMT is not expected to.
	notRunning bool
}

type RestoreSessionResult struct {
	Recorded          string  `json:"recorded"`
	Name              string  `json:"name"`
	Action            string  `json:"action"`
	Native            *string `json:"native"`
	RestoredAs        *string `json:"restoredAs"`
	RetainedBootstrap *string `json:"retainedBootstrap"`
	RetainedReason    *string `json:"retainedReason,omitempty"`
}

type RestoreCoordinate struct {
	Recorded string `json:"recorded"`
	Native   string `json:"native"`
}

type RestoreFallback struct {
	Pane   string `json:"pane"`
	Wanted string `json:"wanted"`
	Used   string `json:"used"`
}

type RestoreOmission struct {
	Recorded string  `json:"recorded"`
	Native   *string `json:"native"`
	Name     string  `json:"name"`
	Status   string  `json:"status"`
	Message  string  `json:"message"`
	// Steps tells when each step of this member's start was seen.
	Steps *StartSteps `json:"steps,omitempty"`
	retry *string
	// removed says that the member was taken out of TMT after it was saved.
	removed bool
}

// RetryCommand starts a member whose start failed. The message names it too.
func (r RestoreOmission) RetryCommand() *string { return r.retry }

// notRunning says that this member should run and does not.
func (r RestoreOmission) notRunning() bool {
	return !r.removed && (r.Status == "needs_you" || r.Status == "failed")
}

// Partial says that the workspace is not all there: something did not open, or
// a saved member does not run.
func (r LayoutRestoreResult) Partial() bool { return r.failed() || r.notRunning }

func (r LayoutRestoreResult) failed() bool {
	return len(r.Failures) != 0 || r.revivalFailed || r.Stopped
}

func (r PreparedLayout) Document() Document { return r.document }

// ErrRestoreIdentities marks a failed read of the saved panes' current
// identities, before any host work (native workspace_restore_command.rs::identities).
var ErrRestoreIdentities = errors.New("Could not read current workspace identities")

// ErrRestoreMembersUnknown refuses a full restore of members this data
// directory has never held: it would only open empty shells.
var ErrRestoreMembersUnknown = errors.New("None of the saved members exist here")

// MemberRunning reports whether a recorded binding still holds a live agent,
// on whichever host it names.
type MemberRunning func(context.Context, core.Identity, core.Binding) (bool, error)

// Restore applies the admitted layout. An explicit Core executable enables
// revival on exact, invocation-owned targets issued by the guarded tmux host.
//
// The whole has no time limit, only each call (#8948). When ctx ends, the call
// under way is finished, nothing new begins, and the result says what is there.
func (r PreparedLayout) Restore(ctx context.Context, client tmux.Client, root home.Root, explicitGeneration bool, executable string, running MemberRunning) (LayoutRestoreResult, error) {
	snapshot := r.document.Snapshot
	var revival []preparedRevival
	if executable != "" {
		records, err := readSettled(ctx, func(ctx context.Context) ([]PreviewRecord, error) {
			return ReadPreviewRecords(ctx, root, snapshot)
		})
		if err != nil {
			return LayoutRestoreResult{}, fmt.Errorf("%w: %w", ErrRestoreIdentities, err)
		}
		if len(records) == 0 && slices.ContainsFunc(snapshot.Panes, func(pane SnapshotPane) bool { return pane.Identity != nil }) {
			return LayoutRestoreResult{}, ErrRestoreMembersUnknown
		}
		revival = prepareRevival(snapshot, records, executable, "tmux")
		startFailedAgain(ctx, revival, records, executable)
		skipRunningMembers(ctx, revival, records, running)
		holdMembers(revival, r.Held)
		holdCommands(revival, r.Refuse)
		if r.document.Rest && r.document.PlainOf == "" {
			// A window without anybody to start would only be an empty shell.
			snapshot, _ = snapshot.only(func(id string) bool {
				return slices.ContainsFunc(revival, func(row preparedRevival) bool {
					return len(row.argv) != 0 && row.saved.Identity != nil && row.saved.Identity.ID == id
				})
			})
		}
	}
	caller := ctx
	ctx = context.WithoutCancel(ctx)
	host, err := client.BeginWorkspaceRestore(ctx, snapshot.Server.Socket)
	if err != nil {
		return LayoutRestoreResult{}, err
	}
	observed, err := host.RestoreSessions(ctx)
	if err != nil {
		return LayoutRestoreResult{}, err
	}
	live, fresh := liveRestoreSessions(observed)
	if r.document.PlainOf != "" {
		snapshot = snapshot.notOpenYet(host.Process() == snapshot.Server.Process, host.Marked)
	}
	sessions, err := planRestoreSessions(snapshot, live, host.Process() == snapshot.Server.Process, r.document.Rest)
	if err != nil {
		return LayoutRestoreResult{}, err
	}
	state := restoreApplication{
		progress: r.Progress, stopped: func() bool { return caller.Err() != nil },
		host: host, snapshot: snapshot, sameServer: host.Process() == snapshot.Server.Process, owned: make(map[string]tmux.RestoredTarget),
		windows: make(map[string]restoreWindow, len(r.windows)),
		result: LayoutRestoreResult{Sessions: []RestoreSessionResult{}, Windows: []RestoreCoordinate{},
			Panes: []RestoreCoordinate{}, Fallbacks: []RestoreFallback{}, Failures: []string{}},
	}
	if executable != "" {
		state.idle = make(map[string]bool)
		state.targets, state.adopted = make(map[string]tmux.RestoredTarget), make(map[string]tmux.RestoredTarget)
		for _, row := range revival {
			if len(row.argv) != 0 {
				state.idle[row.Recorded] = true
			}
		}
	}
	for _, window := range r.windows {
		state.windows[window.window.ID] = window
		if executable != "" {
			continue
		}
		for _, pane := range window.floating {
			row := RestoreOmission{Recorded: pane.ID, Name: pane.ID, Status: "skipped", Message: "skipped (floating pane)"}
			if pane.Identity != nil || pane.Command != nil {
				row.Status, row.Message = "needs_you", "needs you (floating pane is not restored; start it yourself)"
				if pane.Identity != nil {
					row.Name = pane.Identity.Name
				} else if len(pane.Command.Argv) > 1 {
					row.Name = pane.Command.Argv[1]
				}
			}
			state.result.Revival = append(state.result.Revival, row)
		}
	}
	for number, plan := range sessions {
		row := RestoreSessionResult{Recorded: plan.recorded.ID, Name: plan.recorded.Name, Action: plan.action}
		switch {
		case plan.action == "skip_existing":
		case state.stopped() || len(state.result.Failures) != 0 && host.Lost(ctx):
			row.Action = "not_attempted"
		default:
			if plan.action == "merge" || plan.name != plan.recorded.Name {
				row.RestoredAs = &plan.name
			}
			state.failed = nil
			state.applySession(ctx, plan, fresh[plan.name], &row)
			if len(state.failed) != 0 {
				state.result.Failures = append(state.result.Failures, restoreSessionFailure(row, state.failed))
			}
			if r.Progress != nil {
				state := "is open"
				if row.Action == "partial" {
					state = "is not complete"
				}
				r.Progress(row.Name, fmt.Sprintf("session %d of %d %s", number+1, len(sessions), state))
			}
		}
		state.result.Sessions = append(state.result.Sessions, row)
	}
	if executable != "" {
		state.revive(ctx, caller, root, revival)
	}
	state.result.Stopped = state.stopped()
	if !state.result.failed() && explicitGeneration && r.document.Generation != nil {
		var expected *string
		if r.document.Baseline != nil {
			expected = &r.document.Baseline.ID
		}
		if _, err := AcceptRestoredGeneration(root, snapshot.Server.Socket, r.document.Generation.ID, expected); err != nil {
			state.result.Failures = append(state.result.Failures, "Restored, but tmt could not record this as the recovery choice: "+strings.TrimSuffix(err.Error(), ".")+". Check tmt workspace ls before restoring again.")
		}
	}
	return state.result, nil
}

// restoreSessionFailure names what did not open in one session, and how the
// next restore goes on from there.
func restoreSessionFailure(row RestoreSessionResult, failed []error) string {
	var reasons []string
	for _, err := range failed {
		if reason := strings.TrimSuffix(err.Error(), "."); !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
	}
	message := fmt.Sprintf("Session %q: %s", row.Name, strings.Join(reasons, "; "))
	if row.Native == nil {
		return message + ". Run the restore again to open it"
	}
	name := row.Name
	if row.RestoredAs != nil {
		name = *row.RestoredAs
	}
	return message + fmt.Sprintf(". The rest of session %s (%s) is open. Run the restore again; it completes the same session", name, *row.Native)
}

type restoreApplication struct {
	host     *tmux.WorkspaceRestoreHost
	snapshot Snapshot
	// sameServer says that the server which was saved still runs.
	sameServer bool
	windows    map[string]restoreWindow
	owned      map[string]tmux.RestoredTarget
	idle       map[string]bool
	// targets are the panes this restore opened, and adopted those that an
	// earlier one opened in a session it did not finish.
	targets, adopted map[string]tmux.RestoredTarget
	// opened is when each saved pane was opened.
	opened   map[string]uint64
	progress func(name, message string)
	stopped  func() bool
	result   LayoutRestoreResult
	// failed is what did not work in the session under construction.
	failed []error
}

func (r *restoreApplication) mark(pane string) string { return restoredFrom(r.snapshot.Server, pane) }

// fail notes an error and reports whether the rest can still be tried.
func (r *restoreApplication) fail(ctx context.Context, what string, err error) bool {
	r.failed = append(r.failed, fmt.Errorf("%s: %w", what, err))
	return !r.host.Lost(ctx)
}

// applySession opens or completes one session. A window or pane that fails is
// noted and left out; the others are still opened.
func (r *restoreApplication) applySession(ctx context.Context, plan restoreSessionPlan, anchor tmux.RestoredTarget, result *RestoreSessionResult) {
	unfinished := unfinishedFrom(r.snapshot.Server, plan.recorded.ID)
	placeholder := bootstrapMark(r.snapshot.Server, plan.recorded.ID)
	result.Action = "partial"
	var bootstrap tmux.RestoredTarget
	var width, height uint64
	switch plan.action {
	case "complete":
		var found bool
		if anchor, found = r.host.Adopt(ctx, plan.session, ""); !found {
			r.fail(ctx, "it", errors.New("none of its panes could be read"))
			return
		}
		if left, found := r.host.AdoptBootstrap(ctx, plan.session, placeholder); found {
			anchor, bootstrap = left, left
		}
	case "merge":
	default:
		seed, mark := plan.seedWindow, placeholder
		if seed == "" {
			seed = plan.links[0].window
		}
		window := r.windows[seed]
		name, cwd := "tmt-restore-bootstrap", restoreDirectory(window.panes[0].Cwd)
		if plan.seedWindow != "" {
			name, cwd, mark = window.window.Name, r.chooseDirectory(window.panes[0]), r.mark(window.panes[0].ID)
		}
		width, height = window.window.Width, window.window.Height
		var err error
		anchor, err = r.host.CreateSession(ctx, plan.name, name, cwd, width, height, plan.seedWindow == "" || r.idle[window.panes[0].ID], unfinished, mark)
		if err != nil && anchor.Session == "" {
			r.fail(ctx, "it did not open", err)
			return
		}
		result.Native = &anchor.Session
		if err != nil && !r.fail(ctx, "its server", err) {
			return
		}
		index := anchor.Index
		if plan.seedWindow == "" {
			bootstrap, index = anchor, *plan.bootstrap
		} else {
			for _, link := range plan.links {
				if link.window == seed {
					index = link.index
					break
				}
			}
		}
		if anchor.Index != index {
			if err := r.host.MoveWindow(ctx, anchor, index); err != nil && !r.fail(ctx, "its first window", err) {
				return
			}
		}
		if plan.seedWindow != "" && !r.applyWindow(ctx, window, map[string]tmux.RestoredTarget{window.panes[0].ID: anchor}, cwd, false, true) {
			return
		}
	}
	result.Native = &anchor.Session
	if bootstrap.Pane != "" {
		result.RetainedBootstrap = &bootstrap.Pane
	}
	for _, link := range plan.links {
		if link.window == plan.seedWindow {
			continue
		}
		if r.stopped() {
			return
		}
		if !r.openLink(ctx, plan, anchor, link, unfinished, width, height) {
			return
		}
	}
	if len(r.failed) != 0 || r.stopped() {
		return // The mark of an unfinished session stays, for the next restore.
	}
	if plan.action != "merge" {
		for _, link := range plan.links {
			// A completed session is in use: its window stays selected.
			if link.active && plan.action != "complete" {
				if err := r.host.SelectWindow(ctx, anchor, r.owned[link.window], link.index); err != nil {
					r.fail(ctx, "its active window", err)
				}
				break
			}
		}
	}
	if plan.joins {
		result.Action = "completed"
		return
	}
	if err := r.host.MarkSession(ctx, anchor, restoredFrom(r.snapshot.Server, plan.recorded.ID)); err != nil {
		r.fail(ctx, "it could not be marked as complete", err)
		return
	}
	if bootstrap.Pane != "" {
		// Native workspace_restore.rs:620-627: every link succeeded; a placeholder
		// tmt cannot prove its own is kept with the reason and never killed.
		kept, err := r.host.RemoveBootstrap(ctx, bootstrap)
		if err != nil {
			r.fail(ctx, "its placeholder shell", err)
			return
		}
		if kept == "" {
			result.RetainedBootstrap = nil
		} else {
			result.RetainedReason = &kept
		}
	}
	if len(r.failed) == 0 {
		result.Action = map[string]string{"create": "created", "merge": "merged", "complete": "completed"}[plan.action]
	}
}

// openLink puts one saved window into the session: the one an earlier restore
// opened there, one that is open in another session, or a new one. False means
// that the server is lost.
func (r *restoreApplication) openLink(ctx context.Context, plan restoreSessionPlan, anchor tmux.RestoredTarget, link restoreLink, unfinished string, width, height uint64) bool {
	window := r.windows[link.window]
	what := fmt.Sprintf("window %q", window.window.Name)
	index := link.index
	owned, exists := r.owned[link.window]
	if plan.action == "complete" {
		here := make(map[string]tmux.RestoredTarget)
		for _, pane := range window.panes {
			if target, found := r.host.Adopt(ctx, plan.session, r.mark(pane.ID)); found {
				here[pane.ID] = target
			} else if target, found := r.host.Adopt(ctx, "", r.mark(pane.ID)); found && !exists {
				owned, exists = target, true
			}
		}
		if len(here) != 0 {
			return r.applyWindow(ctx, window, here, "", true, false)
		}
		index = r.host.FreeIndex(plan.session, index)
	}
	if exists {
		if err := r.host.LinkWindow(ctx, anchor, owned, index); err != nil {
			return r.fail(ctx, what, err)
		}
		r.owned[link.window] = owned
		return true
	}
	cwd := r.chooseDirectory(window.panes[0])
	target, err := r.host.CreateWindow(ctx, anchor, index, window.window.Name, cwd, r.idle[window.panes[0].ID], unfinished, r.mark(window.panes[0].ID))
	if err != nil {
		return r.fail(ctx, what, err)
	}
	return r.applyWindow(ctx, window, map[string]tmux.RestoredTarget{window.panes[0].ID: target}, cwd, false,
		window.window.Width == width && window.window.Height == height)
}

// applyWindow opens the panes a window still misses and lays them out. Sized
// says that the window already has its saved size. False means that the server
// is lost.
func (r *restoreApplication) applyWindow(ctx context.Context, window restoreWindow, panes map[string]tmux.RestoredTarget, cwd string, adopted, sized bool) (alive bool) {
	what := fmt.Sprintf("window %q", window.window.Name)
	var first tmux.RestoredTarget
	present := len(panes)
	for _, pane := range window.panes {
		target, found := panes[pane.ID]
		if !found {
			continue
		}
		if first.Pane == "" {
			first = target
			r.owned[window.window.ID] = first
			r.result.Windows = append(r.result.Windows, RestoreCoordinate{Recorded: window.window.ID, Native: first.Window})
		}
		if adopted {
			r.result.Panes = append(r.result.Panes, RestoreCoordinate{Recorded: pane.ID, Native: target.Pane})
			if r.adopted != nil {
				r.adopted[pane.ID] = target
			}
		} else {
			r.rememberRebuiltPane(pane.ID, target)
		}
	}
	if adopted {
		present = r.host.Panes(first.Session, first.Window)
	} else if !r.verifyDirectory(ctx, window.panes[0].ID, first, cwd) {
		return false
	}
	if len(window.panes) == 1 && window.borderStatus == "off" && (sized || adopted) {
		return true // One pane fills its window: there is nothing to lay out.
	}
	if len(window.panes) == 1 {
		if err := r.host.FrameWindow(ctx, first, window.borderStatus, window.window.Width, window.window.Height); err != nil {
			return r.fail(ctx, what, errors.Join(err, r.host.ReleaseWindowSize(ctx, first)))
		}
		return true
	}
	defer func() {
		// The size is held only while the window is built.
		if err := r.host.ReleaseWindowSize(ctx, first); err != nil {
			alive = r.fail(ctx, what, err) && alive
		}
	}()
	if err := r.host.PrepareWindow(ctx, first, window.borderStatus, window.window.Width, window.window.Height); err != nil && !r.fail(ctx, what, err) {
		return false
	}
	byID := make(map[string]SnapshotPane, len(window.panes))
	for _, pane := range window.panes {
		byID[pane.ID] = pane
	}
	complete := true
	for _, split := range window.splits {
		id := savedPaneID(split.created)
		if _, open := panes[id]; open {
			continue
		}
		if r.stopped() {
			return true
		}
		beside, found := panes[savedPaneID(split.target)]
		if !found {
			beside = first
		}
		cwd := r.chooseDirectory(byID[id])
		created, err := r.host.SplitWindow(ctx, beside, split.axis == 'h', split.extent, cwd, r.idle[id], r.mark(id))
		if err != nil {
			complete = false
			if !r.fail(ctx, what, err) {
				return false
			}
			continue
		}
		present++
		panes[id] = created
		r.rememberRebuiltPane(id, created)
		if !r.verifyDirectory(ctx, id, created, cwd) {
			return false
		}
	}
	if !complete || present != len(window.panes) {
		return true // A saved layout fits only the panes it was saved with.
	}
	raw, err := r.host.WindowLayout(ctx, first)
	if err != nil {
		return r.fail(ctx, what, err)
	}
	layout, err := window.layoutForServer(raw)
	if err != nil {
		return r.fail(ctx, what, err)
	}
	if err := r.host.SelectLayout(ctx, first, layout); err != nil {
		return r.fail(ctx, what, err)
	}
	active, restored := panes[window.window.ActivePane]
	if !restored {
		// A floating pane has no new target. Its omission is reported.
		active = first
	}
	if err := r.host.SelectPane(ctx, active, window.zoomed); err != nil {
		return r.fail(ctx, what, err)
	}
	return true
}

func (r *restoreApplication) rememberRebuiltPane(id string, target tmux.RestoredTarget) {
	r.result.Panes = append(r.result.Panes, RestoreCoordinate{Recorded: id, Native: target.Pane})
	if r.targets != nil {
		r.targets[id] = target
	}
	if r.opened == nil {
		r.opened = make(map[string]uint64)
	}
	r.opened[id] = stepTime(time.Now())
}

type preparedRevival struct {
	RestoreOmission
	terminal string
	saved    SnapshotPane
	argv     []string
	floating bool
	// stale says that the last start failed; again, that it is over and the
	// member starts once more. agent is the one recorded then.
	stale, again bool
	agent        *core.ProcessIncarnation
}

func prepareRevival(snapshot Snapshot, records []PreviewRecord, executable, destination string) []preparedRevival {
	plans := planPreviewPanes(snapshot, records)
	rows := make([]preparedRevival, 0, len(plans))
	for i, plan := range plans {
		saved := snapshot.Panes[i]
		name := saved.ID
		switch {
		case saved.Identity != nil:
			name = saved.Identity.Name
		case saved.Command != nil:
			name = saved.Command.Argv[1]
		}
		// The saved ID names the member; it may have been renamed since.
		if saved.Command == nil && plan.Identity != nil {
			name = string(plan.Identity.Name)
		}
		row := preparedRevival{
			RestoreOmission: RestoreOmission{Recorded: saved.ID, Name: name, Status: "skipped", Message: "skipped (ordinary shell)"},
			saved:           saved, floating: plan.Action == "floating",
		}
		// A bare resume would follow the member's last headless launch out of this pane.
		if saved.Command == nil && plan.Identity != nil && (plan.Identity.Headless || saved.Identity.Headless) {
			row.terminal = destination
		}
		switch {
		case row.floating:
			row.Message = "skipped (floating pane)"
			if saved.Command != nil {
				row.needsYou("floating pane is not restored; start it yourself")
			} else if saved.Identity != nil {
				row.needsYou("floating pane is not restored; " + row.resumeCommand(""))
			}
		case plan.Action == "resumable" || plan.Action == "relaunch_command":
			row.prepareCommand(executable)
		case plan.Action == "identity_missing":
			row.removed = true
			row.needsYou("original identity is missing")
		case plan.Action == "no_remembered_session":
			command := row.retry("--new")
			row.needsYou("no remembered conversation; " + command)
			row.RestoreOmission.retry = &command
		case plan.Action == "stale_requires_retry":
			row.stale = true
			row.needsYou("its last start failed; " + row.resumeCommand(""))
		}
		rows = append(rows, row)
	}
	return rows
}

func (r *preparedRevival) prepareCommand(executable string) {
	if info, err := os.Stat(r.saved.Cwd); err != nil || !info.IsDir() {
		command := r.resumeCommand("")
		if r.saved.Command != nil {
			words := make([]string, 0, len(r.saved.Command.Argv))
			for _, word := range r.saved.Command.Argv {
				words = append(words, core.CommandWord(word))
			}
			command = "run " + strings.Join(words, " ")
		}
		r.needsYou("directory " + core.CommandWord(r.saved.Cwd) + " is missing; recreate it, then " + command)
	} else if r.saved.Command != nil {
		r.argv = append([]string{executable}, r.saved.Command.Argv[1:]...)
		r.Status, r.Message = "relaunched", "relaunch started"
	} else {
		r.argv = []string{executable, "resume"}
		if r.terminal != "" {
			r.argv = append(r.argv, "--host", r.terminal)
		}
		r.argv = append(r.argv, "--", r.Name)
		r.Status, r.Message = "started", "resume started"
	}
}

func (r *preparedRevival) needsYou(reason string) {
	r.Status, r.Message = "needs_you", "needs you ("+reason+")"
}

// skipRunningMembers leaves a member that already runs where it is: opening it
// again would only show a refusal in a new pane.
func skipRunningMembers(ctx context.Context, rows []preparedRevival, records []PreviewRecord, running MemberRunning) {
	if running == nil {
		return
	}
	live := make(map[string]bool)
	for _, record := range records {
		if record.Binding == nil || record.Binding.Session.RuntimeState == "ended" {
			continue
		}
		// "unknown" is a live member too, such as one between two conversations.
		// An unreadable host decides nothing: resume itself refuses a live agent.
		observed, err := running(ctx, record.Identity, *record.Binding)
		live[string(record.Identity.ID)] = observed && err == nil
	}
	for i := range rows {
		if row := &rows[i]; row.saved.Identity != nil && row.saved.Command == nil && live[row.saved.Identity.ID] {
			row.argv = nil
			row.Status, row.Message = "skipped", "skipped (already running)"
		}
	}
}

// RefuseCommand says why the command that a pane was saved with is not started
// again, "" for one that is.
type RefuseCommand func(argv []string) string

func (refuse RefuseCommand) reason(pane SnapshotPane) string {
	if refuse == nil {
		return "its command cannot be checked"
	}
	return refuse(pane.Command.Argv)
}

// holdCommands leaves out what refuse does not allow, without refuse every one.
func holdCommands(rows []preparedRevival, refuse RefuseCommand) {
	for i := range rows {
		row := &rows[i]
		if len(row.argv) == 0 || row.saved.Command == nil {
			continue
		}
		if reason := refuse.reason(row.saved); reason != "" {
			row.argv = nil
			row.needsYou(reason)
		}
	}
}

// holdMembers leaves out the members that wait for a person's agreement.
func holdMembers(rows []preparedRevival, held map[core.IdentityID]bool) {
	for i := range rows {
		if row := &rows[i]; len(row.argv) != 0 && row.saved.Command == nil && held[core.IdentityID(row.saved.Identity.ID)] {
			row.argv = nil
			command := row.retry(acceptMissingOptions)
			row.needsYou(optionsMissing + command)
			row.RestoreOmission.retry = &command
		}
	}
}

const (
	acceptMissingOptions = "--accept-missing-options"
	optionsMissing       = "it would start without some of its start options, or they are not known; "
)

func (r *restoreApplication) revive(ctx, caller context.Context, root home.Root, rows []preparedRevival) {
	orderAsShown(r.snapshot, rows)
	names, err := r.currentNames(ctx, root)
	attempted := make(map[core.IdentityID]bool)
	var started []startedMember
	for _, row := range rows {
		if !row.floating {
			sent := time.Now()
			if target, ok := r.revivePane(ctx, root, &row, names, err, attempted); ok && row.saved.Command == nil {
				started = append(started, startedMember{row: len(r.result.Revival), id: core.IdentityID(row.saved.Identity.ID), name: row.Name,
					here:  func(binding core.Binding) bool { return r.host.Holds(target, binding) },
					ended: func() bool { return r.host.StartEnded(target) }, look: "its pane shows why", retry: row.retry,
					steps: StartSteps{PaneOpenedAtMs: r.opened[row.Recorded], CommandSentAtMs: stepTime(sent)}})
			}
		}
		r.result.Revival = append(r.result.Revival, row.RestoreOmission)
	}
	r.confirmStarts(caller, root, started)
	for i, row := range rows {
		r.result.notRunning = r.result.notRunning || row.saved.Command == nil && r.result.Revival[i].notRunning()
	}
}

// orderAsShown lists panes as the person sees them: by session, window and
// position, not by tmux ID.
func orderAsShown(snapshot Snapshot, rows []preparedRevival) {
	type place struct {
		session, window int
		pane            uint64
	}
	places := make(map[string]place)
	for _, session := range snapshot.Sessions {
		number, _ := strconv.Atoi(strings.TrimPrefix(session.ID, "$"))
		for index, link := range session.Windows {
			if at, seen := places[link.Window]; !seen || number < at.session {
				places[link.Window] = place{session: number, window: index}
			}
		}
	}
	slices.SortStableFunc(rows, func(a, b preparedRevival) int {
		left, right := places[a.saved.Window], places[b.saved.Window]
		return cmp.Or(cmp.Compare(left.session, right.session), cmp.Compare(left.window, right.window),
			cmp.Compare(a.saved.Index, b.saved.Index))
	})
}

const (
	// identityReadWithin bounds reading the store while members write to it.
	identityReadWithin = 3 * time.Second
)

// readSettled takes a store read again when it met a write: members write
// their own start while the others are being opened.
func readSettled[T any](ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, identityReadWithin)
	defer cancel()
	for {
		value, err := read(ctx)
		if err == nil || !pause(ctx, startConfirmPoll) {
			return value, err
		}
	}
}

// currentNames reads every saved member once, after the layout and before the
// first start.
func (r *restoreApplication) currentNames(ctx context.Context, root home.Root) (map[core.IdentityID]string, error) {
	records, err := readSettled(ctx, func(ctx context.Context) ([]PreviewRecord, error) {
		return ReadPreviewRecords(ctx, root, r.snapshot)
	})
	names := make(map[core.IdentityID]string, len(records))
	for _, record := range records {
		names[record.Identity.ID] = string(record.Identity.CanonicalName)
	}
	return names, err
}

func pause(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (r *preparedRevival) retry(flag string) string {
	return "cd " + core.CommandWord(r.saved.Cwd) + " && " + r.resumeCommand(flag)
}

func (r *preparedRevival) resumeCommand(flag string) string {
	if flag != "" {
		flag += " "
	}
	if r.terminal != "" {
		flag = "--host " + core.CommandWord(r.terminal) + " " + flag
	}
	return "tmt resume " + flag + "-- " + core.CommandWord(r.Name)
}

// next is the command for one row that did not start.
func (r *preparedRevival) next() string {
	if r.saved.Command != nil {
		return "run the restore again"
	}
	return "run the restore again, or " + r.retry("")
}

func (r *restoreApplication) revivePane(ctx context.Context, root home.Root, row *preparedRevival, names map[core.IdentityID]string,
	unread error, attempted map[core.IdentityID]bool,
) (tmux.RestoredTarget, bool) {
	target, mapped := r.targets[row.Recorded]
	member := row.saved.Command == nil && len(row.argv) != 0
	marker := r.mark(row.Recorded)
	if r.sameServer && !mapped {
		// The pane is still there, and has the mark of the restore that opened it.
		marker = cmp.Or(r.host.Mark(row.Recorded), marker)
	}
	if adopted, found := r.adopted[row.Recorded]; found && !mapped {
		row.Native = &adopted.Pane
		if row.saved.Command != nil && len(row.argv) != 0 {
			// The command starts only where an earlier restore had not started it.
			if target, mapped = r.host.IdlePane(ctx, marker); !mapped {
				row.Status, row.Message = "skipped", "skipped (its pane is open)"
				return target, false
			}
		}
	}
	if !mapped && r.stopped() && len(row.argv) != 0 {
		row.needsYou("the restore was stopped before it started; " + row.next())
		return target, false
	}
	if !mapped && len(row.argv) != 0 && row.Native == nil && r.unopened(row.saved.Window) {
		row.needsYou("its pane did not open; " + row.next())
		return target, false
	}
	if !mapped && member {
		// The session is open. Start the member where an earlier restore could
		// not, if nobody has used that pane since.
		target, mapped = r.host.IdlePane(ctx, marker)
		if !mapped && row.again && r.sameServer && r.host.Mark(row.Recorded) == "" && failedIn(root, "tmux", r.host.Process(), row.Recorded) {
			// A restore from another host opened it, without a mark.
			marker = ""
			target, mapped = r.host.IdlePaneAt(ctx, row.Recorded)
		}
		if !mapped {
			row.needsYou("its session is open, but it is not running; " + row.retry(""))
			return target, false
		}
	}
	if !mapped {
		if row.saved.Identity == nil && row.Native == nil {
			row.Status, row.Message = "skipped", "skipped (existing session)"
			if r.unopened(row.saved.Window) {
				row.Message = "skipped (its pane did not open)"
			}
		}
		return target, false
	}
	row.Native = &target.Pane
	if len(row.argv) == 0 {
		return target, false
	}
	if r.stopped() {
		row.needsYou("the restore was stopped before it started; " + row.next())
		return target, false
	}
	if member {
		id := core.IdentityID(row.saved.Identity.ID)
		if attempted[id] {
			row.Status, row.Message = "skipped", "skipped (identity already selected)"
			return target, false
		}
		if unread != nil || names[id] != string(core.NormalizeName(row.Name)) {
			// resume starts by name, so the name must still be this member's.
			row.needsYou("its name changed or could not be checked just now; run the restore again")
			return target, false
		}
		if row.again && !stillOver(ctx, root, id, row.agent) {
			row.needsYou("its last start failed, and another one may be under way; check tmt ls, then " + row.retry(""))
			return target, false
		}
		attempted[id] = true
	}
	argv := append([]string{"/usr/bin/env", home.EnvHome + "=" + root.Dir}, row.argv...)
	started, err := r.host.StartRevival(ctx, target, marker, row.saved.Cwd, argv)
	if err != nil {
		row.needsYou("startup refused or uncertain: " + strings.TrimSuffix(err.Error(), ".") + "; " + row.next())
		r.result.revivalFailed = true
		return target, false
	}
	return started, true
}

// confirmStarts settles every row whose start was asked for.
func (r *restoreApplication) confirmStarts(ctx context.Context, root home.Root, started []startedMember) {
	results := confirmStarts(ctx, root, started, func(row int, message string) {
		if r.progress != nil {
			r.progress(r.result.Revival[row].Name, message)
		}
	})
	for index, result := range results {
		row := &r.result.Revival[index]
		row.Status, row.Message, row.retry, row.Steps = result.Status, result.Message, result.Retry, result.Steps
		if result.Status != "started" {
			r.result.revivalFailed = true
		}
	}
}

// unopened says that no session with this window was already open or could be
// completed, so a pane that is missing is missing because of this restore.
func (r *restoreApplication) unopened(window string) bool {
	for i, session := range r.snapshot.Sessions {
		if slices.ContainsFunc(session.Windows, func(link SnapshotLink) bool { return link.Window == window }) {
			if action := r.result.Sessions[i].Action; action != "partial" && action != "not_attempted" {
				return false
			}
		}
	}
	return true
}

// verifyDirectory checks a pane that a person will type in. A pane that waits
// for its agent gets its folder with the start. False means that the server is
// lost.
func (r *restoreApplication) verifyDirectory(ctx context.Context, id string, target tmux.RestoredTarget, cwd string) bool {
	if r.idle[id] {
		return true
	}
	err := settleDirectory(ctx, cwd, time.Now().Add(directorySettle),
		func() (string, error) { return r.host.PaneDirectory(ctx, target) })
	return err == nil || r.fail(ctx, "pane "+id, err)
}

const (
	// directorySettle is how long a new pane may take to
	// reach its saved directory before a mismatch is final.
	directorySettle = 10 * time.Second
	// directoryRereadInterval is native CWD_POLL.
	directoryRereadInterval = 10 * time.Millisecond
)

// settleDirectory is native verify_cwd/settle_cwd (#7162): tmux returns from
// new-window and split-window before the forked pane has run its chdir, so an
// early read can show any other directory, or none. The pane is re-read every
// 10 ms until it reports the saved directory (or the same directory through
// links); a mismatch refuses with the last path only once until has passed.
func settleDirectory(ctx context.Context, cwd string, until time.Time, read func() (string, error)) error {
	for {
		actual, err := read()
		if err != nil {
			return err
		}
		if sameDirectory(actual, cwd) {
			return nil
		}
		left := time.Until(until)
		if left <= 0 {
			return directoryMismatch(actual, cwd)
		}
		timer := time.NewTimer(min(directoryRereadInterval, left))
		select {
		case <-ctx.Done():
			// The next read reports the restore deadline, as native's guard does.
		case <-timer.C:
		}
		timer.Stop()
	}
}

// sameDirectory is native same_directory after its exact comparison.
func sameDirectory(actual, expected string) bool {
	if actual == expected {
		return true
	}
	observed, observedErr := filepath.EvalSymlinks(actual)
	resolved, expectedErr := filepath.EvalSymlinks(expected)
	return actual != "" && observedErr == nil && expectedErr == nil && observed == resolved
}

func directoryMismatch(actual, cwd string) error {
	return fmt.Errorf("A restored pane opened in %s instead of %s, so look before you use it. Check that the directory is reachable and is not a link that moved", actual, cwd)
}

func (r *restoreApplication) chooseDirectory(pane SnapshotPane) string {
	cwd := restoreDirectory(pane.Cwd)
	if cwd != pane.Cwd {
		r.result.Fallbacks = append(r.result.Fallbacks, RestoreFallback{Pane: pane.ID, Wanted: pane.Cwd, Used: cwd})
	}
	return cwd
}

// restoreDirectory is native choose_cwd and nearest_directory
// (tmux/workspace_restore.rs:802-813, 1245-1257): a recorded directory that
// exists is kept; otherwise the nearest existing parent, and when the path has
// none (an empty or relative record, as a hand-edited or old file may hold),
// HOME if it is a directory, else `/`.
func restoreDirectory(cwd string) string {
	if isDirectory(cwd) {
		return cwd
	}
	for path := cwd; ; {
		parent, ok := parentPath(path)
		if !ok {
			break
		}
		if parent != "" && isDirectory(parent) {
			return parent
		}
		path = parent
	}
	if home, ok := invoke.LookupEnv("HOME"); ok && isDirectory(home) {
		return home
	}
	return "/"
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// parentPath is Rust's Path::parent for the paths a snapshot records: the root
// and the empty path have none, and a single relative name has the empty one.
// Unlike filepath.Dir it never resolves `..` or invents `.`.
func parentPath(path string) (string, bool) {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		return "", false
	}
	index := strings.LastIndexByte(trimmed, '/')
	if index < 0 {
		return "", true
	}
	if parent := strings.TrimRight(trimmed[:index], "/"); parent != "" {
		return parent, true
	}
	return "/", true
}

// WriteRestoreReport replaces the private last report with complete staged
// bytes. The report is diagnostic and never grants recovery authority.
func WriteRestoreReport(homeRoot home.Root, value any) (string, error) {
	return writeRestoreReport(homeRoot, "restore-last.json", value)
}

func writeRestoreReport(homeRoot home.Root, name string, value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if data, err = LimitRestoreReport(data); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(homeRoot.Dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	directory, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer directory.Close()
	store := publicationStore{directory: directory, root: root}
	if err := store.publishFile(name, data, publishReplace); err != nil {
		return "", err
	}
	return filepath.Join(homeRoot.Dir, name), nil
}

// LimitRestoreReport returns the bytes a restore report is written as: the
// document itself within the limit, and a shorter form over it. A
// command prints the document it wrote, so it asks for the same bytes.
func LimitRestoreReport(data []byte) ([]byte, error) {
	if len(data) <= maxDocumentBytes {
		return data, nil
	}
	return truncateRestoreReport(data)
}

// namedRow is what a report over the limit still says of one saved pane or
// member. The recorded pane and the identity are what a reader finds it by.
type namedRow struct {
	Recorded   string  `json:"recorded,omitempty"`
	IdentityID string  `json:"identityId,omitempty"`
	Name       *string `json:"name"`
	Status     string  `json:"status"`
	Reason     string  `json:"reason,omitempty"`
	Message    string  `json:"message"`
	Retry      *string `json:"retry,omitempty"`
	Session    string  `json:"session,omitempty"`
}

// namedRows shortens a list whose rows have names, false for any other list.
func namedRows(list []byte) ([]byte, bool) {
	var rows []namedRow
	if json.Unmarshal(list, &rows) != nil || rows == nil || slices.ContainsFunc(rows, func(row namedRow) bool { return row.Name == nil }) {
		return nil, false
	}
	short, err := json.Marshal(rows)
	return short, err == nil
}

// truncateRestoreReport shortens an object over the limit. Its windows, panes,
// revival and members keep who each row is, what happened and why, so nobody
// goes unnamed; a list without names goes. The order is native's: a removed
// member's place is taken by the last one, and truncated is set where it is or
// added last. What is left is written whatever its size, and a document that
// is not an object as it is.
func truncateRestoreReport(data []byte) ([]byte, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(data))
	if decoder.PeekKind() != '{' {
		return data, nil
	}
	if _, err := decoder.ReadToken(); err != nil {
		return nil, err
	}
	type member struct{ name, value []byte }
	var members []member
	for decoder.PeekKind() != '}' {
		name, err := decoder.ReadValue()
		if err != nil {
			return nil, err
		}
		name = bytes.Clone(name)
		value, err := decoder.ReadValue()
		if err != nil {
			return nil, err
		}
		members = append(members, member{name, bytes.Clone(value)})
	}
	find := func(name string) int {
		for i, entry := range members {
			if string(entry.name) == name {
				return i
			}
		}
		return -1
	}
	for _, name := range []string{`"windows"`, `"panes"`, `"revival"`, `"members"`} {
		if i := find(name); i >= 0 {
			if short, named := namedRows(members[i].value); named {
				members[i].value = short
				continue
			}
			members[i] = members[len(members)-1]
			members = members[:len(members)-1]
		}
	}
	if i := find(`"truncated"`); i >= 0 {
		members[i].value = []byte("true")
	} else {
		members = append(members, member{[]byte(`"truncated"`), []byte("true")})
	}
	out := []byte{'{'}
	for i, entry := range members {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(append(append(out, entry.name...), ':'), entry.value...)
	}
	return append(out, '}'), nil
}

// liveRestoreSessions keeps the read-only preview and the actual layout
// restore on the same session collision and merge rules.
func liveRestoreSessions(observed []tmux.RestoreSessionEvidence) ([]restoreLiveSession, map[string]tmux.RestoredTarget) {
	live := make([]restoreLiveSession, 0, len(observed))
	fresh := make(map[string]tmux.RestoredTarget)
	for _, session := range observed {
		row := restoreLiveSession{id: session.ID, name: session.Name, marker: session.Marker, viewed: session.Viewed}
		if session.Fresh != nil {
			row.freshWindow = &session.Fresh.Index
			fresh[session.Name] = *session.Fresh
		}
		live = append(live, row)
	}
	return live, fresh
}

// LayoutDestinations observes only the explicit saved socket. It does not
// acquire targets or apply a layout.
func (s Source) LayoutDestinations(ctx context.Context, client tmux.Client) (map[string]string, map[string]bool, error) {
	snapshot := s.Document.Snapshot
	host, err := client.BeginWorkspaceRestore(ctx, snapshot.Server.Socket)
	if err != nil {
		return nil, nil, err
	}
	seen, err := host.RestoreSessions(ctx)
	if err != nil {
		return nil, nil, err
	}
	live, _ := liveRestoreSessions(seen)
	same := host.Process() == snapshot.Server.Process
	if s.Document.PlainOf != "" {
		snapshot = snapshot.notOpenYet(same, host.Marked)
	}
	plans, err := planRestoreSessions(snapshot, live, same, s.Document.Rest)
	if err != nil {
		return nil, nil, err
	}
	names, windows := map[string]string{}, map[string]bool{}
	for _, plan := range plans {
		names[plan.recorded.Name] = plan.name
		for _, link := range plan.links {
			if link.create {
				windows[link.window] = true
			}
		}
	}
	return names, windows, nil
}
