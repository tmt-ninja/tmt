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

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

type LayoutRestoreResult struct {
	Sessions      []RestoreSessionResult `json:"sessions"`
	Windows       []RestoreCoordinate    `json:"windows"`
	Panes         []RestoreCoordinate    `json:"panes"`
	Fallbacks     []RestoreFallback      `json:"fallbacks"`
	Failures      []string               `json:"failures"`
	Revival       []RestoreOmission      `json:"revival,omitempty"`
	revivalFailed bool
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
}

func (r LayoutRestoreResult) Partial() bool { return len(r.Failures) != 0 || r.revivalFailed }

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
		revival = prepareRevival(snapshot, records, executable)
		skipRunningMembers(ctx, revival, records, running)
	}
	budget := layoutBudget(len(snapshot.Panes))
	callerCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	host, err := client.BeginWorkspaceRestore(ctx, snapshot.Server.Socket)
	if err != nil {
		return LayoutRestoreResult{}, err
	}
	observed, err := host.RestoreSessions(ctx)
	if err != nil {
		return LayoutRestoreResult{}, err
	}
	live := make([]restoreLiveSession, 0, len(observed))
	fresh := make(map[string]tmux.RestoredTarget)
	for _, session := range observed {
		row := restoreLiveSession{id: session.ID, name: session.Name, marker: session.Marker}
		if session.Fresh != nil {
			row.freshWindow = &session.Fresh.Index
			fresh[session.Name] = *session.Fresh
		}
		live = append(live, row)
	}
	sessions, err := planRestoreSessions(snapshot, live, host.Process() == snapshot.Server.Process)
	if err != nil {
		return LayoutRestoreResult{}, err
	}
	state := restoreApplication{
		host: host, snapshot: snapshot, owned: make(map[string]tmux.RestoredTarget),
		windows: make(map[string]restoreWindow, len(r.windows)),
		result: LayoutRestoreResult{Sessions: []RestoreSessionResult{}, Windows: []RestoreCoordinate{},
			Panes: []RestoreCoordinate{}, Fallbacks: []RestoreFallback{}, Failures: []string{}},
	}
	if executable != "" {
		state.idle = make(map[string]bool)
		state.targets = make(map[string]tmux.RestoredTarget)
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
	for _, plan := range sessions {
		row := RestoreSessionResult{Recorded: plan.recorded.ID, Name: plan.recorded.Name, Action: plan.action}
		switch {
		case plan.action == "skip_existing":
		case len(state.result.Failures) != 0 && host.Lost(ctx):
			row.Action = "not_attempted"
		default:
			if plan.action == "merge" || plan.name != plan.recorded.Name {
				row.RestoredAs = &plan.name
			}
			if err := state.applySession(ctx, plan, fresh[plan.name], &row); err != nil {
				row.Action = "partial"
				state.result.Failures = append(state.result.Failures, restoreSessionFailure(row, plan.action == "merge", err))
			}
		}
		state.result.Sessions = append(state.result.Sessions, row)
	}
	if executable != "" {
		state.revive(callerCtx, root, revival)
	}
	if !state.result.Partial() && explicitGeneration && r.document.Generation != nil {
		var expected *string
		if r.document.Baseline != nil {
			expected = &r.document.Baseline.ID
		}
		if _, err := AcceptRestoredGeneration(root, snapshot.Server.Socket, r.document.Generation.ID, expected); err != nil {
			state.result.Failures = append(state.result.Failures, "Restored, but tmt could not record this as the recovery choice: "+err.Error()+". Check tmt workspace ls before restoring again.")
		}
	}
	return state.result, nil
}

// restoreSessionFailure mirrors native partial_note at the session boundary,
// where both the restored session ID and the merge decision are known.
func restoreSessionFailure(row RestoreSessionResult, merged bool, err error) string {
	message := fmt.Sprintf("Session %q: %s", row.Name, err)
	if row.Native == nil {
		return message
	}
	if !strings.HasSuffix(message, ".") {
		message += "."
	}
	name := row.Name
	if row.RestoredAs != nil {
		name = *row.RestoredAs
	}
	if merged {
		return message + fmt.Sprintf(" Windows already added to your session %s (%s) stay; close them yourself before restoring again", name, *row.Native)
	}
	return message + fmt.Sprintf(" Session %s (%s) was left part restored; close that session yourself before restoring again", name, *row.Native)
}

type restoreApplication struct {
	host     *tmux.WorkspaceRestoreHost
	snapshot Snapshot
	windows  map[string]restoreWindow
	owned    map[string]tmux.RestoredTarget
	idle     map[string]bool
	targets  map[string]tmux.RestoredTarget
	result   LayoutRestoreResult
}

func (r *restoreApplication) applySession(ctx context.Context, plan restoreSessionPlan, anchor tmux.RestoredTarget, result *RestoreSessionResult) error {
	merged := plan.action == "merge"
	if !merged {
		seed := plan.seedWindow
		bootstrap := seed == ""
		if bootstrap {
			seed = plan.links[0].window
		}
		window := r.windows[seed]
		name, cwd := "tmt-restore-bootstrap", window.panes[0].Cwd
		if !bootstrap {
			name, cwd = window.window.Name, r.chooseDirectory(window.panes[0])
		} else {
			cwd = restoreDirectory(cwd)
		}
		var err error
		anchor, err = r.host.CreateSession(ctx, plan.name, name, cwd, window.window.Width, window.window.Height, bootstrap || r.idle[window.panes[0].ID])
		if anchor.Session != "" {
			result.Native = &anchor.Session
			if bootstrap {
				result.RetainedBootstrap = &anchor.Pane
			}
		}
		if err != nil {
			return err
		}
		if err := r.host.MarkSession(ctx, anchor, restoreUnfinished); err != nil {
			return err
		}
		index := anchor.Index
		if bootstrap {
			index = *plan.bootstrap
		} else {
			for _, link := range plan.links {
				if link.window == seed {
					index = link.index
					break
				}
			}
		}
		if anchor.Index != index {
			if err := r.host.MoveWindow(ctx, anchor, index); err != nil {
				return err
			}
		}
		if !bootstrap {
			if err := r.applyWindow(ctx, window, anchor, cwd); err != nil {
				return err
			}
		}
	} else {
		result.Native = &anchor.Session
	}
	for _, link := range plan.links {
		if link.window == plan.seedWindow {
			continue
		}
		if !link.create {
			owned, exists := r.owned[link.window]
			if !exists {
				return errRestoreTopology
			}
			if err := r.host.LinkWindow(ctx, anchor, owned, link.index); err != nil {
				return err
			}
			continue
		}
		window := r.windows[link.window]
		cwd := r.chooseDirectory(window.panes[0])
		target, err := r.host.CreateWindow(ctx, anchor, link.index, window.window.Name, cwd, r.idle[window.panes[0].ID])
		if err != nil {
			return err
		}
		if err := r.applyWindow(ctx, window, target, cwd); err != nil {
			return err
		}
	}
	if !merged {
		for _, link := range plan.links {
			if link.active {
				window, exists := r.owned[link.window]
				if !exists {
					return errRestoreTopology
				}
				if err := r.host.SelectWindow(ctx, anchor, window, link.index); err != nil {
					return err
				}
				break
			}
		}
	}
	if err := r.host.MarkSession(ctx, anchor, restoredFrom(r.snapshot.Server, plan.recorded.ID)); err != nil {
		return err
	}
	if result.RetainedBootstrap != nil {
		// Native workspace_restore.rs:620-627: every link succeeded; a placeholder
		// tmt cannot prove its own is kept with the reason and never killed.
		kept, err := r.host.RemoveBootstrap(ctx, anchor)
		if err != nil {
			return err
		}
		if kept == "" {
			result.RetainedBootstrap = nil
		} else {
			result.RetainedReason = &kept
		}
	}
	result.Action = "created"
	if merged {
		result.Action = "merged"
	}
	return nil
}

func (r *restoreApplication) applyWindow(ctx context.Context, window restoreWindow, first tmux.RestoredTarget, cwd string) (resultErr error) {
	windowID := window.window.ID
	r.owned[windowID] = first
	r.result.Windows = append(r.result.Windows, RestoreCoordinate{Recorded: windowID, Native: first.Window})
	panes := map[string]tmux.RestoredTarget{window.panes[0].ID: first}
	r.rememberRebuiltPane(window.panes[0].ID, first)
	if err := r.verifyDirectory(ctx, first, cwd); err != nil {
		return err
	}
	if err := r.host.SetBorderStatus(ctx, first, window.borderStatus); err != nil {
		return err
	}
	defer func() {
		resultErr = releaseHeldWindowSize(ctx, resultErr, func(cleanup context.Context) error {
			return r.host.ReleaseWindowSize(cleanup, first)
		})
	}()
	if err := r.host.SetWindowSize(ctx, first, window.window.Width, window.window.Height); err != nil {
		return err
	}
	byID := make(map[string]SnapshotPane, len(window.panes))
	for _, pane := range window.panes {
		byID[pane.ID] = pane
	}
	for _, split := range window.splits {
		id := savedPaneID(split.created)
		cwd := r.chooseDirectory(byID[id])
		created, err := r.host.SplitWindow(ctx, panes[savedPaneID(split.target)], split.axis == 'h', split.extent, cwd, r.idle[id])
		if err != nil {
			return err
		}
		panes[id] = created
		r.rememberRebuiltPane(id, created)
		if err := r.verifyDirectory(ctx, created, cwd); err != nil {
			return err
		}
	}
	raw, err := r.host.WindowLayout(ctx, first)
	if err != nil {
		return err
	}
	layout, err := window.layoutForServer(raw)
	if err != nil {
		return err
	}
	if err := r.host.SelectLayout(ctx, first, layout); err != nil {
		return err
	}
	active, restored := panes[window.window.ActivePane]
	if !restored {
		// A floating pane has no new target. Its omission is reported.
		active = first
	}
	return r.host.SelectPane(ctx, active, window.zoomed)
}

func (r *restoreApplication) rememberRebuiltPane(id string, target tmux.RestoredTarget) {
	r.result.Panes = append(r.result.Panes, RestoreCoordinate{Recorded: id, Native: target.Pane})
	if r.targets != nil {
		r.targets[id] = target
	}
}

type preparedRevival struct {
	RestoreOmission
	saved    SnapshotPane
	argv     []string
	floating bool
}

func prepareRevival(snapshot Snapshot, records []PreviewRecord, executable string) []preparedRevival {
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
		switch {
		case row.floating:
			row.Message = "skipped (floating pane)"
			if saved.Command != nil {
				row.needsYou("floating pane is not restored; start it yourself")
			} else if saved.Identity != nil {
				row.needsYou("floating pane is not restored; tmt resume -- " + core.CommandWord(name))
			}
		case plan.Action == "resumable" || plan.Action == "relaunch_command":
			row.prepareCommand(executable)
		case plan.Action == "identity_missing":
			row.needsYou("original identity is missing")
		case plan.Action == "no_remembered_session":
			row.needsYou("no remembered conversation")
		case plan.Action == "stale_requires_retry":
			row.needsYou("stale conversation; tmt resume --retry -- " + core.CommandWord(name))
		}
		rows = append(rows, row)
	}
	return rows
}

func (r *preparedRevival) prepareCommand(executable string) {
	if info, err := os.Stat(r.saved.Cwd); err != nil || !info.IsDir() {
		command := "tmt resume -- " + core.CommandWord(r.Name)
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
		r.argv = []string{executable, "resume", "--", r.Name}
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
		if record.Binding == nil || record.Binding.Session.RuntimeState != "running" {
			continue
		}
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

// startedMember is one start whose result is still to be read.
type startedMember struct {
	row    int
	id     core.IdentityID
	target tmux.RestoredTarget
	retry  string
}

func (r *restoreApplication) revive(ctx context.Context, root home.Root, rows []preparedRevival) {
	r.orderAsShown(rows)
	names, err := r.currentNames(ctx, root)
	attempted := make(map[core.IdentityID]bool)
	var started []startedMember
	for _, row := range rows {
		if !row.floating {
			if target, ok := r.revivePane(ctx, root, &row, names, err, attempted); ok && row.saved.Command == nil {
				started = append(started, startedMember{row: len(r.result.Revival), id: core.IdentityID(row.saved.Identity.ID),
					target: target, retry: row.retry()})
			}
		}
		r.result.Revival = append(r.result.Revival, row.RestoreOmission)
	}
	r.confirmStarts(ctx, root, started)
}

// orderAsShown lists panes as the person sees them: by session, window and
// position, not by tmux ID.
func (r *restoreApplication) orderAsShown(rows []preparedRevival) {
	type place struct {
		session, window int
		pane            uint64
	}
	places := make(map[string]place)
	for _, session := range r.snapshot.Sessions {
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
	// startConfirmWithin bounds waiting for every started member together.
	startConfirmWithin = 30 * time.Second
	startConfirmPoll   = 200 * time.Millisecond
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

func (r *preparedRevival) retry() string {
	return "cd " + core.CommandWord(r.saved.Cwd) + " && tmt resume -- " + core.CommandWord(r.Name)
}

func (r *restoreApplication) revivePane(ctx context.Context, root home.Root, row *preparedRevival, names map[core.IdentityID]string,
	unread error, attempted map[core.IdentityID]bool,
) (tmux.RestoredTarget, bool) {
	target, mapped := r.targets[row.Recorded]
	member := row.saved.Command == nil && len(row.argv) != 0
	if incomplete := r.incompleteSession(row.saved.Window); incomplete != "" {
		row.Status, row.Message = "skipped", fmt.Sprintf("skipped (session %q incomplete)", incomplete)
		return target, false
	}
	marker := restoredFrom(r.snapshot.Server, row.Recorded)
	if !mapped && member {
		// The session is open. Start the member where an earlier restore could
		// not, if nobody has used that pane since.
		if target, mapped = r.host.IdlePane(ctx, marker); !mapped {
			row.needsYou("its session is open, but it is not running; " + row.retry())
			return target, false
		}
	}
	if !mapped {
		if row.saved.Identity == nil {
			row.Status, row.Message = "skipped", "skipped (existing session)"
		}
		return target, false
	}
	row.Native = &target.Pane
	if len(row.argv) == 0 {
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
		attempted[id] = true
	}
	launch, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	argv := append([]string{"/usr/bin/env", home.EnvHome + "=" + root.Dir}, row.argv...)
	started, err := r.host.StartRevival(launch, target, marker, row.saved.Cwd, argv)
	if err != nil {
		row.needsYou("startup refused or uncertain: " + err.Error())
		r.result.revivalFailed = true
		return target, false
	}
	return started, true
}

// confirmStarts reads each started member's own record until it runs in its
// pane, its command has ended, or the time is up. Asking for a start is not a
// result: a missing provider otherwise reports success for a whole team.
func (r *restoreApplication) confirmStarts(ctx context.Context, root home.Root, started []startedMember) {
	if len(started) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, startConfirmWithin)
	defer cancel()
	ids := make([]core.IdentityID, 0, len(started))
	for _, member := range started {
		ids = append(ids, member.id)
	}
	for {
		running := make(map[core.IdentityID]string)
		// A read that met a write is taken again with the next round.
		records, err := storage.ReadWorkspacePreview(ctx, root, ids)
		for _, record := range records {
			if binding := record.Binding; binding != nil && binding.Session.RuntimeState == "running" &&
				binding.Server.Socket == r.snapshot.Server.Socket {
				running[record.Identity.ID] = binding.PaneID
			}
		}
		waiting := false
		for _, member := range started {
			row := &r.result.Revival[member.row]
			switch {
			case err == nil && running[member.id] == member.target.Pane:
				row.Status, row.Message = "started", "resumed"
			case r.host.StartEnded(member.target):
				row.Status, row.Message = "failed", "failed (it did not start; its pane shows why; "+member.retry+")"
			default:
				row.Status, row.Message = "unconfirmed", "still starting (not confirmed yet; check tmt ls)"
				waiting = true
			}
		}
		if !waiting || !pause(ctx, startConfirmPoll) {
			break
		}
	}
	for _, member := range started {
		if r.result.Revival[member.row].Status == "failed" {
			r.result.revivalFailed = true
		}
	}
}

func (r *restoreApplication) incompleteSession(window string) string {
	var incomplete string
	for i, session := range r.snapshot.Sessions {
		for _, link := range session.Windows {
			if link.Window != window {
				continue
			}
			switch r.result.Sessions[i].Action {
			case "created", "merged":
				return ""
			case "partial", "not_attempted":
				if incomplete == "" {
					incomplete = session.Name
				}
			}
		}
	}
	return incomplete
}

func (r *restoreApplication) verifyDirectory(ctx context.Context, target tmux.RestoredTarget, cwd string) error {
	return settleDirectory(ctx, cwd, time.Now().Add(directorySettle),
		func() (string, error) { return r.host.PaneDirectory(ctx, target) })
}

const (
	// directorySettle is native CWD_SETTLE: how long a new pane may take to
	// reach its saved directory before a mismatch is final.
	directorySettle = 2 * time.Second
	// directoryRereadInterval is native CWD_POLL.
	directoryRereadInterval = 10 * time.Millisecond
)

// settleDirectory is native verify_cwd/settle_cwd (#7162): tmux returns from
// new-window and split-window before the forked pane has run its chdir, so an
// early read can show any other directory, or none. The pane is re-read every
// 10 ms until it reports the saved directory (or the same directory through
// links); a mismatch refuses with the last path only once until has passed.
// Every read runs under the restore's context, so its deadline still bounds
// the wait.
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

// layoutBudget is native layout_deadline (cli workspace_restore_command.rs:24-27):
// 20 s plus half a second a pane, never more than two minutes.
func layoutBudget(panes int) time.Duration {
	return min(20*time.Second+time.Duration(panes)*500*time.Millisecond, 2*time.Minute)
}

// releaseGrace is native RELEASE_GRACE (tmux/workspace_restore.rs:36).
const releaseGrace = 2 * time.Second

// releaseHeldWindowSize is native release_window_size and the `laid_out.and(released)`
// that follows it (tmux/workspace_restore.rs:860-864, 983-998). `window-size manual`
// holds the saved geometry only while the window is built, so the override is
// released on every exit path once it was attempted, even after the restore's own
// deadline or cancellation, under the later of that deadline and now plus the grace.
// The build's own failure is the one reported; a release that fails alone fails
// the restore.
func releaseHeldWindowSize(ctx context.Context, built error, release func(context.Context) error) error {
	deadline := time.Now().Add(releaseGrace)
	if restore, ok := ctx.Deadline(); ok && restore.After(deadline) {
		deadline = restore
	}
	cleanup, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	released := release(cleanup)
	if built != nil {
		return built
	}
	return released
}

func directoryMismatch(actual, cwd string) error {
	return fmt.Errorf("A restored pane opened in %s instead of %s, so the restore stopped. Check that the directory is reachable and is not a link that moved, then restore again", actual, cwd)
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
// document itself within the limit, and native's truncated form over it. A
// command prints the document it wrote, so it asks for the same bytes.
func LimitRestoreReport(data []byte) ([]byte, error) {
	if len(data) <= maxDocumentBytes {
		return data, nil
	}
	return truncateRestoreReport(data)
}

// truncateRestoreReport is native write_report's step for a document over
// the limit (tmt-cli workspace_restore_command.rs :37-45): an object loses
// windows, panes, revival and members, in that order, and has truncated
// set; what is left is written whatever its size. The object is
// serde_json's map under preserve_order, so each removal is a swap_remove
// (the last member takes the removed one's place) and truncated is set
// where it is or added last. A document that is not an object is written
// as it is.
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
