package ops

import (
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
	app *boardApp
	// refresh is how often the shown view is read again; nil never.
	refresh *time.Duration
	// reading: a reload is out; another is not asked for until it lands.
	reading bool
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

// OpenBoard reads the configuration the board opens with. The first view
// arrives from Reload.
func OpenBoard(core *Core) (*BoardSession, *SquadError) {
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
	refresh, _, err := config.RefreshSetting("")
	if err != nil {
		return nil, err
	}
	app := &boardApp{
		tab:       TabAgents,
		workspace: OpsWorkspace{Expanded: map[string]bool{}},
		look:      Look{Theme: theme, Depth: envDepth()},
		chart:     newUsageChart(),
		scrolls:   scrollOffsets{},
		follow:    true,
		driver:    CurrentKeyDriver().Table(),
		clipboard: clipboard,
		nowMS:     nowMS(),
	}
	// A real session lists built-in members' terminals on its own.
	app.terminals.automatic = true
	return &BoardSession{app: app, refresh: refresh}, nil
}

// Draw paints the whole frame at width × height.
func (b *BoardSession) Draw(width, height uint16) *tui.Buffer {
	buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, height))
	b.app.nowMS = nowMS()
	if b.app.view == nil {
		tab := b.app.tab
		paintOpening(buffer, b.app.look, &tab)
		return buffer
	}
	b.app.renderFrame(buffer)
	return buffer
}

// Input takes one terminal event.
func (b *BoardSession) Input(event tui.Event) {
	switch event.Kind {
	case tui.EventKey:
		b.app.key(event.Key)
	case tui.EventMouse:
		b.app.mouse(event.Mouse)
	case tui.EventPaste:
		b.app.paste(event.Paste)
	}
}

// Quit: the person asked to leave.
func (b *BoardSession) Quit() bool { return b.app.quit }

func (b *BoardSession) StartJobs() []LaneJob    { return b.app.StartJobs() }
func (b *BoardSession) TakeJobs() []LaneJob     { return b.app.TakeJobs() }
func (b *BoardSession) Apply(event BoardEvent)  { b.app.Apply(event) }
func (b *BoardSession) Refresh() *time.Duration { return b.refresh }

// Reload is the next read of the shown view for the read lane; false
// while one is out.
func (b *BoardSession) Reload() (LaneJob, bool) {
	if b.reading {
		return LaneJob{}, false
	}
	b.reading = true
	return LaneJob{work: func(core *Core) func(a *boardApp) {
		view, err := loadBoardView(core)
		return func(a *boardApp) {
			b.reading = false
			if err != nil {
				a.err = &err.Message
				return
			}
			a.err, a.view = nil, view
			if selected := a.workspace.Selected; selected != nil && !view.home.workspace.Roster.contains(*selected) {
				a.workspace.Selected = nil
			}
			a.pruneMemberPlacement()
		}
	}}, true
}

// loadBoardView is refresh.rs load for the home view.
func loadBoardView(core *Core) (*boardView, *SquadError) {
	squads, err := ListSquads(core)
	if err != nil {
		return nil, err
	}
	config, err := LoadConfig(core)
	if err != nil {
		return nil, err
	}
	listed, listedErr := core.JSON("ls")
	me, _, err := ResolveYou(core)
	if err != nil {
		return nil, err
	}
	home, rates, err := loadHome(core, config, squads, me, listed, listedErr)
	if err != nil {
		return nil, err
	}
	view := &boardView{home: home, homeRate: rates}
	if me != nil {
		view.me, view.meID = &me.Name, &me.ID
	}
	return view, nil
}
