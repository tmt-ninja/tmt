package ops

import (
	"os"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The interactive board ops/run drives (board/mod.rs run and session):
// the loop there owns the terminal, input, timers and workers; this side
// paints, takes events and names the work. Nothing here starts a goroutine.

// BoardSession is one open `tmt ops ui`.
type BoardSession struct {
	registration *boardRegistration
	app          *boardApp
	// refresh is how often the shown view is read again; nil never.
	refresh *time.Duration
	// reading: a reload is out; another is not asked for until it lands.
	reading bool
	opening opening
	// view is the layer's view hint and writer; nil without a cache directory.
	view *viewSession
	// layer is the admitted view layer a reload carries; restart is the
	// state of a reload that ended the session, nil otherwise.
	layer      string
	restarting bool
	// holdInput stops reading the terminal; false when something was typed.
	holdInput func() bool
	// terminalSettings are the terminal's modes from before the board.
	terminalSettings string
	// exec replaces the process (execLauncher; a fake in tests).
	exec func(*reloadLauncher) error
	// config is the configuration the session opened with; the board's
	// clock worker serves with it.
	config *Config
	// limits samples provider limits with each read; only the read lane
	// touches it, one read at a time.
	limits *limitSampler
}

// The host for focus can differ from the hosts with configurable keys.
// A nested tmux or Herdr keeps its existing controls. Core verifies the
// caller and the target again on every focus.
func boardDriver() string {
	driver := CurrentKeyDriver()
	if driver == KeyHosted {
		block, _ := invoke.LookupEnv("REX_BLOCK")
		server, _ := invoke.LookupEnv("REX_SERVER")
		pane, _ := invoke.LookupEnv("TMT_PTY_PANE")
		if block != "" && server != "" && pane == "" {
			return "rex"
		}
	}
	return driver.Table()
}

// envDepth is Depth::from_env for the board's own terminal.
func envDepth() clistyle.Depth {
	if value, ok := invoke.LookupEnv("NO_COLOR"); ok && value != "" {
		return clistyle.NoColor
	}
	if value, _ := invoke.LookupEnv("COLORTERM"); value == "truecolor" || value == "24bit" {
		return clistyle.TrueColor
	}
	return clistyle.ANSI16
}

// BoardOptions are `tmt ops ui`'s options.
type BoardOptions struct {
	// Squads scope the session to these squads by name.
	Squads []string
	// Layer is the view layer (default view.json); Tab an explicit startup tab.
	Layer, Tab string
	ResetView  bool
	// Popup closes the board after a successful jump.
	Popup bool
	// Launcher is the argv that started this board, which a reload runs again.
	Launcher []string
}

// resolveLaunch is Squad::resolve_launch: a squad by name through its room.
func resolveLaunch(core *Core, name string) (*Squad, *SquadError) {
	if !validSquadName(name) {
		return nil, squadNameInvalid(name)
	}
	squad := Squad{Name: name}
	shown, err := core.API("rooms.roster", Obj("room", roomName(name), "metadataPrefix", squad.Prefix()))
	if err != nil && err.Code == "ROOM_AMBIGUOUS" {
		return nil, squadTwice(core, name)
	}
	return namedRoom(name, shown, err)
}

// launchScope resolves --squad names once, in order, without repeats.
func launchScope(core *Core, names []string) ([]string, *SquadError) {
	squads, err := launchSquads(core, names)
	if err != nil {
		return nil, err
	}
	var scope []string
	for _, squad := range squads {
		scope = append(scope, squad.RoomID)
	}
	return scope, nil
}

// launchSquads are the --squad names' squads, in order, without repeats.
func launchSquads(core *Core, names []string) ([]Squad, *SquadError) {
	var scope []Squad
	seen := map[string]bool{}
	for _, name := range names {
		squad, err := resolveLaunch(core, name)
		if err != nil {
			if err.Code == "SQUAD_NOT_FOUND" {
				if valid, listErr := ListSquads(core); listErr == nil {
					var names []string
					for _, each := range valid {
						names = append(names, each.Name)
					}
					sort.Strings(names)
					known := "(none)"
					if len(names) > 0 {
						known = strings.Join(names, ", ")
					}
					return nil, newError(err.Code, err.Message+" Valid squads: "+known+".")
				}
			}
			return nil, err
		}
		if !seen[squad.RoomID] {
			seen[squad.RoomID] = true
			scope = append(scope, *squad)
		}
	}
	return scope, nil
}

// BoardLaunch holds the admitted scope. Configuration and worker reads
// start only after the terminal has displayed the opening frame.
type BoardLaunch struct {
	options BoardOptions
	scope   []string
	resume  *boardResume
	now     uint64
}

func AdmitBoard(core *Core, options BoardOptions) (*BoardLaunch, *SquadError) {
	// The state a reload left for this pid, consumed whether or not it is used.
	now := nowMS()
	var resume *boardResume
	if directory := reloadDirectory(); directory != "" {
		resume = takeResume(directory, os.Getpid(), now)
	}
	var scope []string
	if resume != nil {
		// An exec continues the admitted layer and scope, never the original
		// reset, and a renamed launch name cannot stop it.
		options.Layer, options.ResetView, options.Tab = resume.layer, false, ""
	} else {
		var err *SquadError
		if scope, err = launchScope(core, options.Squads); err != nil {
			return nil, err
		}
	}
	return &BoardLaunch{options, scope, resume, now}, nil
}

func (l *BoardLaunch) Opening(width, height uint16) *tui.Buffer {
	buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, height))
	var tab *OpsTab
	if l.resume != nil {
		tab = &l.resume.shell
	} else {
		switch l.options.Tab {
		case "agents", "overview", "1":
			tab = ptr(TabAgents)
		case "activity", "2":
			tab = ptr(TabActivity)
		}
	}
	paintOpening(buffer, Look{Theme: clistyle.Theme{Base: clistyle.ThemeTerminal}, Depth: envDepth()}, tab)
	return buffer
}

func (l *BoardLaunch) Configure(core *Core, startProgram func([]string) error) (*BoardSession, *SquadError) {
	options, scope, resume, now := l.options, l.scope, l.resume, l.now
	config, err := LoadConfig(core)
	if err != nil {
		return nil, err
	}
	if err := MigrateMe(core, config); err != nil {
		return nil, err
	}
	theme, _, err := config.Theme("")
	if err != nil {
		return nil, err
	}
	clipboard, err := config.configProgram("clipboard")
	if err != nil {
		return nil, err
	}
	opener, err := config.configProgram("opener")
	if err != nil {
		return nil, err
	}
	refresh, _, err := config.RefreshSetting("")
	if err != nil {
		return nil, err
	}
	app := &boardApp{
		tab:          TabAgents,
		workspace:    OpsWorkspace{Expanded: map[string]bool{}, Visibility: OpsVisibility{Scope: scope}},
		look:         Look{Theme: theme, Depth: envDepth()},
		chart:        newUsageChart(),
		scrolls:      scrollOffsets{},
		follow:       true,
		driver:       boardDriver(),
		clipboard:    clipboard,
		opener:       opener,
		startProgram: startProgram,
		popup:        options.Popup,
		shell:        invoke.LoginShell(),
		nowMS:        nowMS(),
		localZone:    time.Local,
	}
	app.look = studioLook(app.look)
	// A real session lists built-in members' terminals and reads the
	// selected conversation on its own.
	app.terminals.automatic = true
	app.selected.managed = true
	preference, startupNotice := config.StartupTab()
	tab := options.Tab
	if tab == "" && preference != "last" && resume == nil {
		tab = preference
	}
	switch tab {
	case "agents", "overview", "1":
		app.tab = TabAgents
	case "activity", "2":
		app.tab = TabActivity
	}
	placementNotice := ""
	if root, err := stateRoot(core); err != nil {
		placementNotice = "Member placement unavailable: " + err.Message
	} else if placements, problem := readPlacements(root); problem != "" {
		placementNotice = "Member placement unavailable: " + problem
	} else {
		app.workspace.Placements = placements
	}
	for _, notice := range []string{config.obsoleteWorkNotice(), config.obsoleteBoardNotice(), startupNotice, placementNotice} {
		if notice != "" {
			app.notice = &boardNotice{text: notice}
			break
		}
	}
	board := &BoardSession{app: app, refresh: refresh, layer: options.Layer, exec: execLauncher, limits: newLimitSampler(cacheDirectory("limits")), config: config}
	if board.layer == "" {
		board.layer = "default"
	}
	if board.layer != "default" {
		app.viewLayer = &board.layer
	}
	app.reload = startReloadWatch(options.Launcher, now)
	app.notes.enable()
	app.orch = newOrchState(uint64(time.Now().UnixMilli()))
	if resume != nil {
		app.workspace.Visibility = resume.visibility
		app.pendingResume = resume
		if app.pendingTyping = resume.typing; app.pendingTyping != nil {
			app.pendingTyping.since = time.Now()
		}
		if app.notice == nil {
			app.notice = &boardNotice{text: reloadedNotice()}
		}
	}
	if directory := cacheDirectory("board"); directory != "" {
		board.view = openViewSession(viewLayerPath(directory, options.Layer), tab != "", options.ResetView)
		if resume != nil {
			board.view.hint = nil
		}

	}
	return board, nil
}

// Draw paints the whole frame at width × height. Like Animate, the output
// remains valid through the next frame for the terminal diff.
func (b *BoardSession) Draw(width, height uint16) *tui.Buffer {
	return b.draw(width, height, false)
}

// DrawHover repaints existing data without advancing reads, jumps or runs.
func (b *BoardSession) DrawHover(width, height uint16) *tui.Buffer {
	return b.draw(width, height, true)
}

func (b *BoardSession) draw(width, height uint16, hover bool) *tui.Buffer {
	buffer := b.app.pulse.beginPaint(tui.NewRect(0, 0, width, height))
	b.app.nowMS = nowMS()
	if b.app.view == nil {
		b.drawOpening(buffer, time.Now())
		return b.app.pulse.publish(buffer)
	}
	if !hover && b.app.standalone.tick(time.Now()) {
		b.app.syncTalkRunCard()
	}
	b.app.renderFrame(buffer)
	b.app.lateDrawn(time.Now())
	if !hover {
		b.app.unreadDrawn()
		b.app.advanceKeptJump()
	}
	return b.capturePulse(buffer)
}

// Cursor is the text cursor of the last paint: the board's own field first,
// else the program's while a terminal takes the typing.
func (b *BoardSession) Cursor() *Caret {
	a := b.app
	if a.inputCaret != nil {
		return &Caret{Position: *a.inputCaret, Shown: true}
	}
	at := a.terminal.caret
	if at == nil || !a.isFramed() && (!a.typingSelectedTerminal() || a.modalOpen()) {
		return nil
	}
	if _, open := a.frameDialog(); open || a.isFramed() && a.terminal.menu != nil {
		return nil
	}
	return &Caret{Position: tui.Position{X: at.x, Y: at.y}, Shown: at.shown}
}

// Caret is where the outer terminal's real cursor stands. An input method
// draws its uncommitted text there, so it follows a program that hides its
// cursor too (#5590).
type Caret struct {
	tui.Position
	Shown bool
}

// SetKeyboardEnhanced updates the composer's newline hint.
func (b *BoardSession) SetKeyboardEnhanced(on bool) { b.app.keyboardEnhanced = on }

// TakesText says plain text typed now edits a draft or the search field,
// with no terminal, modal or framed pane taking it (board/mod.rs
// apply_ready_events batchable), so a run of it may share one frame.
func (b *BoardSession) TakesText() bool {
	a := b.app
	return (a.input != nil || a.searching) && !a.isFramed() && !a.typingSelectedTerminal() &&
		!a.providerAnswer.ownsTyping() && !a.modalOpen()
}

// Input takes one terminal event. Moving before the view hint applied
// drops the hint (view_state.rs Session::input).
func (b *BoardSession) Input(event tui.Event) {
	if b.openingInput(event) || b.app.keepCarried(event) {
		return
	}
	if event.Kind == tui.EventFocusLost || event.Kind == tui.EventFocusGained {
		b.app.unread.unfocused = event.Kind == tui.EventFocusLost
		b.app.flow.lamp = tui.Rect{}
	}
	if event.Kind == tui.EventMouse && event.Mouse.Kind == tui.MouseMoved {
		b.app.mouse(event.Mouse)
		return
	}
	if r := b.registration; r != nil && (event.Kind == tui.EventKey || event.Kind == tui.EventPaste || event.Kind == tui.EventFocusGained || event.Kind == tui.EventMouse && event.Mouse.Kind == tui.MouseDown) && time.Since(r.used) >= time.Second {
		r.touch()
	}
	if b.view != nil && b.view.hint != nil {
		a := b.app
		selected, tab, pool, query := a.workspace.Selected, a.tab, a.workspace.PoolExpanded, a.workspace.Query
		expanded := map[string]bool{}
		for id, open := range a.workspace.Expanded {
			expanded[id] = open
		}
		defer func() {
			sameSelected := (selected == nil) == (a.workspace.Selected == nil) && (selected == nil || *selected == *a.workspace.Selected)
			if !sameSelected || a.tab != tab || a.workspace.PoolExpanded != pool || a.workspace.Query != query || !reflect.DeepEqual(expanded, a.workspace.Expanded) {
				b.view.navigated()
			}
		}()
	}
	switch event.Kind {
	case tui.EventKey:
		b.app.typedKey(event.Key)
	case tui.EventMouse:
		if event.Mouse.Kind == tui.MouseDown {
			b.app.typed = typedRun{}
		}
		b.app.mouse(event.Mouse)
	case tui.EventPaste:
		if !b.app.typedPaste() {
			b.app.paste(event.Paste)
		}
	}
}

// Quit: the person asked to leave.
// ClockConfig is the configuration the board's clock worker serves with.
func (b *BoardSession) ClockConfig() *Config { return b.config }

func (b *BoardSession) Quit() bool { return b.app.quit }

// Fresh reports a loaded view: the board finished its first load.
func (b *BoardSession) Fresh() bool { return b.app.view != nil && !b.app.loading }

// RunsClock: this board may run Core's clock itself.
func (b *BoardSession) RunsClock() bool { return b.app.cron.runsClock() }

func (b *BoardSession) StartJobs() []LaneJob { return b.app.StartJobs() }
func (b *BoardSession) TakeJobs() []LaneJob  { return b.app.TakeJobs() }

// RunJobs are the Run command's session jobs, for their own lane: a run
// holds its session for minutes and must not wait behind other work.
func (b *BoardSession) RunJobs() []LaneJob { return b.app.runJobs() }

// ReadJobs are the read-lane jobs the last frame asks for: the selected
// conversation's read when it changed, and the originator results and
// answers read after a view arrived (refresh.rs HomeLeads).
func (b *BoardSession) ReadJobs() []LaneJob {
	var jobs []LaneJob
	// The read lane is serial. Give the visible Activity table and matrix
	// their data before background history, leads and saved terminals.
	activity := b.app.tab == TabActivity && !b.app.flow.open && !b.app.activityViewOpen()
	if job, ok := b.app.activityReadJob(time.Now()); ok {
		jobs = append(jobs, job)
	}
	if activity {
		now := time.Now()
		jobs = append(jobs, b.app.digestReadJobs()...)
		if job, ok := b.app.orchReadJob(now); ok {
			jobs = append(jobs, job)
		}
	}
	if job, ok := b.app.memberStreamJob(); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.saidJob(time.Now()); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.workingReadJob(time.Now()); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.glanceJob(time.Now()); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.flowJob(time.Now()); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.flowEchoJob(time.Now()); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.selectedJob(); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.leadsJob(); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.unreadOverlayJob(); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.savedListJob(); ok {
		jobs = append(jobs, job)
	} else if job, ok := b.app.savedPreviewJob(); ok {
		jobs = append(jobs, job)
	}
	if job, ok := b.app.notesReadJob(time.Now()); ok {
		jobs = append(jobs, job)
	}
	jobs = append(jobs, b.app.cronReadJobs()...)
	if job, ok := b.app.liveHistoryJob(); ok {
		jobs = append(jobs, job)
	}
	if !activity {
		jobs = append(jobs, b.app.digestReadJobs()...)
	} else if job, ok := b.app.settlementJob(time.Now()); ok {
		jobs = append(jobs, job)
	}
	return jobs
}

// Apply takes a lane's finished event; it reports whether anything visible
// changed, so an unchanged read paints nothing.
func (b *BoardSession) Apply(event BoardEvent) bool {
	b.app.applyBehindKeys(event)
	repaint := b.app.terminal.repaint
	b.app.terminal.repaint = false
	return !event.unchanged || repaint
}

func (b *BoardSession) Refresh() *time.Duration {
	if b.refresh == nil && b.app.view == nil {
		// Without a first view there is nothing that a person could refresh.
		return ptr(defaultRefresh)
	}
	if b.refresh != nil && b.app.framesHeldMember() {
		return ptr(min(*b.refresh, heldRefresh))
	}
	return b.refresh
}

// Reload is the next read of the shown view for the read lane; false
// while one is out.
func (b *BoardSession) Reload() (LaneJob, bool) {
	if b.reading {
		return LaneJob{}, false
	}
	b.reading = true
	// A settings write may finish while this snapshot is still loading.
	var prior *ActivityWindow
	if s := b.app.snapshot(); s != nil {
		prior = ptr(s.Preferences.LiveWindow)
	}
	return LaneJob{work: func(core *Core) func(a *boardApp) {
		view, err := loadBoardView(core, b.limits)
		return func(a *boardApp) {
			b.reading = false
			defer func() {
				if s := a.memberSession; s != nil {
					a.sessionCurrent(s)
				}
			}()
			if err != nil {
				a.err = &err.Message
				return
			}
			a.applyProviderForms(view)
			a.cronViewed(view)
			a.digestViewed(view)
			if s := a.snapshot(); s != nil && prior != nil && s.Preferences.LiveWindow != *prior {
				view.home.workspace.Preferences.LiveWindow = s.Preferences.LiveWindow
			}
			priorRoster := a.rosterGen
			if prior := a.snapshot(); a.rosterGen == 0 || prior == nil || !reflect.DeepEqual(prior.Roster, view.home.workspace.Roster) {
				a.rosterGen++
			}
			a.err, a.view = nil, view
			a.keepNewerQuestions()
			// A failed team lookup cannot fetch Digest rules until the
			// workspace has published a roster with that team.
			if p := a.reminders; p != nil && p.team.room == "" && priorRoster != a.rosterGen {
				a.loadReminders("", 0)
			}
			a.syncChartRange()
			// A sample that read nothing keeps the held standings.
			if view.limits != nil {
				a.limits = view.limits
			}
			b.refresh = view.refresh
			a.sampleMeters(nowMS())
			a.observeCursor(view.cursor)
			// The Activity read is asked again when Core's cursor moved.
			a.orch.cursor = view.cursor
			a.reconcileNotesScope()
			a.snapshotApplied()
			// Each view brings the saved terminal list read again.
			a.saved.refreshDue = true
			a.leadsDue = true
			if view.meID != nil && view.home != nil {
				a.unread.writer.legacy(*view.meID, view.home.workspace.ReadMarkers)
			}
			a.installInventory(view.references)
			a.keepSelection(&view.home.workspace.Roster)
			a.saveLanding()
			a.dropGoneEdits()
			a.followEdit()
			a.reopenEdit()
			if a.workspace.Selected == nil {
				rows := a.rows()
				// The editor can commit before the first roster arrives.
				// A parent displayed for context isn't itself a match.
				if a.tab == TabAgents && a.workspace.Query != "" {
					a.selectSearchMatch(rows)
				} else if len(rows) > 0 {
					a.workspace.Selected = &rows[0].Target
				}
			}
		}
	}}, true
}

// loadBoardView is refresh.rs load for the home view, with the limits
// sample from the same listing.
func loadBoardView(core *Core, limits *limitSampler) (*boardView, *SquadError) {
	began := time.Now()
	cursor := changeCursor(core)
	squads, err := ListSquads(core)
	if err != nil {
		return nil, err
	}
	api := core.BoardAPI()
	config, err := LoadBoardConfig(api)
	if err != nil {
		return nil, err
	}
	refresh, _, err := config.RefreshSetting("")
	if err != nil {
		return nil, err
	}
	listed, listedErr := api.API("board.members", Obj())
	me, _, err := ResolveYou(core)
	if err != nil {
		return nil, err
	}
	home, rates, err := loadHome(core, config, squads, me, listed, listedErr)
	if err != nil {
		return nil, err
	}
	view := &boardView{began: began, cursor: cursor, home: home, homeRate: rates, refresh: refresh}
	if limits != nil {
		view.limits = limits.sample(core, listed, nowMS(), time.Now())
	}
	if home != nil {
		home.workspace.Forms, home.workspace.FormsRead = readProviderForms(core)
	}
	if listedErr != nil {
		message := listedErr.Message
		view.references = &boardInventory{agents: map[string]inventoryAgent{}, err: &message}
	} else if object, ok := listed.(*Object); ok {
		inventory := inventoryFromListed(object)
		view.references = &inventory
	}
	if me != nil {
		view.me, view.meID = &me.Name, &me.ID
	}
	return view, nil
}

// ViewJob restores a pending view hint once a complete view exists and
// names the quiet write of the current view, at most every 2s.
func (b *BoardSession) ViewJob(now time.Time) (LaneJob, bool) {
	b.app.restorePending()
	b.restoreTyping(now)
	if b.view == nil {
		return LaneJob{}, false
	}
	return b.view.tick(b.app, now)
}

// WantsReload: the person asked for a refresh since the last call.
func (b *BoardSession) WantsReload() bool {
	wanted := b.app.refreshWanted
	b.app.refreshWanted = false
	return wanted
}

// ReloadDue polls for a replaced launcher or a reload request and, once
// one is pending, nothing holds it back and no input came for a second
// (or the person asked for it now),
// keeps the state to carry and reports that the session should end.
func (b *BoardSession) ReloadDue(now, lastInput time.Time) bool {
	a := b.app
	a.reload.poll(now)
	if !a.reload.pending() {
		return false
	}
	a.reload.judge(now)
	if a.reloadBlocked() {
		// Something opened after the answer: a new draft asks again.
		if held := a.held(); held.terminal || held.open {
			a.reload.now = false
		}
		return false
	}
	// Another upgrade may be replacing the launcher after a long wait.
	if !a.reload.now && now.Sub(lastInput) < a.reload.idle || !reloadRunnable(a.reload.launcher.program) {
		return false
	}
	var ratios map[string]uint16
	var order []string
	if b.view != nil {
		ratios, order = b.view.ratios, b.view.ratioOrder
	}
	resume := a.resume(ratios, order, b.layer)
	if resume == nil {
		return false
	}
	resume.terminalSettings = b.terminalSettings
	if b.holdInput != nil && !b.holdInput() {
		return false
	}
	// Agreed drafts may go; others hold the reload when they cannot be carried.
	if !a.reload.carry(resume, nowMS()) && !a.reload.now {
		a.reload.uncarried = true
		return false
	}
	b.restarting = true
	return true
}

// Restart replaces the restored board process with a reviewed member
// command or the board launcher when reloading.
func (b *BoardSession) Restart() *SquadError {
	if command := b.app.handoff; command != nil {
		if err := b.exec(command); err != nil {
			return unavailable(err.Error())
		}
		return nil
	}
	if !b.restarting {
		return nil
	}
	return b.app.reload.restart(b.exec)
}

// HoldInput sets how a due reload stops reading the terminal.
func (b *BoardSession) HoldInput(hold func() bool) { b.holdInput = hold }

func (b *BoardSession) SetTerminalSettings(settings string) { b.terminalSettings = settings }

// TerminalSettings are the ones that a reload carried, or "".
func (l *BoardLaunch) TerminalSettings() string {
	if l.resume == nil {
		return ""
	}
	return l.resume.terminalSettings
}

// Restarting: a due reload ended the session, with the board's state written.
func (b *BoardSession) Restarting() bool { return b.restarting }

// RestartsOlder: the next board does not know the carried terminal modes.
func (b *BoardSession) RestartsOlder() bool { return b.restarting && b.app.reload.older }

// Close writes the latest view once, after the lanes joined.
func (b *BoardSession) Close() {
	if b.registration != nil {
		_ = removeIfPresent(b.registration.path)
		b.registration = nil
	}
	if b.view != nil {
		b.view.flush(b.app)
	}
}

// FinishUnread writes, after the lanes joined, the read marks that Core has
// not taken, or keeps them for the next board; what it returns was lost.
func (b *BoardSession) FinishUnread(core *Core) string { return b.app.finishUnread(core) }

// changeCursor is Core's change cursor (changes.rs cursors); nil when
// Core cannot say.
func changeCursor(core *Core) *uint64 {
	document, err := core.API("changes.cursor", Obj())
	if err != nil {
		return nil
	}
	if cursor, ok := U64(Path(document, "cursor")); ok {
		return &cursor
	}
	return nil
}

// OverlayOpen tells the terminal loop when a dialog has returned control.
func (b *BoardSession) OverlayOpen() bool { return b.app.modalOpen() || b.app.standalone.shown }
