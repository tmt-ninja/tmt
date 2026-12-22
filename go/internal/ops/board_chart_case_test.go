package ops

import (
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// The chart host's acquired-data cases (overview/chart/host/tests).

var chartValues = [12]uint64{0, 1, 0, 51, 12, 72, 49, 110, 85, 24, 180, 105}

var chartShortMinutes = [5]uint64{10, 30, 0, 20, 45}

const chartNow = uint64(1_791_600_000_000)

// chartResume is rate::tests::input(100)'s resume.
func chartResume(t *testing.T) any {
	value, err := Decode([]byte(`{"driver":"claude","session":"redacted-session","consumption":{"inputTokens":100,"outputTokens":50,"cachedInputTokens":25,"epoch":"00000000-0000-4000-8000-000000000001","sequence":101,"observedAtMs":101,"complete":true,"gap":false}}`))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func chartSeed(values [12]uint64, resume any) *historySeed {
	seed := &historySeed{from: chartNow - 3_600_000, through: chartNow, available: ptr(chartNow - 3_600_000),
		sampled: ptr(chartNow - 5_000), latest: resume, reporting: true}
	for index := uint64(0); index < 120; index++ {
		bar := index / 10
		unknown, partial := bar == 2, bar == 3
		slice := historySlice{fromMS: chartNow - 3_600_000 + index*30_000, toMS: chartNow - 3_600_000 + (index+1)*30_000,
			coveredMS: 30_000, complete: !unknown && !partial, gap: unknown || partial}
		if index%10 == 0 {
			slice.inputTokens = values[bar]
		}
		switch {
		case unknown:
			slice.coveredMS = 0
		case partial:
			slice.coveredMS = 10_000
		}
		seed.buckets = append(seed.buckets, slice)
	}
	return seed
}

// cloneSeed copies a seed with its own slices.
func cloneSeed(seed *historySeed) *historySeed {
	copy := *seed
	copy.buckets = append([]historySlice(nil), seed.buckets...)
	return &copy
}

// chartMixed is fixtures::mixed_with_recent_minutes: three members on the
// chart-fixture rate (claude, codex, one with no watermark) and two limits.
func chartMixed(t *testing.T, app *boardApp, recent *[5]uint64) {
	workspace := &app.view.home.workspace
	first := sceneMember
	room := workspace.Roster.Squads[0].RoomID
	resume := chartResume(t)
	seed := chartSeed(chartValues, resume)
	if recent != nil {
		for i, tokens := range recent {
			seed.buckets[110+2*i].inputTokens = tokens
		}
	}
	input := rateInput{room: room, resumes: map[string]any{first: resume}, names: map[string]string{first: "worker"}}
	seeds := map[string]*historySeed{first: seed}
	template := *workspace.Roster.Members[first]
	row := workspace.Rows[memberTarget(&room, first)]
	for _, extra := range [][3]string{
		{"44444444-4444-4444-8444-444444444444", "codex-worker", "codex"},
		{"55555555-5555-4555-8555-555555555555", "unproven-worker", "unknown"},
	} {
		id, name := extra[0], extra[1]
		member := template
		member.ID, member.Name = id, name
		workspace.Roster.Members[id] = &member
		workspace.Roster.Squads[0].Members = append(workspace.Roster.Squads[0].Members, id)
		next := row.Clone()
		next.Set("id", id).Set("name", name)
		workspace.Rows[memberTarget(&room, id)] = next
		copy := cloneSeed(seed)
		if extra[2] == "unknown" {
			copy.latest = nil
		} else {
			latest := copy.latest.(*Object).Clone()
			latest.Set("driver", extra[2])
			copy.latest = latest
		}
		input.resumes[id] = copy.latest
		input.names[id] = name
		seeds[id] = copy
	}
	workspace.ShellCounts = workspace.Roster.counts(nil)
	settings := TokenRate{Enabled: true, ReducedMotion: true, Every: 5 * time.Second, Window: TokenWindow(60_000), Windows: defaultTokenWindows}
	installRate(app, "chart-fixture", input, settings, seeds)
	listed, err := Decode([]byte(fmt.Sprintf(`{"identities":[{"id":%q,"name":"worker","canonicalName":"worker"},{"id":"44444444-4444-4444-8444-444444444444","name":"codex-worker","canonicalName":"codex-worker"},{"id":"33333333-3333-4333-8333-333333333333","name":"Owner","canonicalName":"owner"}]}`, first)))
	if err != nil {
		t.Fatal(err)
	}
	app.references = inventoryFromListed(listed.(*Object))
	publishTestHues(app)
	app.limits = []limitStanding{
		{provider: boardProviderNamed("claude"), latest: &limitReading{observedAtMs: chartNow,
			weekly: limitWindow{82, chartNow + 86_400_000}, short: &limitWindow{98, chartNow + 3_600_000}}},
		{provider: boardProviderNamed("codex"), latest: &limitReading{observedAtMs: chartNow,
			weekly: limitWindow{88, chartNow + 576_000_000}}},
	}
}

// chartRetained is fixtures::retained: each member's rollup for the
// resolved grid, the first bucket missing and the second partial.
func chartRetained(app *boardApp) map[string]*rollupSeed {
	selection := app.chart.selection
	request, ok := newRollupRequest(uint64(selection.eachMinutes)*60_000, uint64(selection.rangeMinutes)*60_000)
	if !ok {
		return nil
	}
	retained := map[string]*rollupSeed{}
	for _, rate := range app.view.homeRate {
		for id, resume := range rate.input.resumes {
			from := chartNow - request.rangeMS
			seed := &rollupSeed{request: request, through: chartNow, fineThrough: chartNow, sampled: ptr(chartNow - 5_000), latest: resume}
			for index := 0; index < request.buckets(); index++ {
				missing, partial := index == 0, index == 1
				slice := historySlice{fromMS: from + uint64(index)*request.eachMS, toMS: from + uint64(index+1)*request.eachMS,
					inputTokens: uint64(index+1) * 17, coveredMS: request.eachMS, complete: !missing && !partial, gap: missing || partial}
				switch {
				case missing:
					slice.inputTokens, slice.coveredMS = 0, 0
				case partial:
					slice.coveredMS = 300_000
				}
				seed.buckets = append(seed.buckets, slice)
			}
			retained[id] = seed
		}
	}
	return retained
}

// chartCase is cases::board_case for the static chart scenes.
func chartCase(t *testing.T, name string, look Look, width uint16) *boardApp {
	app := sceneBoard(t, look)
	var recent *[5]uint64
	if name == "usage-short-range" {
		recent = &chartShortMinutes
	}
	zone, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	app.localZone = zone
	chartMixed(t, app, recent)
	app.view.home.workspace.SquadLooks = nil
	rangeMinutes := uint32(10_080)
	switch name {
	case "usage-disabled-each":
		rangeMinutes = 43_200
	case "usage-short-range":
		rangeMinutes = 5
	}
	each := chartEachSetting(60)
	if name == "usage-auto" || name == "usage-short-range" {
		each = 0
	}
	app.chart.restoreControls(rangeMinutes, each)
	frame := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, width, 51))) }
	frame()
	if rangeMinutes > 60 {
		seeds := map[string]*historySeed{}
		for _, rate := range app.view.homeRate {
			for id, resume := range rate.input.resumes {
				seeds[id] = chartSeed(chartValues, resume)
			}
		}
		app.applyHistory(historyRead{seeds: seeds, reseedRecent: true, retained: chartRetained(app)})
	}
	frame()
	if name == "usage-middle" {
		app.chart.scroll(int(app.chart.selection.bars()), -40)
	}
	if name == "usage-each-menu" || name == "usage-disabled-each" {
		// open_dropdown(Each): the usage controls overlay is up.
		app.chart.hover = nil
		app.chart.dropdown = newChartDropdown(app.chart, chartFocusEach)
		app.modal = true
		if name == "usage-disabled-each" {
			app.chart.dropdown.hintFor(1)
		}
	}
	if name == "usage-hover" || name == "usage-pinned" {
		// The pointer over the window's middle bar; a click pins it.
		from, to := app.chart.window(int(app.chart.selection.bars()))
		index := (from + to) / 2
		app.chart.hover = &index
		if name == "usage-pinned" {
			app.chart.pinned = ptr(app.chart.observed.buckets[index].fromMS)
		}
	}
	return app
}

// quotaCase is home::tests::limits::quota_case: a waiting member, sampling
// on for the product squad and one held Codex standing.
func quotaCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	workspace := &app.view.home.workspace
	workspace.Roster.Members[sceneMember].Waiting = true
	for index := range workspace.Roster.Squads {
		if state, ok := workspace.Roster.Squads[index].MemberStates[sceneMember]; ok {
			state.Waiting = true
			workspace.Roster.Squads[index].MemberStates[sceneMember] = state
		}
	}
	workspace.ShellCounts = workspace.Roster.counts(nil)
	workspace.SquadLooks = nil
	installRate(app, "product", rateInput{room: sceneRoom, resumes: map[string]any{}, names: map[string]string{}},
		TokenRate{Enabled: true, Every: 5 * time.Second, Window: TokenWindow(60_000), Windows: defaultTokenWindows}, nil)
	zone, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	app.localZone = zone
	const hour = uint64(3_600_000)
	resets := chartNow + 58*hour
	if scene == "quota-details-week" {
		resets = chartNow + 5*24*hour + 3*hour
	}
	app.limits = []limitStanding{{provider: boardProviderNamed("codex"), burn: ptr(0.4),
		latest: &limitReading{observedAtMs: chartNow - 60_000, weekly: limitWindow{78, resets}}}}
	app.quotaDetails, app.modal = &quotaDetails{}, true
	return app
}

// idleEditorCase is idle_alert_editor::tests::captures::case over the
// idle-alert-overview fixture.
func idleEditorCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneCase(t, "idle-alert-overview", look)
	open := func() *idleEditor {
		squad := app.workspaceSquad()
		if squad == nil {
			return nil
		}
		return &idleEditor{room: squad.RoomID, name: squad.Name, pending: true, shown: true, editorWidth: 12}
	}
	switch scene {
	case "idle-editor-pool":
		// open_idle_alert on the pool says why and opens nothing.
		pool := poolTarget()
		app.workspace.Selected = &pool
		app.notice = &boardNotice{text: "Common pool has no squad idle-alert setting."}
	case "idle-editor-loading", "idle-editor-unavailable":
		app.idleEditor = open()
		if scene == "idle-editor-unavailable" {
			app.idleEditor.pending = false
			app.idleEditor.notice = ptr("✕ Refused · configuration unavailable")
		}
	default:
		editor := open()
		config := &Config{document: mustParseTOML(t, "")}
		editor.pending = false
		setting, serr := config.IdleAlert(editor.name)
		if serr != nil {
			t.Fatal(serr)
		}
		editor.enabled, editor.after = setting.Enabled, tui.NewEditor(idleThreshold(setting.After))
		preview, perr := config.PreviewSetting(ptr("product"), "idle_alert.enabled", "true")
		if perr != nil {
			t.Fatal(perr)
		}
		editor.config, editor.enabled = preview, true
		switch scene {
		case "idle-editor-off":
			editor.enabled = false
		case "idle-editor-impact":
			editor.after, editor.focus = tui.NewEditor("45m"), 1
		case "idle-editor-invalid":
			editor.after, editor.focus = tui.NewEditor("90x"), 1
		case "idle-editor-saving":
			editor.pending = true
		case "idle-editor-saved":
			editor.notice = ptr("✓ Saved · squad idle alert")
		case "idle-editor-refused":
			editor.notice = ptr("✕ Refused · configuration changed. Draft kept.")
		case "idle-editor-partial":
			editor.notice = ptr("✕ Refused · After saved, Alert not changed")
		case "idle-editor-unknown":
			app.view.home.workspace.Roster.Squads[0].Observation = ObservationUnavailable
		}
		app.idleEditor = editor
	}
	app.modal = app.idleEditor != nil
	return app
}

// bindingCase is settings::tests::host_action::capture_case: the binding
// editor over a selected member with a task field and a tmux pane.
func bindingCase(t *testing.T, scene string, look Look, size [2]uint16) *boardApp {
	app := sceneBoard(t, look)
	target := memberTarget(ptr(sceneRoom), sceneMember)
	app.workspace.Selected = &target
	for room := range app.view.home.workspace.SquadLooks {
		app.view.home.workspace.SquadLooks[room] = look
	}
	row := app.view.home.workspace.Rows[target]
	fields, _ := row.Get("fields").(*Object)
	if fields == nil {
		fields = &Object{}
		row.Set("fields", fields)
	}
	fields.Set("task", "Review literal $(id); two words")
	pane, _ := Decode([]byte(`{"id":"%3","location":{"host":"tmux","session":"work","window":"board"}}`))
	row.Set("pane", pane)
	parameters, _ := Decode([]byte(`{"runningDriver":"codex","driverSupport":"full","resume":{"observedModel":{"model":"gpt-6.1-sol","observedAtMs":1791600000000}}}`))
	if app.references.agents == nil {
		app.references.agents = map[string]inventoryAgent{}
	}
	app.references.agents[sceneMember] = inventoryAgent{parameters: parameters.(*Object)}
	path := filepath.Join(t.TempDir(), "binding-capture.toml")
	if err := os.WriteFile(path, []byte("[bind]\nz='jump'\n\".\"='copy {row:/fields/task}'\n[bind.tmux]\n\".\"='copy {name}'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	overlay, err := openHostActionOverlay(config, app.hostActionSelection(), ptr("%9"))
	if err != nil {
		t.Fatal(err)
	}
	overlay.displayPath = "/fixture/ops.toml"
	app.settings, app.modal = overlay, true
	switch scene {
	case "bindings-punctuation":
		overlay.ui.list.Select("bind..")
	case "bindings-preview", "bindings-unavailable", "bindings-masked", "bindings-inventory-scrolled":
		overlay.ui.list.Select("bind..")
		overlay.editBinding()
		text := "run echo {row:/fields/task} {ops:/runningDriver} {board_pane}"
		if scene == "bindings-unavailable" {
			text = "run echo {row:/fields/missing}"
		}
		overlay.editing.input = tui.NewEditor(text)
		if scene == "bindings-masked" {
			// Down to the scope row, Right to the next destination.
			overlay.bindingScope = true
			overlay.host.cycleDestination(config, true)
			overlay.previewBinding()
		}
		overlay.previewBinding()
	case "bindings-j-preset":
		overlay.ui.list.Select("pick:host-left")
		overlay.editBinding()
	}
	if scene == "bindings-inventory-scrolled" {
		// Down to the scope row, one frame for the viewport, then End.
		overlay.bindingScope = true
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1])))
		overlay.prompt.list.Scroll.Step(tui.BottomStep())
	}
	return app
}

// labelCase is app::workspace::tests::navigation::label_capture.
func labelCase(t *testing.T, scene string, look Look) *boardApp {
	app := populatedBoard(t, look, 1, 6)
	workspace := &app.view.home.workspace
	first, second := "66666666-6666-4666-8666-000000000000", "66666666-6666-4666-8666-000000000001"
	for room := range workspace.SquadLooks {
		workspace.SquadLooks[room] = look
	}
	for _, each := range [][2]string{{first, "tmt-remote-lead"}, {second, "tmt-infra-lead"}} {
		workspace.Roster.Members[each[0]].Name = each[1]
		for target, row := range workspace.Rows {
			if target.Kind == TargetMember && target.Identity == each[0] {
				row.Set("name", each[1])
			}
		}
	}
	if scene != "agents-label-none" {
		preferences := workspace.Preferences
		labels := WorkspaceLabels{Definitions: append(append([]BoardLabel(nil), preferences.Labels.Definitions...),
			BoardLabel{"custom-wide", "界", "blocked", "wide"}), Members: map[string]string{first: "pr", second: "review"}}
		for index, id := range map[int]string{2: "waiting", 3: "blocked", 4: "watch", 5: "custom-wide"} {
			labels.Members[fmt.Sprintf("66666666-6666-4666-8666-%012d", index)] = id
		}
		if scene == "agents-label-mixed" {
			labels.Members = map[string]string{first: "pr"}
		}
		preferences.Labels = labels
		if scene == "agents-label-stack" {
			preferences.Layout = LayoutStack
		}
		workspace.setPreferences(preferences)
	}
	for _, row := range app.rows() {
		if row.Target.Kind == TargetMember && row.Target.Identity == first {
			target := row.Target
			app.workspace.Selected = &target
		}
	}
	workspace.ShellCounts = workspace.Roster.counts(nil)
	// l opens the label menu; e its definitions; Enter on PR its draft.
	switch scene {
	case "agents-label-menu":
		app.openMemberLabel()
	case "agents-label-editor":
		app.openMemberLabel()
		app.openLabelEditor()
	case "agents-label-form":
		app.openMemberLabel()
		app.openLabelEditor()
		app.openLabelDefinition("pr")
	}
	app.modal = app.menu != nil
	return app
}

// nestingCase is workspace::moving::tests::nesting_scene for the scenes
// without built-in terminals: worker lifted under spare, and lifted from
// infra across to product.
func nestingCase(t *testing.T, scene string, look Look) *boardApp {
	const infra, spare = "77777777-7777-4777-8777-777777777777", "88888888-8888-4888-8888-888888888888"
	app := sceneBoard(t, look)
	workspace := &app.view.home.workspace
	row, _ := Decode([]byte(`{"name":"infra","roomId":"` + infra + `","revision":4}`))
	workspace.Rows[squadTarget(infra)] = row.(*Object)
	workspace.Roster.Squads = append(workspace.Roster.Squads, OpsSquad{RoomID: infra, Name: "infra", MemberStates: map[string]OpsMembershipState{}, Observation: ObservationComplete})
	workspace.Roster.Members[spare] = &OpsMember{ID: spare, Name: "spare", State: ptr("idle"), Presence: ptr(true)}
	app.tab = TabAgents
	if app.workspace.Expanded == nil {
		app.workspace.Expanded = map[string]bool{}
	}
	app.workspace.Expanded[sceneRoom], app.workspace.Expanded[infra] = true, true
	app.workspace.PoolExpanded = true
	workspace.Roster.Observation, workspace.Roster.MembershipComplete = ObservationComplete, true
	for index := range workspace.Roster.Squads {
		squad := &workspace.Roster.Squads[index]
		squad.Observation = ObservationComplete
		squad.Members = append(squad.Members, spare)
		if squad.RoomID == infra {
			squad.Members = append(squad.Members, sceneMember)
		}
	}
	workspace.SquadLooks = nil
	if scene == "agents-moving-across-squads" {
		for index := range workspace.Roster.Squads {
			squad := &workspace.Roster.Squads[index]
			keep := spare
			if squad.RoomID == infra {
				keep = sceneMember
			}
			squad.Members = []string{keep}
		}
		target := memberTarget(ptr(infra), sceneMember)
		app.workspace.Selected = &target
		// m lifts worker; Down crosses into product.
		app.key(plainKey(tui.CharKey('m')))
		if app.moving == nil {
			t.Fatal("worker lifts")
		}
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
		return app
	}
	target := memberTarget(ptr(sceneRoom), sceneMember)
	app.workspace.Selected = &target
	// m lifts worker; Right nests it under spare.
	app.key(plainKey(tui.CharKey('m')))
	if app.moving == nil {
		t.Fatal("worker lifts")
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyRight}))
	if scene == "agents-nesting-lifted" {
		return app
	}
	// Enter saves worker under spare on the lane, into a private state root.
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	data := t.TempDir()
	core := fakeTMT(t, `cat >/dev/null; printf '%s\n' '{"dataRoot":"`+data+`"}'`)
	for _, job := range app.TakeJobs() {
		app.Apply(job.Run(core))
	}
	if saved, err := os.ReadFile(filepath.Join(data, "ops", placementFile)); err != nil || !strings.Contains(string(saved), `"parent":"`+spare+`"`) {
		t.Fatalf("saved %s %v (notice %+v)", saved, err, app.notice)
	}
	app.terminals.listed(sceneMember, terminalList{terminals: []listedTerminal{listedTerminalAt(1, false), listedTerminalAt(2, true)}}, 0)
	if scene == "agents-nesting-folded" {
		spareRow := memberTarget(ptr(sceneRoom), spare)
		app.workspace.Selected = &spareRow
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyLeft}))
	}
	return app
}

// accountCase is the oracle's account_limits_frames: Claude's work account
// reported, waiting, expired or short-only, beside an expired home account.
func accountCase(t *testing.T, scene string, look Look) *boardApp {
	const hour = uint64(3_600_000)
	app := metered(t, look, meteredNow)
	work := boardProviderNamed("claude")
	work.accountKey, work.hasAccount, work.limitProvider.label = "0123456789ab", true, "work"
	windows := []limitPoint{{observedAtMs: meteredNow - 60_000, windowMinutes: 300, usedPercent: 8, resetsAtMs: meteredNow + hour}}
	if scene != "account-short" {
		windows = append(windows, limitPoint{observedAtMs: meteredNow - 60_000, windowMinutes: 10080, usedPercent: 60, resetsAtMs: meteredNow + 24*hour})
	}
	current := &limitCurrent{kind: currentReported, report: &limitReport{observedAtMs: meteredNow - 60_000, windows: windows}}
	switch scene {
	case "account-waiting", "account-details":
		current = &limitCurrent{kind: currentWaiting}
	case "account-expired":
		current = &limitCurrent{kind: currentExpired}
	}
	rows := []limitStanding{{provider: work, current: current}}
	if scene == "account-multi" || scene == "account-details" {
		rows[0].provider.shown = true
		home := boardProviderNamed("claude")
		home.accountKey, home.hasAccount, home.limitProvider.label, home.shown = "abcdef012345", true, "home", true
		rows = append(rows, limitStanding{provider: home, current: &limitCurrent{kind: currentExpired}})
	}
	app.limits = rows
	if scene == "account-short" {
		app.chart.quotaWindow = quotaShort
	}
	if scene == "account-details" {
		app.quotaDetails, app.modal = &quotaDetails{}, true
	}
	return app
}

// driverCase is terminal_keys::tests::capture_case for the chip scenes.
func driverCase(t *testing.T, scene string, look Look, size [2]uint16) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	if scene == "terminal-keys-before" {
		return app
	}
	driver, pane, label := KeyTmux, ptr("%5"), "C-b G"
	switch {
	case strings.Contains(scene, "hosted"):
		driver, pane, label = KeyHosted, nil, "C-g"
	case strings.Contains(scene, "herdr"):
		driver, pane = KeyHerdr, ptr("w1:p1")
	}
	back := &DriverKey{Key: "G", Prefix: true}
	if driver == KeyHosted {
		back = &DriverKey{Key: "C-g"}
	}
	keys := &KeyObservation{Driver: driver, Pane: pane, ShowGuide: true, Settings: DriverKeys{Back: back}}
	taken := strings.HasSuffix(scene, "taken")
	if !taken && (driver == KeyHosted || !strings.Contains(scene, "-setup-")) {
		keys.ReturnKey = ptr(label)
	}
	description := "Go to the Ops board"
	if taken {
		description = "Taken: last-window"
	}
	keys.Rows = append(keys.Rows, KeyRow{Slot: "back", Label: label, Description: description, Taken: taken})
	if driver == KeyTmux {
		keys.Rows = append(keys.Rows, KeyRow{Slot: "popup", Label: "C-b S", Description: "Open the board as a popup"})
	}
	app.driver, app.driverKeys = driver.Table(), keys
	switch {
	case strings.Contains(scene, "-setup-"):
		form := newTerminalKeysForm(keys, "back", true)
		switch {
		case strings.HasSuffix(scene, "-z"):
			form.page = keysJump
		case strings.HasSuffix(scene, "-copy"):
			form.page, form.state.Focus = keysInstructions, tui.Focus{Kind: tui.FocusButtons}
			form.instructions = "Add this line to ~/.tmux.conf if it is missing:\nsource-file -q ~/.config/tmt/ops.tmux.conf\nReload: tmux source-file ~/.tmux.conf\nCheck: tmux list-keys -T prefix G"
			if driver == KeyHerdr {
				form.instructions = "Add the block to Herdr’s configuration.\n[[keys.command]]\nkey = \"prefix+G\"\ntype = \"pane\"\ncommand = \"tmt ops hotkeys invoke return; exit $?\"\nRun herdr config check, then reload Herdr."
			}
		}
		app.terminalKeys, app.modal = form, true
	case strings.HasSuffix(scene, "-edit"):
		app.terminalKeys, app.modal = newTerminalKeysForm(keys, "back", false), true
	}
	if strings.HasSuffix(scene, "-keys") || taken {
		// One frame places the chip; the menu opens under it.
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1])))
		if area := app.driverChipArea; area != nil {
			app.openDriverKeys(*area)
			app.modal = true
		}
	}
	return app
}

const recoverySocket = "/tmp/private-workspace/socket"

func recoveryPreviewValue(t *testing.T, name string, digest string, captured uint64) *recoveryPreview {
	document, err := Decode([]byte(fmt.Sprintf(`{"version":1,"name":%q,"digest":%q,"snapshot":{"version":1,"capturedAtMs":%d,
		"server":{"socket":%q},"sessions":[{"id":"$1","name":"work","windows":[{"index":0,"window":"@1","active":true}]}],
		"windows":[{"id":"@1","name":"editor","layout":"layout bytes","visibleLayout":"visible bytes","width":80,"height":24,"activePane":"%%1"}],
		"panes":[{"id":"%%1","window":"@1","index":0,"left":0,"top":0,"width":80,"height":24,"cwd":"/tmp/project","identity":null,"command":{"argv":["tmt","ops","ui","argument with spaces","$(touch should-not-run)"]}}]},
		"sessions":[{"session":"$1","action":"create"}],"panes":[{"pane":"%%1","action":"relaunch_command","identity":null}]}`, name, digest, captured, recoverySocket)))
	if err != nil {
		t.Fatal(err)
	}
	return decodeRecoveryPreview(document.(*Object))
}

// recoveryCase is recovery::tests generation_case and action_needed_case.
func recoveryCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	digest := func(index int) string { return fmt.Sprintf("%064x", index) }
	c := newRecoveryController(time.UTC)
	if scene == "action-needed" {
		const aaa = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		c.store = &recoveryStore{socket: recoverySocket}
		c.entries = []recoverySummary{{digest: aaa, capturedAtMs: 1000}, {name: ptr("saved"), digest: aaa, capturedAtMs: 1000}}
		c.selected = ptr("snapshot:saved")
		document, _ := Decode([]byte(`{"version":1,"socket":"` + recoverySocket + `","name":"saved","digest":"` + aaa + `","layoutOnly":false,"status":"partial",
			"sessions":[{"recorded":"$1","name":"work","action":"created","native":"$7","retainedBootstrap":"%9"}],
			"windows":[{"recorded":"@1","native":"@7"}],"panes":[{"recorded":"%1","native":"%7"}],"failures":["link failed"],
			"revival":[{"recorded":"%2","native":null,"name":"worker","status":"needs_you","message":"needs you (identity name changed; resume it explicitly)"},
			{"recorded":"%5","native":"%9","name":"launch","status":"needs_you","message":"needs you (startup refused or uncertain: startup result lost)"}]}`))
		restored := decodeRecoveryRestore(document.(*Object))
		c.screen, c.details, c.restored = recoveryResults, recoveryResultNotes(restored), restored
		app.recovery, app.modal = c, true
		return app
	}
	inventory := recoveryInventory{socket: ptr(recoverySocket)}
	for index := 1; index <= 5; index++ {
		inventory.snapshots = append(inventory.snapshots, recoverySummary{generation: ptr("g:" + digest(index)), digest: digest(index),
			capturedAtMs: 1_791_600_000_000 - uint64(index)*14*60_000})
	}
	inventory.snapshots = append(inventory.snapshots, recoverySummary{name: ptr("saved"), digest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", capturedAtMs: 1_791_500_000_000})
	c.listed(inventory)
	c.shown(recoveryPreviewValue(t, "g:"+digest(1), digest(1), 1_791_600_000_000-14*60_000))
	if scene != "snapshots-generations" {
		c.stepList()
		c.shown(recoveryPreviewValue(t, "g:"+digest(2), digest(2), 1_791_600_000_000-28*60_000))
		switch scene {
		case "snapshots-generation-preview":
			c.choose("details")
		case "snapshots-save-latest":
			c.choose("save")
		case "snapshots-save-reopened":
			// A typed name kept by Esc and reopened: Back · Discard · Save.
			c.choose("save")
			c.name = tui.NewEditor("night")
			c.close()
			c.open()
		}
	}
	app.recovery, app.modal = c, true
	return app
}

// multiSquadCase is workspace::moving::tests::multi_squad_board: worker in
// infra and product, selected in product, with spare in Common pool (#7534).
func multiSquadCase(t *testing.T, scene string, look Look) *boardApp {
	const infra, spare = "77777777-7777-4777-8777-777777777777", "88888888-8888-4888-8888-888888888888"
	app := sceneBoard(t, look)
	workspace := &app.view.home.workspace
	row, _ := Decode([]byte(`{"name":"infra","roomId":"` + infra + `","revision":4}`))
	workspace.Rows[squadTarget(infra)] = row.(*Object)
	workspace.Roster.Squads = append(workspace.Roster.Squads, OpsSquad{RoomID: infra, Name: "infra", Members: []string{sceneMember},
		MemberStates: map[string]OpsMembershipState{}, Observation: ObservationComplete})
	workspace.Roster.Members[spare] = &OpsMember{ID: spare, Name: "spare", State: ptr("idle"), Presence: ptr(true)}
	workspace.SquadLooks = nil
	app.tab = TabAgents
	if app.workspace.Expanded == nil {
		app.workspace.Expanded = map[string]bool{}
	}
	app.workspace.Expanded[sceneRoom], app.workspace.Expanded[infra] = true, true
	app.workspace.PoolExpanded = true
	target := memberTarget(ptr(sceneRoom), sceneMember)
	app.workspace.Selected = &target
	if scene == "agents-multi-squad" {
		return app
	}
	// m lifts worker in product; Up targets infra; Enter opens the leave review.
	for _, code := range []tui.KeyCode{tui.CharKey('m'), {Kind: tui.KeyUp}, {Kind: tui.KeyEnter}} {
		app.key(plainKey(code))
	}
	if scene == "agents-move-left" {
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36)))
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
		app.TakeJobs()
		app.finishedMembershipMove(Outcome{Document: Obj(), Complete: true}, nil)
		for index := range workspace.Roster.Squads {
			if squad := &workspace.Roster.Squads[index]; squad.RoomID == sceneRoom {
				squad.Members = slices.DeleteFunc(squad.Members, func(id string) bool { return id == sceneMember })
			}
		}
	}
	return app
}

const squadLead = "66666666-6666-4666-8666-666666666666"

// squadRoster rebuilds the fixture roster (review_modal.rs squad_roster):
// squad lists product's agents (lead first, nil removes the squad), pool
// the agents in Common pool.
func squadRoster(app *boardApp, squad *[]string, pool []string) {
	workspace := &app.view.home.workspace
	worker := *workspace.Roster.Members[sceneMember]
	lead := worker
	lead.ID, lead.Name = squadLead, "lead"
	var present []string
	if squad != nil {
		present = append(present, *squad...)
	}
	present = append(present, pool...)
	members := map[string]*OpsMember{}
	for id, member := range map[string]OpsMember{sceneMember: worker, squadLead: lead} {
		if contains(present, id) {
			copied := member
			members[id] = &copied
		}
	}
	workspace.Roster.Members = members
	state := workspace.Roster.Squads[0].MemberStates[sceneMember]
	if squad != nil {
		product := &workspace.Roster.Squads[0]
		product.Members = append([]string(nil), *squad...)
		product.Lead = nil
		if len(*squad) > 0 && (*squad)[0] == squadLead {
			product.Lead = ptr(squadLead)
		}
		product.MemberStates = map[string]OpsMembershipState{}
		for _, id := range *squad {
			product.MemberStates[id] = state
		}
	} else {
		workspace.Roster.Squads = nil
		delete(workspace.Rows, squadTarget(sceneRoom))
	}
	for target := range workspace.Rows {
		if target.Kind == TargetMember {
			delete(workspace.Rows, target)
		}
	}
	row := func(id string) *Object {
		name := "worker"
		if id == squadLead {
			name = "lead"
		}
		value, _ := Decode([]byte(`{"id":"` + id + `","name":"` + name + `","state":"working","presence":"active","pane":{"location":{"host":"tmux"}}}`))
		return value.(*Object)
	}
	var inSquad []string
	if squad != nil {
		inSquad = *squad
	}
	for _, id := range inSquad {
		workspace.Rows[memberTarget(ptr(sceneRoom), id)] = row(id)
	}
	for _, id := range pool {
		workspace.Rows[memberTarget(nil, id)] = row(id)
	}
	if product, ok := workspace.Rows[squadTarget(sceneRoom)]; ok {
		ids := make([]any, len(inSquad))
		for i, id := range inSquad {
			ids[i] = id
		}
		product.Set("memberIds", ids)
	}
	app.workspace.PoolExpanded = len(pool) > 0
}

// crudCase is review_modal.rs crud_capture_case.
func crudCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	switch scene {
	case "crud-squad":
		target := squadTarget(sceneRoom)
		app.workspace.Selected = &target
	case "crud-pool":
		target := poolTarget()
		app.workspace.Selected = &target
	case "crud-leave-squad":
		app.workspaceBegin(kindRemove)
	case "crud-remove-choice":
		app.removeMember()
	case "crud-remove-choice-delete":
		app.removeMember()
		app.form.review.Focus = tui.Focus{Kind: tui.FocusButtons, Index: 1}
	case "close-member-confirm", "close-member-delete-focused", "close-member-refused", "close-member-signalled",
		"close-member-unavailable", "close-member-running", "close-member-pending", "close-member-pane-kept":
		app.workspaceBegin(kindRemoveMember)
		draft := app.form
		switch scene {
		case "close-member-pending":
			draft.stage = stagePending
		case "close-member-delete-focused":
			draft.review.Focus = tui.Focus{Kind: tui.FocusButtons}
		case "close-member-confirm":
		default:
			step, code, message, signalled := closeStepStop, "RUNTIME_CONFLICT", "The agent shares a runtime; quit it yourself in its pane.", ptr(false)
			switch scene {
			case "close-member-signalled":
				code, message, signalled = "PROCESS_ERROR", "The agent did not exit within three seconds.", ptr(true)
			case "close-member-unavailable":
				code, message = "RESUME_UNAVAILABLE", "No recorded agent session."
			case "close-member-running":
				step, code, message, signalled = closeStepDelete, "AGENT_RUNNING", "The recorded agent is still running or unproven.", nil
			case "close-member-pane-kept":
				step, code, message, signalled = closeStepDelete, "API_UNAVAILABLE", "Core command did not complete.", nil
			}
			err := newError(code, message)
			err.Signalled = signalled
			outcome := &closeOutcome{kind: "refused", step: step, err: err}
			if scene == "close-member-pane-kept" {
				outcome.paneReason = ptr("The pane was opened by you.")
			}
			draft.stage, draft.close.result = stageResult, outcome
		}
	case "delete-squad-confirm", "delete-squad-empty", "delete-squad-pending", "delete-squad-deleted", "delete-squad-refused", "delete-squad-partial":
		both := []string{squadLead, sceneMember}
		if scene == "delete-squad-empty" {
			squadRoster(app, &[]string{}, []string{sceneMember})
		} else {
			squadRoster(app, &both, nil)
		}
		target := squadTarget(sceneRoom)
		app.workspace.Selected = &target
		app.deleteSquadBegin()
		if scene == "delete-squad-confirm" {
			document, _ := Decode([]byte(`{"status":"preview","preview":{"schemaVersion":1,"configurationRevision":7,"previewAtMs":1,
				"mutation":{"kind":"leads.set","identityIds":[]},"previewDigest":"reviewed","requiresConsent":true},
				"before":[{"identityId":"` + sceneMember + `","name":"worker","retired":false}],"after":[]}`))
			preview, err := leadsPreviewFrom(document)
			if err != nil {
				t.Fatal(err)
			}
			app.finishedDeleteSquadLeadPreview(app.form.close.squad.room, preview, nil)
		}
		if scene != "delete-squad-confirm" && scene != "delete-squad-empty" {
			app.form.stage = stagePending
		}
		moved := func(ids ...string) string {
			parts := make([]string, len(ids))
			for i, id := range ids {
				parts[i] = `{"id":"` + id + `"}`
			}
			return "[" + strings.Join(parts, ",") + "]"
		}
		switch scene {
		case "delete-squad-deleted":
			squadRoster(app, nil, both)
			document, _ := Decode([]byte(`{"moved":` + moved(both...) + `,"failed":null,"closed":true}`))
			app.finishedDeleteSquad(document, nil)
		case "delete-squad-refused":
			app.finishedDeleteSquad(nil, newError("ROOM_BUSY", "Core refused (room busy)"))
		case "delete-squad-partial":
			squadRoster(app, &[]string{sceneMember}, []string{squadLead})
			document, _ := Decode([]byte(`{"moved":` + moved(squadLead) + `,"closed":false,"failed":{"id":"` + sceneMember +
				`","stage":"membership","status":"Not applied","error":{"code":"ROOM_BUSY","message":"room busy"}}}`))
			app.finishedDeleteSquad(document, nil)
		}
	case "leads-publication-preview", "leads-publication-empty", "leads-publication-conflict", "leads-publication-denied", "leads-publication-pending":
		after, ids := `[{"identityId":"`+sceneMember+`","name":"worker"}]`, `["`+sceneMember+`"]`
		if scene == "leads-publication-empty" {
			after, ids = "[]", "[]"
		}
		publication := `{"status":"preview","preview":{"schemaVersion":1,"configurationRevision":7,"previewAtMs":1791600000000,"timeZone":"Asia/Tokyo",
			"mutation":{"kind":"leads.set","identityIds":` + ids + `},"before":{},"after":{},"changes":[],"validUntilMs":null,
			"requiresConsent":true,"previewDigest":"` + strings.Repeat("a", 64) + `"},
			"before":[{"identityId":"33333333-3333-4333-8333-333333333333","name":"external-lead"}],"after":` + after + `}`
		clears := after == "[]"
		// review(): a Leave squad form reshaped into the reviewed lead change.
		app.workspaceBegin(kindRemove)
		draft := app.form
		room := roomTarget{id: sceneRoom, name: "product", revision: 2}
		var member *string
		lead := `{"id":"` + sceneMember + `","name":"worker"}`
		if !clears {
			member = ptr(sceneMember)
		} else {
			lead = "null"
		}
		draft.kind, draft.values = kindLead, []string{"typed text is not an action label"}
		draft.operation = &workspaceChange{membership: &workspaceOperation{kind: "lead", room: &room, member: member}}
		draft.stage = stagePending
		document, _ := Decode([]byte(`{"squad":"product","lead":` + lead + `,"coreLeads":` + publication + `}`))
		app.finishedWorkspace(document, true, nil)
		switch scene {
		case "leads-publication-conflict", "leads-publication-denied":
			app.form.stage = stagePending
			code, message := "ORCH_CONFLICT", "Core configuration changed; preview again."
			if scene == "leads-publication-denied" {
				// Permission can refuse while preparing the offer, before any confirmation.
				app.form.operation = &workspaceChange{membership: &workspaceOperation{kind: "lead", room: &room, member: ptr(sceneMember)}}
				code, message = "ORCH_NOT_PERMITTED", "Only a person or a current Core lead may publish leads."
			}
			failed, _ := Decode([]byte(`{"coreLeads":{"status":"failed","error":{"code":"` + code + `","message":"` + message + `"}}}`))
			app.finishedWorkspace(failed, false, nil)
		case "leads-publication-pending":
			app.form.stage = stagePending
		}
	case "crud-moving", "crud-moving-pool":
		app.tab = TabAgents
		app.workspace.Expanded[sceneRoom] = true
		target := memberTarget(ptr(sceneRoom), sceneMember)
		app.workspace.Selected = &target
		app.beginMembershipMove()
		if scene == "crud-moving-pool" {
			app.stepMembershipMove(1)
		}
	case "crud-rename-reopened":
		// A kept Rename draft opened again: its title names the agent and
		// Discard joins Cancel.
		app.workspaceBegin(kindRenameMember)
		app.input.text = tui.NewEditor("worker-tw")
		app.workspaceClose()
		app.workspaceBegin(kindRenameMember)
	case "crud-rename-fields", "crud-rename-review", "crud-rename-pending", "crud-rename-success", "crud-rename-conflict":
		app.workspaceBegin(kindRenameMember)
		if scene != "crud-rename-fields" {
			app.input = nil
			app.workspaceSubmitField("worker-two")
			draft := app.form
			if scene != "crud-rename-review" {
				draft.stage = stagePending
			}
			switch scene {
			case "crud-rename-success":
				app.finishedMemberRename(*draft.operation.rename, "applied", "worker-two", true, nil)
			case "crud-rename-conflict":
				app.finishedMemberRename(*draft.operation.rename, "conflict", "competitor", false, nil)
			}
		}
	}
	// A shown form is the open overlay (App::overlay Workspace).
	app.modal = app.form != nil && app.form.shown
	return app
}

// newMemberLoaded is new_member/tests.rs loaded().
func newMemberLoaded(t *testing.T) *launchLoaded {
	document, _ := Decode([]byte(`{"version":1,"hosts":[{"host":"herdr","state":"ok","launch":null},
		{"host":"tmux","state":"builtin","launch":{"argv":["host","{session}","{command}"],"placeholders":["session","command"]}},
		{"host":"pty","state":"builtin","launch":{"argv":["pty-host","{session}","{command}"],"placeholders":["session","command"]}}]}`))
	hosts, problem := LaunchHosts(document)
	if problem != "" {
		t.Fatal(problem)
	}
	config := &Config{document: mustParseTOML(t, "")}
	return &launchLoaded{hosts: hosts, config: config, executable: "/tool/tmt", displayExecutable: "tmt",
		choices: map[string]launchChoices{"codex": {models: []string{"gpt-6.1-sol", "gpt-6.1-terra"}, efforts: []string{"low", "medium", "high"}}}}
}

// newMemberCase is new_member/tests/captures.rs case.
func newMemberCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	app.openNewMember()
	c := app.newMember
	if scene != "new-member-loading" {
		app.finishedNewMemberLoad(newMemberLoaded(t), nil)
		for _, field := range []struct {
			slot memberSlot
			text string
		}{{slotName, "new-worker"}, {slotTool, "codex"}, {slotHost, "tmux"}, {slotSession, "common"}} {
			c.draft.fields[field.slot] = tui.NewEditor(field.text)
		}
	}
	c.draft.fields[slotModel] = tui.NewEditor("gpt-6.1-sol")
	c.draft.shell = "/bin/zsh"
	notice := func(text string) { c.notice = &text }
	switch scene {
	case "new-member-temporary":
		c.draft.saved, c.at = false, focusSlot(slotKeep)
	case "new-member-list":
		c.at = focusSlot(slotModel)
		c.openList(slotModel)
	case "new-member-list-filtered":
		c.openList(slotModel)
		c.list.filter = tui.NewEditor("terra")
	case "new-member-built-in":
		c.draft.set(slotHost, builtInHost)
		c.draft.set(slotEffort, "high")
		c.at = focusCreate
	case "new-member-copy-only", "new-member-copy-temporary":
		c.draft.fields[slotHost] = tui.NewEditor("herdr")
		c.draft.saved, c.at = scene != "new-member-copy-temporary", focusCreate
	case "new-member-template", "new-member-template-error":
		c.beginTemplate()
		if scene == "new-member-template-error" {
			notice("The file changed since this form opened. Draft kept; no override saved.")
		}
	case "new-member-template-reset":
		notice("Launch template reset to Core default. Member draft kept.")
	case "new-member-settings":
		c.destination, c.stage = destinationSettings, memberStageHosts
	case "new-member-pending":
		review, problem := c.draft.review(c.loaded)
		if problem != "" {
			t.Fatal(problem)
		}
		c.review, c.stage = review, memberStageLaunching
	case "new-member-success":
		c.stage, c.result = memberStageResult, "Created new-worker in product."
	case "new-member-partial":
		c.stage, c.result = memberStageResult, "Created new-worker in Common pool; squad add failed: The displayed squad changed.\nRepair after checking: tmt ops sq add --squad product -- 33333333-3333-4333-8333-333333333333"
	case "new-member-refused":
		notice("That identity already exists; choose a new name.")
	case "new-member-tool-list":
		c.at = focusSlot(slotTool)
		c.openList(slotTool)
	case "new-member-plain", "new-member-plain-command":
		c.draft.set(slotTool, plainTool)
		if scene == "new-member-plain-command" {
			c.draft.set(slotCommand, "htop -d 10 'my dir'")
		}
		c.at = focusCreate
	case "new-member-load-failed":
		c.loaded = nil
		notice("Public host templates are unavailable. No launch attempted.")
	}
	// A kept draft opened again: Cancel · Discard · Create.
	if scene == "new-member-reopened" {
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
		app.openNewMember()
	}
	app.modal = app.newMember != nil && app.newMember.shown
	return app
}

// editCase is new_member/edit/captures.rs case.
func editCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	if strings.HasPrefix(scene, "edit-squad-") {
		target := squadTarget(sceneRoom)
		app.workspace.Selected = &target
		app.openMemberEdit()
		app.finishedNewMemberLoad(newMemberLoaded(t), nil)
	} else {
		listed, _ := Decode([]byte(`{"identities":[{"id":"` + sceneMember + `","name":"worker","pane":"%old","driverSupport":"full","runningDriver":"codex",
			"location":{"host":"tmux","session":"work"},
			"resume":{"driver":"codex","session":"thread-worker","model":"gpt-6.1-sol","observedModel":{"model":"gpt-6.1-sol","observedAtMs":100}}}]}`))
		app.references = inventoryFromListed(listed.(*Object))
		app.openMemberEdit()
		codex := "codex"
		app.finishedMemberEditLoad(newMemberLoaded(t), &launchPreset{executable: &codex, associated: true}, "")
	}
	c := app.newMember
	if c == nil || c.edit == nil {
		t.Fatalf("%s: Edit did not open: %v", scene, app.notice)
	}
	switch scene {
	case "edit-member-rename", "edit-squad-rename", "edit-member-rename-review":
		c.edit.rename = true
		name := "worker-two"
		if scene == "edit-squad-rename" {
			name = "product-two"
		}
		c.draft.set(slotName, name)
		if scene == "edit-member-rename-review" {
			c.draft.set(slotModel, "gpt-6.1-terra")
			c.reopened = true
		}
	case "edit-member-changes", "edit-member-copy-only":
		c.draft.set(slotName, "worker-two")
		c.draft.set(slotModel, "gpt-6.1-terra")
		c.draft.set(slotEffort, "high")
		if scene == "edit-member-copy-only" {
			for index := range c.loaded.hosts {
				if c.loaded.hosts[index].Name == "tmux" {
					c.loaded.hosts[index].Argv = nil
				}
			}
		}
	case "edit-member-list":
		c.openList(slotModel)
	case "edit-member-kept":
		c.draft.set(slotName, "worker-two")
		c.reopened = true
	case "edit-member-pending":
		c.stage = memberStageLaunching
	case "edit-member-partial":
		c.stage, c.result = memberStageResult, "✓ Applied · Name: worker-two\n? Unknown · Runtime launch: no new container was observed.\n— Not run · Remaining steps. Close and refresh before reviewing again; nothing is retried automatically."
	case "edit-member-stale":
		app.references.agents = map[string]inventoryAgent{}
	case "edit-squad-changes":
		c.draft.set(slotName, "product-two")
		c.edit.enabled = !c.edit.enabled
		c.edit.after = tui.NewEditor("2h")
		c.edit.hidden = true
	case "edit-squad-invalid":
		c.edit.after = tui.NewEditor("later")
	case "edit-squad-after-list":
		c.openAfterList()
	}
	app.modal = true
	return app
}

// switchCase is switch_tool/tests/captures.rs case.
func switchCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	listed, _ := Decode([]byte(`{"identities":[{"id":"` + sceneMember + `","name":"worker","driverSupport":"full","runningDriver":"codex",
		"location":{"host":"tmux","session":"work","window":"old"},"resume":{"driver":"codex","session":"old-session","staleAtMs":null}}]}`))
	app.references = inventoryFromListed(listed.(*Object))
	app.openSwitchTool()
	c := app.switchTool
	if c == nil {
		t.Fatalf("%s: switch did not open: %v", scene, app.notice)
	}
	if scene != "switch-tool-loading" {
		document, _ := Decode([]byte(`{"version":1,"hosts":[{"host":"tmux","state":"builtin","launch":{"argv":["host","{session}","{command}"],"placeholders":["session","command"]}},{"host":"herdr","state":"ok","launch":null}]}`))
		hosts, problem := LaunchHosts(document)
		if problem != "" {
			t.Fatal(problem)
		}
		config := &Config{document: mustParseTOML(t, "")}
		app.finishedSwitchLoad(&launchLoaded{hosts: hosts, config: config, executable: "/tool/tmt", displayExecutable: "tmt", choices: map[string]launchChoices{}})
		c.fields[0] = tui.NewEditor("claude")
	}
	if scene == "switch-tool-copy-only" {
		Path(app.references.agents[sceneMember].parameters, "location").(*Object).Set("host", "herdr")
		c.source.observation.Get("location").(*Object).Set("host", "herdr")
	}
	c.tools = []string{"codex", "claude"}
	c.models["claude"] = []string{"opus", "sonnet"}
	if scene == "switch-tool-model" {
		c.fields[1], c.focus = tui.NewEditor("opus"), 1
	}
	switch scene {
	case "switch-tool-review", "switch-tool-reopened", "switch-tool-copy-only", "switch-tool-pending", "switch-tool-hidden-pending", "switch-tool-hidden-result":
		review, problem := newSwitchReview(*c.source, c.fields[0].String(), c.fields[1].String(), c.loaded)
		if problem != "" {
			t.Fatal(problem)
		}
		c.review, c.stage = review, switchReviewing
		if scene == "switch-tool-pending" || strings.HasPrefix(scene, "switch-tool-hidden-") {
			c.stage = switchPending
		}
	case "switch-tool-success":
		c.finish(switchSwitched, "worker is running claude in tmux / work.\nObserved model: opus\nName, UUID, notes and open requests stay.")
	case "switch-tool-refused":
		c.finish(switchRefused, "Host launch changed; review again.")
	case "switch-tool-unknown":
		c.finish(switchUnknown, "No same-UUID running-driver observation arrived within the observation window.\nCheck the old agent and destination before retrying. Nothing was automatically relaunched or closed.")
	case "switch-tool-stale":
		c.finish(switchChanged, "Selected member or session observation changed. Close and review again; nothing launched.")
	case "switch-tool-load-failed":
		c.finish(switchRefused, "Host templates unavailable. Close and reopen to retry.")
	}
	if strings.HasPrefix(scene, "switch-tool-hidden-") {
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
		if scene == "switch-tool-hidden-result" {
			app.finishedSwitch(switchSwitched, "worker is running claude in tmux / work.\nObserved model: opus")
		}
	}
	if scene == "switch-tool-reopened" {
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
		app.openSwitchTool()
	}
	app.modal = app.switchTool != nil && app.switchTool.shown
	return app
}

// offlineCase is offline_resume/scenes.rs capture_case.
func offlineCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	if !app.offlineResumeStart() {
		t.Fatal("the capture read starts once")
	}
	members := []capturedMember{{"11111111-1111-4111-8111-111111111111", "core-1", "resumable"},
		{"22222222-2222-4222-8222-222222222222", "night-1", "resumable"},
		{"33333333-3333-4333-8333-333333333333", "gui-2", "no_remembered_session"},
		{"44444444-4444-4444-8444-444444444444", "docs-1", "folder_missing"}}
	app.offlineResumeCaptured(members, nil)
	switch scene {
	case "offline-resume-pending":
		app.key(plainKey(tui.CharKey('a')))
		if _, _, ok := app.offlineResumeOffer(); !ok {
			t.Fatal("core-1 starts")
		}
	case "offline-resume-results":
		app.key(plainKey(tui.CharKey('a')))
		app.offlineResumeOffer()
		app.offlineResumeRelaunched(members[0].identity, relaunchResume, nil)
		app.offlineResumeOffer()
		app.offlineResumeRelaunched(members[1].identity, relaunchResume, newError("TERMINAL_RELAUNCH_REFUSED", "night-1 has no recorded folder in the built-in capture; nothing started"))
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
		app.key(plainKey(tui.CharKey('n')))
		app.offlineResumeOffer()
		app.offlineResumeRelaunched(members[2].identity, relaunchNew, nil)
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyUp}))
	}
	app.modal = true
	return app
}

type nullStream struct{}

func (nullStream) Input([]byte)                {}
func (nullStream) InputAt(uint32, []byte) bool { return true }
func (nullStream) Resize(ptyprotocol.Size)     {}
func (nullStream) Scroll(int) *programScreen   { return nil }
func (nullStream) Line(int) ([]vt100.Cell, bool) {
	return nil, false
}

// builtIn puts the selected member on the built-in host, so z frames it
// (terminal_tab/tab.rs tests::built_in).
func builtIn(app *boardApp) {
	row := app.snapshot().Rows[*app.workspace.Selected]
	Path(row, "pane", "location").(*Object).Set("host", builtInHost)
}

// frameProgram is a build with colours, a bold word, a wide character and
// the cursor on its sixth row. 你好 is wide-glyph test data, not UI text.
func frameProgram() *programScreen {
	screen := tui.NewTerminalScreen(48, 8)
	screen.Feed([]byte("\x1b[1m$ cargo test\x1b[0m\r\n\x1b[32m   Compiling\x1b[0m tmt-ops v0.1.0\r\n\x1b[33mwarning\x1b[0m: 你好 \x1b[31merror[E0308]\x1b[0m\r\n\x1b[7m running 3 tests \x1b[0m\r\ntest a ... \x1b[32mok\x1b[0m\r\n$ "))
	return &programScreen{TerminalFrame: screen.Frame()}
}

// frameCase is terminal_tab/scenes.rs capture_case.
func frameCase(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	builtIn(app)
	app.view.home.workspace.SquadLooks = nil
	if scene == "frame-members-menu" {
		roster := &app.view.home.workspace.Roster
		for n, each := range []struct {
			name    string
			phase   Phase
			waiting bool
			state   *string
		}{{"reviewer", PhaseWorking, true, nil}, {"builder", PhaseWorking, false, ptr("blocked")}, {"planner", PhaseIdle, false, nil}, {"scribe", PhaseEnded, false, nil}} {
			id := "44444444-4444-4444-8444-44444444440" + itoa(n+1)
			roster.Members[id] = &OpsMember{ID: id, Name: each.name, State: each.state, Waiting: each.waiting, Presence: ptr(true), Activity: ObservedActivity{Phase: each.phase}}
			squad := &roster.Squads[0]
			squad.Members = append(squad.Members, id)
			squad.MemberStates[id] = OpsMembershipState{State: each.state, Waiting: each.waiting}
		}
	}
	app.terminal.connect = func(uint64, streamAddress) terminalStream { return nullStream{} }
	app.focus = 0
	app.openMemberFrame(sceneMember)
	term := memberTerm{paused: scene == "frame-paused", shell: scene == "frame-shell"}
	if scene == "frame-ended" || scene == "frame-ended-dismissed" {
		term.ended = ptr("exit 101")
	}
	app.applyTerminalLocated(sceneMember, located{kind: locatedStream, address: streamAddress{socket: "/nonexistent/tmt-terminal/oracle.sock", pane: "oracle"}, term: term})
	if !app.terminalSync() {
		t.Fatal("the frame opens its stream")
	}
	switch scene {
	case "frame-connecting":
	case "frame-reconnecting":
		app.terminal.apply(1, streamEvent{kind: "screen", screen: frameProgram()})
		app.terminal.apply(1, streamEvent{kind: "connecting", attempt: 2})
	default:
		app.terminal.apply(1, streamEvent{kind: "screen", screen: frameProgram()})
	}
	switch scene {
	case "frame-ended-dismissed":
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	case "frame-session-menu":
		menu := menuSession
		app.terminal.setMenu(&menu)
	case "frame-members-menu":
		app.frameAct(frameHit{kind: hitMenu, menu: menuMembers})
	case "frame-checklist-menu":
		admitEmptyNotes(app)
		key, ok := app.framedChecklistKey()
		if !ok {
			t.Fatal("the framed member's list")
		}
		now := time.Now()
		task, _ := app.notes.offer(&key, now)
		var items []ChecklistItemView
		for index, item := range []struct {
			title string
			done  bool
		}{{"Fix the startup test", false}, {"Review the lifecycle cleanup", false}, {"Answer the Digest question", false}, {"Rebase on main", true}, {"Record the oracle", true}} {
			view := notesView(index+1, nil, item.done, false)
			view.Item.Content.Title = item.title
			items = append(items, view)
		}
		app.notes.finished(notesCompleted{key: task.key, epoch: task.epoch, kind: notesRead, preview: notesPreviewOf(items)}, now)
		app.frameAct(frameHit{kind: hitMenu, menu: menuChecklist})
	}
	return app
}

func listedTerminalAt(n int, busy bool) listedTerminal {
	hex := strings.Repeat(fmt.Sprintf("%02x", n), 16)
	listed := listedTerminal{id: "term_" + hex, socket: "/nonexistent/tmt-terminal/term_" + itoa(n) + ".sock", busy: busy, createdMS: uint64(n), shell: ptr("zsh")}
	if busy {
		listed.program = ptr("cargo")
	}
	return listed
}

func terminalScreenOf(text string) *programScreen {
	screen := tui.NewTerminalScreen(62, 12)
	screen.Feed([]byte(text))
	return &programScreen{TerminalFrame: screen.Frame()}
}

// terminalsCase is member_terminals/scenes.rs capture_case.
func terminalsCase(t *testing.T, scene string, look Look, size [2]uint16) *boardApp {
	app := sceneBoard(t, look)
	builtIn(app)
	member := *app.workspace.Selected
	app.view.home.workspace.SquadLooks = nil
	Path(app.snapshot().Rows[member], "pane").(*Object).Set("cwd", "/work/core-ops-spinner")
	app.terminal.connect = func(uint64, streamAddress) terminalStream { return nullStream{} }
	app.focus = 0
	app.terminals.listed(sceneMember, terminalList{terminals: []listedTerminal{listedTerminalAt(1, false), listedTerminalAt(2, true)}}, 0)
	if scene == "terminals-row-roles" {
		app.terminals.listed(sceneMember, terminalList{terminals: []listedTerminal{listedTerminalAt(1, false)}}, 0)
	}
	pick := 1
	if scene == "terminals-close-confirm" {
		pick = 2
	}
	target, _ := terminalTarget(member, listedTerminalAt(pick, false).id)
	app.workspace.Selected = &target
	if _, row := app.selectedTerminal(); row == nil {
		t.Fatal("the terminal row is selected")
	}
	if !app.terminalSync() {
		t.Fatal("the selected terminal's stream opens")
	}
	shell := "\x1b[36mcore-ops-spinner\x1b[0m \u276f git status\r\nOn branch fix/spinner\r\n\x1b[31m        modified:   src/board/header/spinner.rs\x1b[0m\r\n\x1b[36mcore-ops-spinner\x1b[0m \u276f cargo test -p tmt-ops header::spinner\r\n\x1b[32m    Finished\x1b[0m `test` profile [unoptimized] in 8.41s\r\ntest result: \x1b[32mok\x1b[0m. 12 passed; 0 failed\r\n\x1b[36mcore-ops-spinner\x1b[0m \u276f "
	if scene != "terminals-close-confirm" {
		app.terminal.apply(1, streamEvent{kind: "screen", screen: terminalScreenOf(shell)})
		if scene == "terminals-panel-switching" {
			target, _ := terminalTarget(member, listedTerminalAt(2, true).id)
			app.workspace.Selected = &target
			if !app.terminalSync() {
				t.Fatal("Terminal 2 replaces the old stream")
			}
		}
		if scene == "terminals-panel-focused" {
			app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
		}
	} else {
		app.terminal.apply(1, streamEvent{kind: "screen", screen: terminalScreenOf("\x1b[36mcore-ops-spinner\x1b[0m \u276f cargo build -p tmt-ops\r\n\x1b[32m   Compiling\x1b[0m tmt-tui v0.42.0\r\n\x1b[32m   Compiling\x1b[0m tmt-ops v0.42.0\r\n\x1b[36m    Building\x1b[0m [=======>   ] 371/398: tmt-ops")})
		app.key(plainKey(tui.CharKey('x')))
		app.modal = true
	}
	if scene == "terminals-panel-selected" {
		dragOverBranch(t, app, size)
	}
	return app
}

// dragOverBranch drags over the painted "On branch", as the native capture_at does.
func dragOverBranch(t *testing.T, app *boardApp, size [2]uint16) {
	t.Helper()
	{
		buffer := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
		app.renderFrame(buffer)
		x, y, found := uint16(0), uint16(0), false
		for row := uint16(0); row < size[1] && !found; row++ {
			for column := uint16(0); column < size[0] && !found; column++ {
				text := ""
				for at := column; at < size[0]; at++ {
					text += buffer.At(at, row).Symbol
				}
				x, y, found = column, row, strings.HasPrefix(text, "On branch")
			}
		}
		if !found {
			t.Fatal("terminal fixture has a visible branch line")
		}
		for _, step := range []struct {
			kind   tui.MouseEventKind
			column uint16
		}{{tui.MouseDown, x}, {tui.MouseDrag, x + 9}, {tui.MouseUp, x + 9}} {
			app.mouse(tui.MouseEvent{Kind: step.kind, Button: tui.MouseLeft, Column: step.column, Row: y})
		}
	}
}

func TestChartProjectionSurvivesScrollAndInspection(t *testing.T) {
	a := chartCase(t, "usage-middle", boardLooks()[0].look, 160)
	overview := a.sparkRows(nil)
	if len(overview.rows) == 0 || overview.buckets <= a.chart.viewport {
		t.Fatal("expected a scrollable provider chart")
	}
	first := overview.rows[0]
	a.chart.scroll(overview.buckets, 2)
	frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 51))
	a.renderFrame(frame)
	again := a.sparkRows(nil)
	if &overview.rows[0] != &again.rows[0] || len(again.rows[0].values) != overview.buckets || first.providerStyle != again.rows[0].providerStyle {
		t.Fatal("viewport paint replaced or mutated the full series")
	}
	bucket := &a.chart.observed.buckets[0]
	inspected := a.sparkRows(bucket)
	if &inspected.rows[0] == &again.rows[0] || &a.sparkRows(nil).rows[0] != &again.rows[0] {
		t.Fatal("inspection must leave the shared overview intact")
	}
	a.chart.restoreControls(5, 0)
	a.refreshChart(a.nowMS)
	if short := a.sparkRows(nil); short.buckets == overview.buckets {
		t.Fatal("range change kept the previous grid")
	}
}

func TestChartHeaderLayoutReuse(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.screen = tui.NewRect(0, 0, 160, 40)
	header := func(x uint16) *tui.Buffer {
		b := tui.EmptyBuffer(a.screen)
		a.chartHeader(b, tui.NewRect(x, 2, 120, 1), "Usage")
		return b
	}
	a.chart.selection.rangeMinutes = 5
	if !bufferContains(header(0), "Range 5m") {
		t.Fatal("missing 5m control")
	}
	old := a.chart.controlHits["range"]
	cells := a.chart.controls.cells
	if len(cells) == 0 || old.IsEmpty() {
		t.Fatal("missing header geometry")
	}
	header(4)
	moved := a.chart.controlHits["range"]
	if moved.X != old.X+4 || &cells[0] != &a.chart.controls.cells[0] {
		t.Fatal("relative layout or absolute hits lost on move")
	}
	a.chart.selection.rangeMinutes = 60
	if !bufferContains(header(4), "Range 1h") {
		t.Fatal("equal-width range edit retained stale text")
	}
}
