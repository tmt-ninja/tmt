package ops

import (
	"maps"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's state (board/app.rs App): the frame reads it, input changes
// it. Fields join as their surfaces are ported; zero values are the
// native defaults (no overlay, no input, no search).

// boardHome is a loaded workspace view (board/home Home).
type boardHome struct {
	workspace OpsWorkspaceSnapshot
	live      rateView
	// reducedMotion is [board.token_rate] reduced_motion.
	reducedMotion bool
	// inboxWhole: the rows hold every open question of the inbox.
	inboxWhole bool
}

// boardView is the shown view (board/app View).
type boardView struct {
	// cursor is Core's change cursor read just before this load; nil when
	// it could not be read.
	refresh  *time.Duration
	cursor   *uint64
	began    time.Time // when this load began
	home     *boardHome
	me, meID *string
	// references is the identity listing this read took (refresh.rs).
	references     *boardInventory
	historyPending bool
	// replies is the view's bounded reply metadata (refresh.rs View.replies).
	replies []*Object
	// homeRate is each squad's held rate observation, by squad name.
	homeRate map[string]rateView
	// limits are the provider standings sampled with this read; nil when
	// the sample read nothing.
	limits []limitStanding
}

// rateView is a squad's roster input and its token-rate settings.
type rateView struct {
	input    rateInput
	settings TokenRate
}

type boardApp struct {
	rowTool    *rowDialog
	usageCache usageProjection
	rosterGen  uint64
	tree       treeProjection
	columns    agentColumns
	groups     groupProjections
	overview   overviewProjection
	keyTable   bindingProjection
	late       lateDialog
	paintKeys  Bindings

	view *boardView
	// besideSeen is the view whose started members were already looked at.
	besideSeen *boardView
	loading    bool // a switch is pending: shown != current
	tab        OpsTab
	workspace  OpsWorkspace
	resize     paneResize
	focus      int
	// Overlay, menu and search owners; the frame only asks whether each is
	// present until its surface is ported.
	modal, searching                     bool
	searchEditor                         tui.Editor
	searchHit, searchClear, toolbarHover tui.Rect
	pointerCue                           tui.Rect
	agentDock                            []agentControl
	goToHit                              tui.Rect
	agentPulse                           [4]agentJump
	// input is the open editor and its prompt (App.input).
	input       *boardInput
	err         *string
	asciiGlyphs bool
	// keyboardEnhanced: the terminal reports Shift+Enter (App.keyboard_enhanced).
	keyboardEnhanced bool
	// composer keeps unsent messages; inputViewport is the painted editor.
	composer      composerState
	inputViewport *tui.Rect
	inputCaret    *tui.Position
	mentions      mentionState
	skills        skillsState
	// working is the agents' working state from working.read (#8040).
	working workingReads
	said    saidReads
	watch   chatWatch
	look    Look
	// typed is the run of typing that the list's shortcuts leave alone.
	typed typedRun
	// terminal is the member frame's stream state.
	terminal terminalTab
	// tabHits are the tab strip\'s painted tabs.
	tabHits []tabHit
	// quit: the person asked to leave the board.
	quit bool
	// jobs wait for the loop to hand them to the action lane.
	jobs []LaneJob
	// savingPlacement: a placement write is on the lane.
	// popup closes the board after a successful jump (ui --popup); opener is
	// the view's opener program; refreshWanted asks the loop for a read.
	popup         bool
	viewLayer     *string
	opener        []string
	startProgram  func([]string) error
	refreshWanted bool
	// editAgain is the Edit that opens once the board has read its target.
	editAgain struct {
		target  *OpsTarget
		untilMS uint64
		trying  bool
	}
	// reload watches for a replaced launcher or a reload request;
	// pendingResume is a reload's carried state until the home view lands;
	// inFlight counts action-lane jobs not yet applied.
	reload        reloadWatch
	pendingResume *boardResume
	pendingTyping *carriedTyping
	inFlight      int
	// deletions are the members that this board deletes, or could not delete.
	deletions map[string]*memberDeletion
	// refusedRestarts are the refusals that wait on their rows to be read.
	refusedRestarts map[string]*refusedRestart
	listShown       bool // the Agents list is on this frame
	savingPlacement bool
	// clipboard is the view\'s clipboard program (ops.toml clipboard), or nil.
	clipboard []string
	// lastClick is the previous row press, for double-click.
	lastClick *lastClick
	// hits are the painted rows, quota lines and timer footers a press reaches.
	hits []boardHit
	// terminals are the built-in members\' extra terminals.
	terminals   memberTerminals
	discovery   discoveryState
	namePrompt  *boardNamePrompt
	confirm     *boardConfirm
	chart       *usageChart
	scrolls     scrollOffsets
	scrollFrame scrollFrame
	// leads is the originator results page; rowDetails the conversation's
	// held finals, sends and bodies; kept the kept-reply marks.
	leads leadsState
	// leadsDue: a view arrived and its originator read is still to offer.
	leadsDue bool
	// unread is the acknowledgment writer and the answers the last frame
	// painted.
	unread unreadSession
	// terminalSendState is the selected agent's terminal sends.
	terminalSendState terminalSends
	// standalone is the Run command controller.
	standalone standaloneState
	// glance is what the agents' own terminals show now: menus and status.
	glance glanceState
	// onlyUs hides messages between agents in every conversation.
	onlyUs bool
	// providerAnswer is the provider form answer dialog and its drafts.
	providerAnswer providerAnswerState
	// saved is the saved terminals: their rows, preview and move.
	saved savedTerminals
	// runWorker holds the run session for the run lane.
	runWorker *runWorker
	// unreadOverlay is the open Unread overlay; unreadPlace where Esc left
	// it; unreadSession numbers openings.
	unreadOverlay *unreadOverlay
	unreadPlace   *unreadPlace
	unreadSession uint64
	// unreadHits are the painted counts a press opens; unreadHover the one
	// under the pointer; unreadCounted whether anything counted this frame.
	unreadHits    []unreadHit
	unreadHover   *tui.Rect
	unreadCounted bool
	// composerUnreadHover is the pointer over the composer's unread chip;
	// composerUnreadHit the chip the last frame painted.
	composerUnreadHover bool
	composerUnreadHit   *composerUnreadHit
	composerActions     composerActionHits
	composerHover       tui.Rect
	rowDetails          rowDetailState
	kept                keptState
	// conversation holds each conversation; selected is the selected read
	// the loop keeps current; sentTexts caches prompt bodies across reads.
	conversation convState
	links        linkState
	selected     selectedState
	sentTexts    sentTexts
	follow       bool
	driver       string // hosted, tmux or herdr
	rightTab     rightTab
	notes        notesState
	notesOverlay *notesController
	// roomChecklist is the room Checklist modal; a retained draft outlives
	// it closing.
	roomChecklist *roomChecklist
	// tabAnchors keep each tab's selection while the other is shown
	// (shell/mod.rs anchors).
	tabAnchors       [2]*OpsTarget
	returnToActivity bool
	// orch is the Activity tab's orchestration view state.
	orch orchState
	// roomCountHits are the squad rows' todo counts the last paint drew.
	roomCountHits           []roomCountHit
	workspaceActions        []workspaceActionHit
	roomChecklistGeneration uint64
	headerHover             headerControl
	searchPreviewTab        *OpsTab
	meters                  map[string]*boardMeter
	history                 liveHistory
	leaderboard             burnPanel
	pulse                   boardPulse
	activityData            activityData
	flow                    liveFlow
	reminders               *reminderBoard
	activityHits            []tabHit
	snapshotHit             tui.Rect
	hideFlowText            bool
	cron                    cronState
	digest                  boardDigest
	labels                  suppliedLabels
	digestWindow            DigestWindow
	// limits are the held provider standings; nil until the first read.
	limits []limitStanding
	// burn and flashes are the tree's motion cues.
	burn    map[string]uint64
	flashes map[string]*rowFlash
	// counters are the tree's easing TOK digits.
	counters homeCounters
	// references is the held identity inventory.
	references boardInventory
	// memberSession is the open Session modal.
	memberSession *memberSession
	handoff       *reloadLauncher
	// usageReport is the last delivered usage report.
	usageReport *heldUsageReport
	// localZone reads chart times; nil is UTC.
	localZone *time.Location
	// versions are the CLI and Ops versions once read.
	versions *boardVersions
	// help is the open `?` panel.
	help        *boardHelp
	lastSetting string
	// coreSettings is the open TMT settings panel; lastCoreSetting and
	// coreDrafts outlive it.
	coreSettings    *coreSettings
	lastCoreSetting string
	coreDrafts      map[string]string
	// settings is the open Settings overlay.
	settings *settingsOverlay
	// work is the Colab owner-list read behind ticket chips and # references.
	work workState
	// themePicker is the open theme preview.
	themePicker *themePicker
	palette     *paletteEditor
	panels      *panelsPicker
	// quotaDetails is the open subscriptions Details modal.
	quotaDetails *quotaDetails
	// idleAlertHover is the squad whose idle-alert cell is under the
	// pointer; idleHoverArea is where this frame painted it.
	idleAlertHover *string
	idleHoverArea  *tui.Rect
	// idleEditor is the open idle-alert editor; rowsEnd is the row after
	// the last tree row this frame painted.
	idleEditor *idleEditor
	// idleGeneration numbers each opened idle-alert editor.
	idleGeneration uint64
	// notice is the held footer notice.
	notice *boardNotice
	// menu is the open action menu; labelStudio the label dialog.
	menu        *boardMenu
	labelStudio *labelStudio
	// moving is the lifted agent.
	moving *boardMoving
	// driverKeys is the held key observation; driverChipArea where its chip
	// painted this frame.
	driverKeys *KeyObservation
	// terminalKeys is the open keys form.
	terminalKeys *terminalKeysForm
	// terminalKeysDraft is a closed form kept for the next open.
	terminalKeysDraft *terminalKeysForm
	// offline is the once-per-run offline-resume ask.
	offline offlineResume
	// restartBatch is the Restart agents dialog while it is open.
	restartBatch *restartBatch
	// newMember is the New member form, shown or kept.
	newMember *newMemberForm
	// keptMembers are other kept New member and Edit forms, set aside.
	keptMembers []*newMemberForm
	// shell is the user's login shell, which a blank plain Command runs.
	shell string
	// form is the staged workspace form, shown or kept.
	form *workspaceDraft
	// recovery is the Workspace snapshots window.
	recovery        *recoveryController
	driverChipArea  *tui.Rect
	webArea         *tui.Rect
	clockChipArea   *tui.Rect
	showPerformance bool
	rowsEnd         uint16
	// Frame-scoped paint records, cleared by renderFrame.
	screen    tui.Rect
	inputBand *tui.Rect
	ink       []tui.Rect
	tinted    bool
	nowMS     uint64
	// clock is when the painted frame's time-dependent text next changes.
	clock frameClock
}

func (a *boardApp) snapshot() *OpsWorkspaceSnapshot {
	if a.view == nil || a.view.home == nil {
		return nil
	}
	return &a.view.home.workspace
}

func (a *boardApp) overviewPanels() Panels {
	if p := a.panels; p != nil && p.draft.kind == overviewPanelKind {
		return p.draft
	}
	if snapshot := a.snapshot(); snapshot != nil {
		policy := snapshot.Preferences.overviewPanels()
		// An explicit Talk focus temporarily reveals the configured-off side.
		if a.focused() == PaneReplies && a.rightTab == RightTalk {
			policy.sideShown = true
		}
		return policy
	}
	return overviewDefaults
}

func (a *boardApp) digestPanels() Panels {
	if p := a.panels; p != nil && p.draft.kind == digestPanelKind {
		return p.draft
	}
	if snapshot := a.snapshot(); snapshot != nil {
		return snapshot.Preferences.digestPanels()
	}
	return digestDefaults
}

func (a *boardApp) collapsedPanes() map[Pane]bool {
	if a.snapshot() == nil {
		return map[Pane]bool{PaneReplies: true}
	}
	collapsed := map[Pane]bool{}
	switch a.tab {
	case TabAgents:
		policy := a.overviewPanels()
		if !policy.Shown(OverviewMonitor) {
			collapsed[PaneRows] = true
		}
		// A draft reveal of the conversation joins with the input owner.
		if !policy.SideShown() {
			collapsed[PaneReplies] = true
		}
	case TabActivity:
		if !a.digestPanels().Shown(DigestList) {
			collapsed[PaneRows] = true
		}
	}
	return collapsed
}

var focusPanes = []Pane{PaneRows, PaneReplies}

func (a *boardApp) focused() Pane {
	if a.focus < len(focusPanes) {
		return focusPanes[a.focus]
	}
	return PaneRows
}

func (a *boardApp) focusedPane() (Pane, bool) {
	if a.focus >= len(focusPanes) || a.collapsedPanes()[focusPanes[a.focus]] {
		return 0, false
	}
	return focusPanes[a.focus], true
}

// rows is the shown tree; the Activity tab's Digest rows join with it.
func (a *boardApp) rows() []OpsTreeRow {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	if a.tab == TabActivity {
		return a.activityRows(snapshot)
	}
	draft := a.moving.draft()
	rows := a.tree.project(&a.workspace, &snapshot.Roster, snapshot.Preferences, a.rosterGen, draft)
	// Unread members lead their siblings where no saved or drafted order
	// owns the group.
	if unread := a.unreadIdentities(); len(unread) > 0 {
		if draft == nil && maps.Equal(unread, a.tree.unread) {
			return a.withSavedRows(a.withTerminalRows(a.tree.prioritized))
		}
		rows = slices.Clone(rows)
		group := func(row OpsTreeRow) (*string, bool) {
			if row.Target.Kind != TargetMember {
				return nil, false
			}
			var room *string
			if row.Target.HasRoom {
				room = &row.Target.Room
			}
			if _, placed := a.workspace.Placements.group(room); placed {
				return nil, false
			}
			if draft != nil && sameOptional(draft.room, room) {
				return nil, false
			}
			return room, true
		}
		for start := 0; start < len(rows); {
			room, ok := group(rows[start])
			end := start + 1
			for ok && end < len(rows) {
				next, sibling := group(rows[end])
				if !sibling || !sameOptional(room, next) {
					break
				}
				end++
			}
			if ok {
				siblings := rows[start:end]
				slices.SortStableFunc(siblings, func(x, y OpsTreeRow) int {
					return boolRank(unread[y.Target.Identity]) - boolRank(unread[x.Target.Identity])
				})
			}
			start = end
		}
		if draft == nil {
			a.tree.unread, a.tree.prioritized = unread, rows
		}
	}
	return a.withSavedRows(a.withTerminalRows(rows))
}

func boolRank(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (a *boardApp) selectionState() SelectionState {
	snapshot := a.snapshot()
	if snapshot == nil {
		return SelectionUnknown
	}
	return a.workspace.selectionState(&snapshot.Roster, a.rows())
}

func (a *boardApp) selectionVisible() bool {
	shown := a.overviewPanels().Shown(OverviewMonitor)
	if a.tab == TabActivity {
		shown = a.digestPanels().Shown(DigestList)
	}
	return shown && a.selectionState() == SelectionVisible
}

func (a *boardApp) squadLead(room string) *OpsTarget {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	for _, squad := range snapshot.Roster.Squads {
		if squad.RoomID != room {
			continue
		}
		if squad.Lead == nil || !containsString(squad.Members, *squad.Lead) {
			return nil
		}
		target := memberTarget(&room, *squad.Lead)
		row := snapshot.Rows[target]
		if !snapshot.Roster.contains(target) || row == nil {
			return nil
		}
		if id, _ := Str(row.Get("id")); id != *squad.Lead {
			return nil
		}
		return &target
	}
	return nil
}

// messageTarget is the conversation the selection talks to.
func (a *boardApp) messageTarget() *OpsTarget {
	selected := a.workspace.Selected
	if selected == nil {
		return nil
	}
	switch {
	case selected.Kind == TargetSquad && a.tab == TabAgents && a.selectionVisible():
		return a.squadLead(selected.Room)
	case selected.Kind == TargetMember && a.selectionVisible():
		target := *selected
		return &target
	}
	return nil
}

// retainedSearchTarget is the read-only pane an empty search keeps: the last
// explicit target, never a hidden or scoped-out room.
func (a *boardApp) retainedSearchTarget() *OpsTarget {
	snapshot := a.snapshot()
	selected := a.workspace.Selected
	if snapshot == nil || selected == nil || a.workspace.Query == "" || a.tab != TabAgents ||
		a.searchPreviewTab == nil || *a.searchPreviewTab != a.tab ||
		a.selectionState() != SelectionHidden || len(a.rows()) > 0 {
		return nil
	}
	if selected.Kind == TargetSquad || selected.Kind == TargetMember && selected.HasRoom {
		if !a.workspace.Visibility.shows(selected.Room, snapshot.Preferences) {
			return nil
		}
	} else if len(a.workspace.Visibility.Scope) > 0 {
		return nil
	}
	return selected
}

// previewMember is the retained pane's recipient.
func (a *boardApp) previewMember() *OpsTarget {
	retained := a.retainedSearchTarget()
	switch {
	case retained == nil:
		return nil
	case retained.Kind == TargetMember:
		target := *retained
		return &target
	case retained.Kind == TargetSquad:
		return a.squadLead(retained.Room)
	}
	return nil
}

func (a *boardApp) selectedMember() *OpsTarget {
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetMember && a.selectionVisible() {
		return selected
	}
	return nil
}

func (a *boardApp) selectedRow() *Object {
	snapshot := a.snapshot()
	if snapshot == nil || !a.selectionVisible() || a.workspace.Selected == nil {
		return nil
	}
	return snapshot.Rows[*a.workspace.Selected]
}

func (a *boardApp) selectedHost() string {
	var row *Object
	if target := a.messageTarget(); target != nil && a.snapshot() != nil {
		row = a.snapshot().Rows[*target]
	}
	if row == nil {
		row = a.selectedRow()
	}
	if row == nil {
		return ""
	}
	host, _ := Str(Path(row, "pane", "location", "host"))
	return host
}

func (a *boardApp) stripEnabled() bool {
	return !a.loading && !a.modalOpen() && a.input == nil && !a.searching
}

func (a *boardApp) rowScope() OpsKeyScope {
	if a.workspace.Selected != nil {
		switch a.workspace.Selected.Kind {
		case TargetSquad:
			return ScopeSquad
		case TargetMember:
			return ScopeMember
		case TargetTerminal:
			return ScopeTerminal
		}
	}
	return ScopePool
}

func (a *boardApp) scope() OpsKeyScope {
	// The read-only views have shell shortcuts and no orchestration row.
	if a.activityViewOpen() {
		return ScopePool
	}
	if a.tab == TabActivity {
		return ScopeOrchestration
	}
	if a.snapshot() == nil {
		if a.focused() == PaneReplies {
			return ScopeReader
		}
		return ScopeMember
	}
	if pane, ok := a.focusedPane(); ok && pane == PaneReplies {
		return ScopeReader
	}
	return a.rowScope()
}

// contextKeys is the section, host or global table for a scope.
func (a *boardApp) contextKeys(target *OpsTarget, scope OpsKeyScope, host string) WorkspaceKeys {
	snapshot := a.snapshot()
	if snapshot == nil {
		return WorkspaceKeys{Bindings: defaultBindings(scope)}
	}
	if target != nil {
		if keys, ok := snapshot.Sections[*target][scope]; ok {
			return keys
		}
	}
	if keys, ok := snapshot.Hosts[host][scope]; ok && host != "" {
		return keys
	}
	return snapshot.Keys[scope]
}

func (a *boardApp) bindingSources(scope OpsKeyScope) map[string]string {
	if a.snapshot() == nil {
		return nil
	}
	return a.contextKeys(a.workspace.Selected, scope, a.selectedHost()).Sources
}

func mustParseAction(line string) *Action {
	action, problem := ParseAction(line)
	if problem != "" {
		panic(problem)
	}
	return action
}

var (
	agentActions     = Bindings{"b": presetAction("cycle-activity-window")}
	recipientActions = Bindings{"b": agentActions["b"], "enter": presetAction("talk"), hostActionKey: presetAction("jump")}
	activityActions  = Bindings{"o": presetAction("digest"), "u": presetAction("savings-unit")}
)

func factoryActions(tab OpsTab, target bool) Bindings {
	if tab == TabActivity {
		return activityActions
	}
	if target {
		return recipientActions
	}
	return agentActions
}

func (a *boardApp) factoryActions() Bindings {
	return factoryActions(a.tab, a.tab == TabAgents && a.messageTarget() != nil)
}

func sameAction(a, b *Action) bool {
	return a != nil && b != nil && a.Text == b.Text
}

func (a *boardApp) effectiveBindings() Bindings {
	scope := a.scope()
	input := a.contextKeys(a.workspace.Selected, scope, a.selectedHost())
	target := input.Sources != nil && a.tab == TabAgents && a.messageTarget() != nil
	return a.keyTable.resolve(input, a.tab, scope, target)
}

func uiIs(action *Action, names ...string) bool {
	if action.UI == nil {
		return false
	}
	for _, name := range names {
		if action.UI.action == name {
			return true
		}
	}
	return false
}

// bindings are the frame's active workspace keys.
func (a *boardApp) bindings() Bindings {
	if a.paintKeys != nil {
		return a.paintKeys
	}
	keys := maps.Clone(a.effectiveBindings())
	drop := func(names ...string) {
		for event, action := range keys {
			if uiIs(action, names...) {
				delete(keys, event)
			}
		}
	}
	if a.tab != TabAgents {
		drop("IdleAlert", "MemberLabel", "NewMember", "Rename", "SwitchTool", "DiscoverAgents", "RenameMember", "RemoveMember", "DeleteSquad")
	}
	if a.loading {
		drop("RemoveMember")
	}
	if a.tab != TabActivity {
		drop("DigestDetails")
	}
	if selected := a.selectedMember(); a.scope() != ScopeMember || selected != nil && a.conflictOf(selected.Identity) != nil {
		drop("SwitchTool")
	}
	if !(a.snapshot() != nil && a.focused() == PaneRows) {
		drop("UsageControls")
	}
	if a.selectedMember() == nil {
		drop("RenameMember", "RemoveMember", "SwitchTool")
	}
	var squad *string
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetSquad && a.selectionVisible() {
		squad = &selected.Room
	}
	snapshot := a.snapshot()
	hidden := func(want bool) bool {
		return a.tab == TabAgents && squad != nil && snapshot != nil && snapshot.Preferences.Hidden[*squad] == want
	}
	for event, action := range keys {
		keep := true
		switch {
		case uiIs(action, "HideSquad"):
			keep = hidden(false)
		case uiIs(action, "ShowSquad"):
			keep = hidden(true)
		case uiIs(action, "RevealHidden"):
			keep = len(a.workspace.Visibility.Scope) == 0 && snapshot != nil && snapshot.HiddenCount > 0
		case uiIs(action, "MemberBack"):
			keep = a.isFramed() || a.rowScope() == ScopeTerminal
		case uiIs(action, "ClearScope"):
			keep = len(a.workspace.Visibility.Scope) > 0
		}
		if !keep {
			delete(keys, event)
		}
	}
	return keys
}

var memberUIActions = []string{"RemoveMember", "RemoveMembership", "MoveMembership", "OrderMember", "RenameMember", "MonitorDetails", "MemberSession", "SwitchTool", "MemberNotes", "MarkRead", "MemberBack"}

func actsOnMember(action *Action) bool {
	if action.UI != nil {
		return uiIs(action, memberUIActions...)
	}
	switch action.Verb {
	case "jump", "swap", "open", "copy", "run", "menu", "tab", "talk", "reply", "annotate", "update-status", "digest":
		return true
	}
	return false
}

// rowAllows is whether the selection admits an action (view/footer.rs
// row_allows).
func (a *boardApp) rowAllows(action *Action) bool {
	if a.snapshot() != nil && actsOnMember(action) && a.messageTarget() == nil {
		return false
	}
	if uiIs(action, "MemberBack") {
		return a.isFramed()
	}
	if action.Verb == "view-reply" {
		reply := a.rowReply()
		return reply != nil && reply.key != nil
	}
	if action.Verb == "annotate" || action.Verb == "update-status" {
		target := a.messageTarget()
		if target == nil {
			return false
		}
		literal, _ := firstLiteral(action)
		_, ok := a.rowRecipient(*target, action.Verb, literal == "member")
		return ok
	}
	lead := false
	if len(action.Args) > 0 {
		literal, ok := action.Args[0].Literal()
		lead = ok && literal == "lead"
	}
	switch action.Verb {
	case "jump", "swap", "home-message", "talk", "annotate", "update-status", "reply", "open", "copy", "run":
		if action.Verb == "jump" && lead {
			return true
		}
	default:
		return true
	}
	var row *Object
	if actsOnMember(action) {
		if target := a.messageTarget(); target != nil && a.snapshot() != nil {
			row = a.snapshot().Rows[*target]
		}
	}
	if row == nil {
		row = a.selectedRow()
	}
	if row != nil && (action.Verb == "open" || action.Verb == "copy") {
		_, problem := a.rowDestination(action, row)
		return problem == ""
	}
	return row != nil
}

// configuredKey prefers an authored key, then the preferred one, then the
// first bound key in order.
func (a *boardApp) configuredKey(keys Bindings, sources map[string]string, matches func(*Action) bool, preferred string) string {
	admitted := func(action *Action) bool { return action != nil && matches(action) && a.rowAllows(action) }
	for _, event := range sortedEvents(keys) {
		if source, ok := sources[event]; ok && source != "workspace default" && admitted(keys[event]) {
			return event
		}
	}
	if admitted(keys[preferred]) {
		return preferred
	}
	for _, event := range sortedEvents(keys) {
		if admitted(keys[event]) {
			return event
		}
	}
	return ""
}

func (a *boardApp) effectiveKey(keys Bindings, matches func(*Action) bool, preferred string) string {
	return a.configuredKey(keys, a.bindingSources(a.scope()), matches, preferred)
}

func isUI(name string) func(*Action) bool {
	return func(action *Action) bool { return uiIs(action, name) }
}

// keyLabel is how a hint shows an event.
func keyLabel(event string) string {
	switch event {
	case "enter":
		return "⏎"
	case "esc":
		return "Esc"
	case "backspace":
		return "⌫"
	case "left":
		return "←"
	case "right":
		return "→"
	case "tab":
		return "Tab"
	case "pageup":
		return "PgUp"
	case "pagedown":
		return "PgDn"
	}
	if label, ok := map[string]string{"ctrl-l": "^L", "ctrl-k": "^K", "ctrl-g": "^G", "ctrl-r": "^R"}[event]; ok {
		return label
	}
	return event
}

// uiKey is keycap::key: the label of the key bound to a UI action, read
// from the row scope while the Reader holds focus.
func (a *boardApp) uiKey(name, preferred string) string {
	key := a.effectiveKey(a.bindings(), isUI(name), preferred)
	if key == "" && (name == "PaneTalk" || name == "PaneMeasure") && a.scope() == ScopeReader {
		scope := a.rowScope()
		keys := a.contextKeys(a.workspace.Selected, scope, a.selectedHost())
		key = a.configuredKey(keys.Bindings, a.bindingSources(scope), isUI(name), preferred)
	}
	if key == "" {
		return ""
	}
	return keyLabel(key)
}

func (a *boardApp) role(role clistyle.Role) tui.Style { return a.look.role(role) }

// tabHit is one painted tab of the strip.
type tabHit struct {
	area tui.Rect
	tab  int
}

type hitKind int

const (
	hitRow hitKind = iota
	hitQuota
	hitAllRoomTimers
)

// boardHit is app.rs Hit: one painted line a press reaches.
type boardHit struct {
	area   tui.Rect
	kind   hitKind
	row    int
	target OpsTarget
}

func (a *boardApp) addHit(area tui.Rect, kind hitKind, row int) {
	a.hits = append(a.hits, boardHit{area: tui.NewRect(area.X, area.Y, area.Width, 1), kind: kind, row: row})
}
