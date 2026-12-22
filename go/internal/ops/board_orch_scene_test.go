package ops

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// orchestration/tests.rs captures: a real-shaped squad at Wed 23:00
// Asia/Tokyo; night members follow Shift B, one route is allowed once, one
// pair is held, and both verdicts appear.

const (
	orchHour       = uint64(3_600_000)
	orchDay        = 24 * orchHour
	orchWed23      = uint64(1_794_405_600_000)
	orchWed00      = orchWed23 - 23*orchHour
	orchNightStart = uint64(1_794_402_000_000)
	orchNightEnd   = uint64(1_794_430_800_000)
	orchNight      = "20000000-0000-4000-8000-000000000011"
	orchQuiet      = "20000000-0000-4000-8000-000000000012"
	orchJobRoom    = "40000000-0000-4000-8000-000000000001"
)

var orchRoster = [][2]string{
	{"tmt-tui-lead", "awake"}, {"core-ops-2", "awake"}, {"core-1", "low"}, {"remote-3", "awake"},
	{"remote-4", "focus"}, {"gui-1", "sleep"}, {"night-1", "awake"}, {"night-2", "awake"},
	{"design-2", "low"}, {"colab-1", "sleep"}, {"infra-1", "awake"}, {"tmt-qa-long-member-name", "focus"},
}

func orchRosterID(index int) string { return fmt.Sprintf("10000000-0000-4000-8000-%012d", index+101) }

func orchBaseSource() *Object {
	return Obj("kind", "base", "planId", nil, "identityId", nil, "revision", Num(1), "slot", nil, "defaulted", false)
}

func orchJob(t *testing.T, number int, owner *string, title, schedule string) *Object {
	t.Helper()
	parsed, err := ParseScheduleText(schedule, "Asia/Tokyo", 0)
	if err != nil {
		t.Fatal(err.Message)
	}
	state := "no_owner"
	var name any
	if owner != nil {
		state, name = "on", *owner
	}
	return Obj("jobId", fmt.Sprintf("30000000-0000-4000-8000-%012d", number), "displayId", fmt.Sprintf("j%d", number),
		"revision", Num(2), "legacy", Obj("roomId", orchJobRoom, "cronId", Num(number)),
		"target", Obj("squadRoomId", orchJobRoom, "identityId", name, "identityName", name),
		"title", title, "messagePreview", title+": list open PRs, oldest first.",
		"schedule", parsed.Document(), "state", state, "manualPause", nil, "heldSlot", nil, "routine", nil,
		"nextRunAtMs", nil, "lastRun", nil, "recentRuns", []any{})
}

func orchRosterJobs(t *testing.T) *Object {
	owner := func(index int) *string { return &orchRoster[index][0] }
	hold := func(row *Object, kind string, plan any, until uint64) {
		row.Set("state", "held")
		row.Set("routine", Obj("value", "hold", "source", Obj("kind", kind, "planId", plan, "identityId", nil,
			"revision", Num(2), "slot", Obj("startMs", Num(orchWed23-orchHour), "endMs", Num(until)), "defaulted", false)))
	}
	j1 := orchJob(t, 1, owner(2), "Queue review", "every 30m")
	hold(j1, "plan", orchQuiet, orchWed00+32*orchHour)
	j1.Set("nextRunAtMs", Num(orchWed23+orchHour/2))
	j1.Set("lastRun", Obj("recordedAtMs", Num(orchWed23-90*60_000), "acceptance", "queued"))
	run := func(minutes uint64, acceptance string) any {
		at := orchWed23 - minutes*60_000
		return Obj("id", fmt.Sprintf("r%d", minutes), "slotMs", Num(at), "recordedAtMs", Num(at), "acceptance", acceptance)
	}
	j1.Set("recentRuns", []any{run(90, "queued"), run(120, "route_restricted"), run(150, "held_for_person"), run(180, "recipient_unavailable"), run(210, "queued")})
	j2 := orchJob(t, 2, owner(5), "UI check", "every 1h")
	hold(j2, "focus", nil, orchWed23+2*orchHour)
	j2.Set("nextRunAtMs", Num(orchWed23))
	j3 := orchJob(t, 3, owner(6), "Night review", "every 1h")
	j3.Set("nextRunAtMs", Num(orchWed23+orchHour))
	j4 := orchJob(t, 4, owner(7), "Queue check", "every 1h")
	j4.Set("nextRunAtMs", Num(orchWed23+orchHour/2))
	j5 := orchJob(t, 5, owner(6), "Archive review", "daily 23:30")
	j5.Set("state", "paused")
	j5.Set("manualPause", Obj("by", orchRosterID(0), "atMs", Num(orchWed23-orchDay)))
	j6 := orchJob(t, 6, owner(0), "Status check", "weekdays 09:00")
	j6.Set("nextRunAtMs", Num(orchWed00+33*orchHour))
	j7 := orchJob(t, 7, nil, "Old digest", "daily 07:00")
	j8 := orchJob(t, 8, owner(10), "Weekly report", "weekdays 10:00")
	j8.Set("legacy", nil)
	j8.Set("nextRunAtMs", Num(orchWed00+34*orchHour))
	rows := []any{j1, j2, j3, j4, j5, j6, j7, j8}
	for index, row := range rows {
		target := Path(row, "target").(*Object)
		if name, ok := Str(target.Get("identityName")); ok {
			for at, member := range orchRoster {
				if member[0] == name {
					target.Set("identityId", orchRosterID(at))
				}
			}
		}
		row.(*Object).Set("revision", Num(index+3))
	}
	return Obj("schemaVersion", Num(1), "observedAtMs", Num(orchWed23), "configurationRevision", Num(9), "jobs", rows,
		"nextCursor", nil, "historyCoverage", "recorded_only")
}

func orchRosterAPI(t *testing.T) orchAPI {
	return func(operation string, input any) (any, *SquadError) {
		at, ok := U64(Path(input, "atMs"))
		if !ok || at <= 1000 {
			at = orchWed23
		}
		days, ok := U64(Path(input, "rangeDays"))
		if !ok {
			days = 1
		}
		end := orchWed00 + days*orchDay
		var timeline []any
		for day := uint64(0); day <= days; day++ {
			start := orchWed00 + day*orchDay
			from, to, plans := start-2*orchHour, start+6*orchHour, []any{orchNight, orchQuiet}
			if day%7 == 3 || day%7 == 4 {
				from, to, plans = start, start+orchDay, []any{orchQuiet}
			}
			from, to = max(from, orchWed00), min(to, end)
			if from < to {
				timeline = append(timeline, Obj("startMs", Num(from), "endMs", Num(to), "planIds", plans))
			}
		}
		night := func() *Object {
			return Obj("kind", "plan", "planId", orchNight, "identityId", nil, "revision", Num(4),
				"slot", Obj("startMs", Num(orchNightStart), "endMs", Num(orchNightEnd)), "defaulted", false)
		}
		field := func(value any, fromPlan bool) *Object {
			source := orchBaseSource()
			if fromPlan {
				source = night()
			}
			return Obj("value", value, "source", source)
		}
		var members []any
		for index, entry := range orchRoster {
			name, state := entry[0], entry[1]
			onNight := strings.HasPrefix(name, "night")
			mode := [](*Object){Obj("mode", "batch", "intervalMs", Num(1800000)), Obj("mode", "direct"), Obj("mode", "urgent")}[index%3]
			receiving := field(mode, onNight)
			receiving.Set("available", true)
			plans, next := []any{orchQuiet}, any(nil)
			sending := "anyone"
			if onNight {
				plans, next, sending = []any{orchNight, orchQuiet}, Num(orchNightEnd), "leads"
			}
			members = append(members, Obj("identityId", orchRosterID(index), "name", name, "activePlans", plans,
				"nextChangeAtMs", next, "jobs", nil, "effective", Obj("state", field(state, onNight), "receiving", receiving,
					"sending", field(sending, onNight), "routine", field("run", false), "talkLimit", field(Num(20), false))))
		}
		view, _ := Str(Path(input, "view"))
		switch {
		case operation == "capabilities":
			return Obj("operations", []any{"orchestration.read", "orchestration.write"}), nil
		case view == "routes":
			var routes []any
			for from, f := range orchRoster {
				for to, t := range orchRoster {
					if from == to {
						continue
					}
					verdict, source := "allowed", orchBaseSource()
					switch {
					case strings.HasPrefix(f[0], "night") && to != 0:
						if f[0] == "night-1" && t[0] == "gui-1" {
							source = Obj("kind", "grant", "grantUntilMs", Num(orchNightEnd))
						} else {
							verdict, source = "blocked", night()
						}
					case f[0] == "core-ops-2" && t[0] == "core-1":
						verdict = "needs_person"
					}
					routes = append(routes, Obj("from", orchRosterID(from), "fromName", f[0], "to", orchRosterID(to), "toName", t[0], "verdict", verdict, "source", source))
				}
			}
			return Obj("routes", routes, "nextAfter", nil), nil
		case view == "jobs":
			return orchRosterJobs(t), nil
		case view == "talks":
			member := func(index int) *Object {
				return Obj("identityId", orchRosterID(index), "name", orchRoster[index][0], "talkLimit", Obj("value", Num(20), "source", orchBaseSource()))
			}
			return Obj("pairs", []any{
				Obj("members", []any{member(1), member(2)}, "count", Num(20), "limit", Num(20), "lastAtMs", Num(orchWed23-60_000),
					"windowStartMs", Num(orchNightStart), "state", "held", "heldCount", Num(1), "held", []any{}),
				Obj("members", []any{member(3), member(4)}, "count", Num(7), "limit", Num(20), "lastAtMs", Num(orchWed23-240_000),
					"windowStartMs", Num(orchNightStart), "state", "open", "heldCount", Num(0), "held", []any{}),
			}), nil
		}
		return Obj("schemaVersion", Num(1), "configurationRevision", Num(9), "receivingRevision", Num(3),
			"observedAtMs", Num(orchWed23), "atMs", Num(at), "timeZone", "Asia/Tokyo",
			"range", Obj("startMs", Num(orchWed00), "endMs", Num(end)),
			"plans", []any{
				Obj("id", orchNight, "name", "Shift B · Night", "revision", Num(4), "fields", Obj("state", "awake", "sending", "leads"),
					"schedule", Obj("kind", "weekly", "anchorDate", "2026-11-02", "intervalWeeks", Num(1), "weekdays", []any{Num(1), Num(2), Num(3), Num(4), Num(5)},
						"start", "22:00", "end", "06:00", "allDay", false),
					"targets", []any{Obj("kind", "pattern", "pattern", "night-*")}, "members", []any{}, "enabled", true, "priority", Num(20)),
				Obj("id", orchQuiet, "name", "Quiet hours", "revision", Num(2), "fields", Obj("state", "low"),
					"schedule", Obj("kind", "daily", "start", "22:00", "end", "08:00", "allDay", false),
					"targets", []any{Obj("kind", "all")}, "members", []any{}, "enabled", true, "priority", Num(10)),
			},
			"members", members, "timeline", timeline), nil
	}
}

// orchCase is tests.rs case: the Activity tab over idle-alert-overview,
// with the query at 1000 (the fixture stands in for now).
func orchCase(t *testing.T, look Look) *boardApp {
	app := sceneCase(t, "idle-alert-overview", look)
	app.selectTab(TabActivity)
	app.orch = newOrchState(1000)
	return app
}

// orchRouteCase is tests.rs route_case.
func orchRouteCase(t *testing.T, scene string, look Look) *boardApp {
	app := orchCase(t, look)
	app.orch.section = sectionMatrix
	api := orchRosterAPI(t)
	if scene != "activity-matrix-loading" {
		read := app.orch.read()
		observation := read.readWith(func(operation string, input any) (any, *SquadError) {
			value, err := api(operation, input)
			view, _ := Str(Path(input, "view"))
			if view == "overview" && scene == "activity-matrix-single" {
				object := value.(*Object)
				object.Set("members", object.Get("members").([]any)[:1])
			}
			if view == "talks" {
				value.(*Object).Set("leads", []any{
					Obj("identityId", orchRosterID(0), "name", orchRoster[0][0], "retired", false),
					Obj("identityId", orchRosterID(3), "name", orchRoster[3][0], "retired", false),
				})
			}
			return value, err
		})
		app.orch.apply(read, observation)
	}
	position := func(name string) int {
		for index, member := range orchRoster {
			if member[0] == name {
				return index
			}
		}
		t.Fatalf("no roster member %s", name)
		return 0
	}
	from, to := orchRoster[0][0], orchRoster[1][0]
	switch scene {
	case "activity-matrix-restricted", "activity-matrix-allow":
		from, to = "night-1", "remote-4"
	case "activity-matrix-granted", "activity-matrix-allowed":
		from, to = "night-1", "gui-1"
	case "activity-matrix-held", "activity-matrix-limit":
		from, to = orchRoster[1][0], orchRoster[2][0]
	}
	selected, target := orchRosterID(position(from)), orchRosterID(position(to))
	app.orch.selected, app.orch.target = &selected, &target
	switch scene {
	case "activity-matrix-header":
		app.orch.matrix.header = matrixHeaderRecipient
	case "activity-matrix-unavailable":
		app.orch.apply(app.orch.read(), orchObservation{kind: orchFailed, failure: "Core unavailable."})
	case "activity-matrix-large":
		read := app.orch.read()
		if observation := read.readWith(api); observation.kind == orchReady {
			document := observation.snapshot.document
			template := document.members[0]
			for index := range 40 {
				member := template
				member.identityID, member.name = orchRosterID(80+index), fmt.Sprintf("agent-%02d", index)
				document.members = append(document.members, member)
			}
			app.orch.apply(read, observation)
			target := orchRosterID(117)
			app.orch.target = &target
		}
	case "activity-matrix-leads":
		app.orch.matrix.scope = &orchMatrixScope{leads: true}
	case "activity-matrix-layer":
		plan := orchNight
		app.orch.planSelection = &plan
	}
	return app
}

// matrixRegion is the matrix area's text, one string per row, from the
// painted buffer or the recorded frame's lines.
func matrixRegion(lines []string, area tui.Rect) []string {
	var region []string
	for y := area.Y; y < area.Y+area.Height && int(y) < len(lines); y++ {
		cells := []rune(lines[y])
		end := min(int(area.X+area.Width), len(cells))
		start := min(int(area.X), end)
		region = append(region, string(cells[start:end]))
	}
	return region
}

// The matrix paints Core's verdicts as recorded, compared over its own
// area until the Digest band and Agents painters join the frame.
func TestActivityMatrixMatchesTheNativeBoardInItsArea(t *testing.T) {
	oracle, err := loadBoardOracle()
	if err != nil {
		t.Fatal(err)
	}
	for _, scene := range []string{"activity-matrix", "activity-matrix-restricted", "activity-matrix-granted", "activity-matrix-held",
		"activity-matrix-layer", "activity-matrix-header", "activity-matrix-loading", "activity-matrix-unavailable",
		"activity-matrix-single", "activity-matrix-large", "activity-matrix-leads"} {
		for _, size := range [][2]uint16{{160, 36}, {240, 36}, {100, 36}} {
			look := boardLooks()[0].look
			want, ok := oracle.frames[oracleKey(scene, "tmt", size[0], size[1])]
			if !ok {
				continue
			}
			app := orchRouteCase(t, scene, look)
			buffer := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
			app.screen = buffer.Area
			app.renderFrame(buffer)
			lines, _ := encodeFrame(buffer)
			layout := app.activityLayout(app.workspaceBody(buffer.Area))
			for _, region := range []struct {
				name string
				area tui.Rect
			}{{"matrix", layout.matrix}, {"context", layout.context}, {"deck", layout.deck}, {"timeline", layout.timeline}} {
				got, recorded := matrixRegion(lines, region.area), matrixRegion(want.Lines, region.area)
				for row := range recorded {
					if got[row] != recorded[row] {
						t.Errorf("%s %dx%d %s row %d:\n got %q\nwant %q", scene, size[0], size[1], region.name, row, got[row], recorded[row])
						break
					}
				}
			}
		}
	}
}

const orchDayShift = "20000000-0000-4000-8000-000000000013"

// orchFixtureCase is tests.rs case for the orchestration fixtures the
// Activity scenes draw.
func orchFixtureCase(t *testing.T, fixture string, look Look) *boardApp {
	app := orchCase(t, look)
	if fixture == "orchestration-loading" {
		return app
	}
	api := orchRosterAPI(t)
	if fixture == "orchestration-plans" {
		roster := api
		api = func(operation string, input any) (any, *SquadError) {
			value, err := roster(operation, input)
			if view, _ := Str(Path(input, "view")); operation == "orchestration.read" && view == "overview" {
				object := value.(*Object)
				object.Set("plans", append(object.Get("plans").([]any), Obj("id", orchDayShift, "name", "Shift A · Day", "revision", Num(1),
					"fields", Obj("state", "awake"),
					"schedule", Obj("kind", "weekly", "anchorDate", "2026-11-02", "intervalWeeks", Num(2), "weekdays", []any{Num(1), Num(3)},
						"start", "09:00", "end", "18:00", "allDay", false),
					"targets", []any{Obj("kind", "identity", "id", orchRosterID(2)), Obj("kind", "identity", "id", orchRosterID(5))},
					"members", []any{}, "enabled", false, "priority", Num(5))))
			}
			return value, err
		}
	}
	read := app.orch.read()
	app.orch.apply(read, read.readWith(api))
	switch fixture {
	case "orchestration-roster", "orchestration-why":
		// Selection away from the first row and column.
		selected, target := orchRosterID(6), orchRosterID(4)
		app.orch.selected, app.orch.target = &selected, &target
	case "orchestration-plans":
		app.orch.section, app.orch.deck = sectionDeck, deckRules
	case "orchestration-jobs":
		job, selected := "30000000-0000-4000-8000-000000000001", orchRosterID(6)
		app.orch.section, app.orch.deck = sectionDeck, deckJobs
		app.orch.job, app.orch.selected = &job, &selected
	}
	return app
}

// The Activity scenes' matrix, card and deck match the native frames over
// their own areas.
func TestActivityScenesMatchTheNativeBoardInTheirAreas(t *testing.T) {
	oracle, err := loadBoardOracle()
	if err != nil {
		t.Fatal(err)
	}
	for _, scene := range [][2]string{{"activity-loading", "orchestration-loading"}, {"activity-overview", "orchestration-roster"},
		{"activity-jobs", "orchestration-jobs"}, {"activity-cell-selected", "orchestration-roster"}, {"activity-rule-selected", "orchestration-plans"}} {
		for _, entry := range boardLooks() {
			for _, width := range []uint16{240, 160, 100} {
				want, ok := oracle.frames[oracleKey(scene[0], entry.name, width, 36)]
				if !ok {
					t.Fatalf("no recorded %s %s %d", scene[0], entry.name, width)
				}
				app := orchFixtureCase(t, scene[1], entry.look)
				switch scene[0] {
				case "activity-cell-selected":
					app.orch.section = sectionMatrix
				case "activity-rule-selected":
					orchShareNightIDs(t, app)
				}
				buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				app.screen = buffer.Area
				app.renderFrame(buffer)
				lines, _ := encodeFrame(buffer)
				layout := app.activityLayout(app.workspaceBody(buffer.Area))
				for _, region := range []struct {
					name string
					area tui.Rect
				}{{"matrix", layout.matrix}, {"context", layout.context}, {"deck", layout.deck}, {"timeline", layout.timeline}} {
					got, recorded := matrixRegion(lines, region.area), matrixRegion(want.Lines, region.area)
					for row := range recorded {
						if got[row] != recorded[row] {
							t.Errorf("%s %s %d %s row %d:\n got %q\nwant %q", scene[0], entry.name, width, region.name, row, got[row], recorded[row])
							break
						}
					}
				}
			}
		}
	}
}

// orchShareNightIDs is tests.rs share_night_ids: the Agents fixture's
// night-1, and a night-2 cloned from it, under the orchestration roster's
// ids, so marks keyed by identity show in the Agents list too.
func orchShareNightIDs(t *testing.T, app *boardApp) {
	workspace := &app.view.home.workspace
	var old string
	for id, member := range workspace.Roster.Members {
		if member.Name == "night-1" {
			old = id
		}
	}
	if old == "" {
		t.Fatal("the Agents fixture has night-1")
	}
	night := *workspace.Roster.Members[old]
	delete(workspace.Roster.Members, old)
	ids := [][2]string{{orchRosterID(6), "night-1"}, {orchRosterID(7), "night-2"}}
	for _, entry := range ids {
		member := night
		member.ID, member.Name = entry[0], entry[1]
		workspace.Roster.Members[entry[0]] = &member
	}
	for index := range workspace.Roster.Squads {
		squad := &workspace.Roster.Squads[index]
		at := -1
		for i, member := range squad.Members {
			if member == old {
				at = i
			}
		}
		if at < 0 {
			continue
		}
		squad.Members = append(squad.Members[:at], squad.Members[at+1:]...)
		state, held := squad.MemberStates[old]
		delete(squad.MemberStates, old)
		for _, entry := range ids {
			squad.Members = append(squad.Members, entry[0])
			if held {
				squad.MemberStates[entry[0]] = state
			}
		}
	}
	for target, row := range workspace.Rows {
		if target.Kind != TargetMember || target.Identity != old {
			continue
		}
		delete(workspace.Rows, target)
		for _, entry := range ids {
			next := row.Clone()
			next.Set("id", entry[0]).Set("name", entry[1])
			moved := target
			moved.Identity = entry[0]
			workspace.Rows[moved] = next
		}
	}
	workspace.ShellCounts = workspace.Roster.counts(nil)
}

// The Activity read goes on the read lane once per distinct read: a moved
// cursor asks again, an unchanged one does not.
func TestActivityReadIsAskedOncePerCursor(t *testing.T) {
	app := orchCase(t, boardLooks()[0].look)
	now := time.UnixMilli(1000)
	if _, ok := app.orchReadJob(now); !ok {
		t.Fatal("Activity asks its read")
	}
	if _, ok := app.orchReadJob(now); ok {
		t.Fatal("the same read is not asked twice")
	}
	cursor := uint64(7)
	app.orch.cursor = &cursor
	if _, ok := app.orchReadJob(now); !ok {
		t.Fatal("a moved cursor asks again")
	}
	app.tab = TabAgents
	app.orch.cursor = nil
	if _, ok := app.orchReadJob(now); ok {
		t.Fatal("Agents asks no Activity read")
	}
}

// Matrix arrows stop at every edge, the headers sit past the first row
// and column, and Esc hands focus back to Agents (activity_tab.rs
// keyboard_walk_matrix_arrows_stop_at_every_edge_and_esc_returns_to_agents).
func TestActivityMatrixArrowsStopAtEveryEdge(t *testing.T) {
	for _, size := range [][2]uint16{{250, 50}, {160, 40}, {100, 40}} {
		app := orchRouteCase(t, "activity-matrix", boardLooks()[0].look)
		paint := func() {
			buffer := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
			app.screen = buffer.Area
			app.renderFrame(buffer)
		}
		paint()
		at := func() [3]any {
			from, to := app.matrixSelected()
			return [3]any{from.identityID, to.identityID, app.orch.matrix.header}
		}
		for _, step := range []struct {
			code   tui.KeyCodeKind
			header orchHeader
		}{{tui.KeyRight, matrixHeaderNone}, {tui.KeyDown, matrixHeaderNone}, {tui.KeyLeft, matrixHeaderSender}} {
			for range 30 {
				pressKey(app, step.code, 0)
				paint()
			}
			end := at()
			if end[2] != step.header {
				t.Fatalf("%v %v: header %v", size, step.code, end[2])
			}
			pressKey(app, step.code, 0)
			if at() != end || app.orch.section != sectionMatrix {
				t.Fatalf("%v %v stops at the edge", size, step.code)
			}
		}
		pressKey(app, tui.KeyEsc, 0)
		if app.orch.section != sectionAgents {
			t.Fatalf("%v: Esc returns to Agents", size)
		}
	}
}

// Tab and the bracket keys share the full visible page ring.
func TestActivityTabAndDeckWrapVisiblePages(t *testing.T) {
	app := orchFixtureCase(t, "orchestration-roster", boardLooks()[0].look)
	buffer := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 40))
	app.screen = buffer.Area
	app.renderFrame(buffer)
	drawn := app.activityFocusable()
	var seen []orchSection
	for range drawn {
		seen = append(seen, app.orch.section)
		pressKey(app, tui.KeyTab, 0)
	}
	if app.orch.section != seen[0] {
		t.Fatalf("Tab wraps: %v", seen)
	}
	for _, dir := range []int{-1, 1} {
		key := ']'
		if dir < 0 {
			key = '['
		}
		for i := 1; i <= len(drawn); i++ {
			app.key(plainKey(tui.CharKey(key)))
			app.renderFrame(buffer)
			want := drawn[(len(drawn)+dir*i)%len(drawn)]
			if !want.current(&app.orch) {
				t.Fatalf("%c step %d: want %s, got %v/%v", key, i, want.title, app.orch.section, app.orch.deck)
			}
		}
	}

}

// orchestration/write.rs tests: a confirm shows Core's own effect.
func TestOrchestrationPreviewLinesSayCoresEffect(t *testing.T) {
	lines := orchPreviewLines(Obj("mutation", Obj("kind", "talks.resume"), "releases", Num(1), "held", []any{Obj(), Obj()}), func(id string) string { return id })
	if lines[0] != "Releases 1 of 2 held messages." || lines[1] != "Expired held messages stay unsent." {
		t.Fatalf("resume: %q", lines)
	}
	member := func(mode *Object) any {
		return Obj("identityId", "a", "effective", Obj("receiving", Obj("value", mode)))
	}
	lines = orchPreviewLines(Obj("mutation", Obj("kind", "plan.set"),
		"before", Obj("members", []any{member(Obj("mode", "direct"))}),
		"after", Obj("members", []any{member(Obj("mode", "batch", "intervalMs", Num(300000)))}),
		"changes", []any{Obj("identityId", "a", "fields", []any{"receiving"})}), func(string) string { return "worker" })
	if lines[0] != "Affects 1 agent" || lines[1] != "worker · receiving: direct → batch 5m" {
		t.Fatalf("plan: %q", lines)
	}
	lines = orchPreviewLines(Obj("mutation", Obj("kind", "focus.set"), "changes", []any{Obj("identityId", "a", "fields", []any{"state", "receiving"})}),
		func(id string) string { return "name-" + id })
	if lines[0] != "name-a · state, receiving" {
		t.Fatalf("policy: %q", lines)
	}
}

// a on a restricted cell offers the allowance menu; on an allowed one it
// asks for a restricted route.
func TestMatrixAllowOffersARestrictedRoute(t *testing.T) {
	app := orchRouteCase(t, "activity-matrix-restricted", boardLooks()[0].look)
	app.matrixAllow()
	if app.menu == nil || !strings.HasPrefix(app.menu.title, "Allow night-1 → remote-4") || len(app.menu.entries) < 2 {
		t.Fatalf("the allowance menu: %+v", app.menu)
	}
	app = orchRouteCase(t, "activity-matrix", boardLooks()[0].look)
	app.matrixAllow()
	if app.menu != nil || app.notice == nil || app.notice.text != "Select a restricted route." {
		t.Fatalf("an allowed cell: %+v", app.notice)
	}
}

// activity-why-resolved: w on the night-1 → core-1 cell shows core-1's
// recorded decisions with the plan behind each.
func TestActivityWhyMatchesTheNativeBoardInItsDialog(t *testing.T) {
	oracle, err := loadBoardOracle()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range boardLooks() {
		for _, width := range []uint16{240, 160, 100} {
			app := orchFixtureCase(t, "orchestration-why", entry.look)
			selected, target := orchRosterID(6), orchRosterID(2)
			app.orch.selected, app.orch.target = &selected, &target
			app.orch.section = sectionMatrix
			app.openOrchWhy()
			if app.orch.why == nil || app.orch.why.identityID != orchRosterID(2) {
				t.Fatal("w on a cell reads the recipient's decisions")
			}
			source := func(kind string, plan any, slot any, revision int) *Object {
				return Obj("field", "receiving", "source", Obj("kind", kind, "planId", plan, "identityId", nil, "revision", Num(revision), "slot", slot, "defaulted", false))
			}
			quiet := source("plan", orchQuiet, Obj("startMs", Num(orchNightStart), "endMs", Num(orchNightEnd+2*orchHour)), 2)
			base := source("base", nil, nil, 3)
			item := func(id int, minutes uint64, outcome, reason string, source *Object) any {
				return Obj("id", Num(id), "recordedAtMs", Num(orchWed23-minutes*60_000), "subject", Obj("kind", "identity", "id", orchRosterID(2)),
					"actorId", nil, "recipientId", orchRosterID(2), "action", "send", "outcome", outcome, "reason", reason,
					"configurationRevision", Num(9), "timeZone", "Asia/Tokyo", "sources", []any{source})
			}
			coverage := Obj("retentionMs", Num(30*orchDay), "retainedAfterMs", nil, "liveProducers", true,
				"producers", []any{"receiving_hold", "digest_claim", "digest_settlement", "route_restricted", "route_grant", "talk_limit", "talk_resumed", "talk_hold_expired"},
				"historyComplete", false)
			page := Obj("schemaVersion", Num(1), "coverage", coverage, "items", []any{
				item(9, 2, "allowed", "digest_claim", quiet), item(8, 21, "sent", "digest_delivered", quiet),
				item(7, 73, "allowed", "digest_claim", quiet), item(6, 74, "failed", "digest_unsent", quiet),
				item(5, 150, "sent", "digest_delivered", base)}, "nextBefore", nil)
			app.orchWhyRead(orchRosterID(2), nil, page, nil)
			buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
			app.screen = buffer.Area
			app.renderFrame(buffer)
			want, ok := oracle.frames[oracleKey("activity-why-resolved", entry.name, width, 36)]
			if !ok {
				t.Fatalf("no recorded frame %d", width)
			}
			lines, _ := encodeFrame(buffer)
			outer := app.orch.why.view.outer()
			if outer == nil {
				t.Fatal("the dialog paints")
			}
			got, recorded := matrixRegion(lines, *outer), matrixRegion(want.Lines, *outer)
			for row := range recorded {
				if got[row] != recorded[row] {
					t.Errorf("%s %d why row %d:\n got %q\nwant %q", entry.name, width, row, got[row], recorded[row])
					break
				}
			}
		}
	}
}

// w on Agents opens Workspace snapshots, as activity-why records; on a
// matrix cell it opens Why.
func TestActivityWhyKeyFollowsTheFocus(t *testing.T) {
	app := orchFixtureCase(t, "orchestration-why", boardLooks()[0].look)
	if !app.orchBound("Why", false) || app.recovery == nil || app.orch.why != nil {
		t.Fatal("w on Agents opens Workspace snapshots")
	}
	app = orchFixtureCase(t, "orchestration-why", boardLooks()[0].look)
	app.orch.section = sectionMatrix
	if !app.orchBound("Why", false) || app.orch.why == nil {
		t.Fatal("w on a cell opens Why")
	}
}

// plan_form.rs: the editor builds a whole candidate from its fields.
func TestPlanFormBuildsCompleteCandidates(t *testing.T) {
	for _, text := range []string{"always", "daily 22:00 08:00", "daily all-day", "weekly 2026-01-05 2 1,3 09:00 17:00", "once 2026-01-05T00:00:00Z 2026-01-06T00:00:00Z"} {
		schedule, problem := planSchedule(text)
		if problem != "" || planScheduleText(schedule) != text {
			t.Fatalf("%q round trip: %q %q", text, planScheduleText(schedule), problem)
		}
	}
	form := newOrchPlanForm(nil)
	if form.existingID() != nil || form.newID == "" {
		t.Fatal("a new rule has a fresh id")
	}
	if _, problem := form.mutation(false, nil); problem != "Enter a rule name." {
		t.Fatalf("unnamed: %q", problem)
	}
	form.values[0] = tui.NewEditor("Night")
	form.values[1] = tui.NewEditor("glob:night-*")
	form.values[5] = tui.NewEditor("batch")
	form.values[6] = tui.NewEditor("5")
	mutation, problem := form.mutation(false, nil)
	if problem != "" {
		t.Fatal(problem)
	}
	if kind, _ := Str(Path(mutation, "kind")); kind != "plan.add" {
		t.Fatalf("kind %q", kind)
	}
	if got := Encode(Path(mutation, "candidate", "fields")); got != `{"receiving":{"mode":"batch","intervalMs":300000}}` {
		t.Fatalf("fields %s", got)
	}
	form.values[1] = tui.NewEditor("night")
	if _, problem := form.mutation(false, nil); problem != "Targets use all, @member, @UUID or glob:PATTERN." {
		t.Fatalf("bad target: %q", problem)
	}
	// Choices cycle with ←→.
	form.state.Focus = tui.Focus{Kind: tui.FocusField, Index: 4}
	form.input(tui.Event{Kind: tui.EventKey, Key: tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyRight}, Kind: tui.KeyPress}})
	if form.values[4].String() != "awake" {
		t.Fatalf("state choice %q", form.values[4].String())
	}
}

// orchOwnerCase is tests.rs owner_case: worker-3 (online in Agents) tunes
// Digest and suggests opening Shift B to everyone with a talk limit.
func orchOwnerCase(t *testing.T, scene string, look Look) *boardApp {
	app := orchCase(t, look)
	var worker *OpsMember
	for _, member := range app.snapshot().Roster.Members {
		if member.Name == "worker-3" {
			worker = member
		}
	}
	if worker == nil {
		t.Fatal("the Agents fixture has worker-3")
	}
	owner := &DigestOwner{ID: worker.ID, Name: worker.Name, SetBy: "person", SetAtMS: orchWed00}
	mutation := Obj("kind", "plan.set", "plan", orchNight, "candidate", Obj("id", orchNight, "revision", Num(4)))
	card := func(state string) DigestSuggestion {
		return DigestSuggestion{ID: "card", By: owner.ID, ByName: owner.Name, CreatedAtMS: orchWed23, PlanID: orchNight,
			PlanName: "Shift B · Night", PlanRevision: 4, Mutation: mutation,
			Changes: []DigestChange{{"sending", "leads", "anyone"}, {"talkLimit", "inherit", Num(12)}},
			Affects: [][2]string{{orchRosterID(6), orchRoster[6][0]}, {orchRosterID(7), orchRoster[7][0]}}, State: state}
	}
	var me *string
	if app.view != nil {
		me = app.view.meID
	}
	you := "You"
	talk := []ownerSaid{{sender: me, senderName: &you, text: "Night messages to night-1 keep waiting until morning. Should Shift B take them?"},
		{text: "Shift B lets only leads reach night-1 and night-2. Suggest anyone may send, with a 12/h talk limit."}}
	read := app.orch.read()
	observe := func(api orchAPI, document *DigestOwnerDocument) orchObservation {
		observation := read.readWith(api)
		observation.snapshot.ownerRead, observation.snapshot.owner, observation.snapshot.ownerErr = true, document, nil
		if scene != "owner-none" {
			observation.snapshot.ownerTalk = talk
		}
		return observation
	}
	first := &DigestOwnerDocument{Revision: 3, Owner: owner, Suggestions: []DigestSuggestion{card("open")}}
	if scene == "owner-none" {
		first = &DigestOwnerDocument{Revision: 3}
	}
	roster := orchRosterAPI(t)
	app.orch.apply(read, observe(roster, first))
	app.orch.section, app.orch.deck = sectionDeck, deckOwner
	selected := orchRosterID(6)
	app.orch.selected = &selected
	switch scene {
	case "owner-applied":
		app.orch.ownerPending = &ownerPending{id: "card", mutation: Encode(mutation)}
		if !app.ownerApplied(Obj("mutation", mutation), Obj("configurationRevision", Num(5))) {
			t.Fatal("the reviewed card's apply settles it")
		}
		applied := card("applied")
		revision := uint64(5)
		applied.AppliedRevision = &revision
		after := &DigestOwnerDocument{Revision: 4, Owner: owner, Suggestions: []DigestSuggestion{applied}}
		appliedAPI := func(operation string, input any) (any, *SquadError) {
			value, err := roster(operation, input)
			if object, ok := value.(*Object); ok && operation == "orchestration.read" {
				plans, _ := Arr(object.Get("plans"))
				for _, plan := range plans {
					if id, _ := Str(Path(plan, "id")); id == orchNight {
						plan.(*Object).Set("revision", Num(5))
						fields := Path(plan, "fields").(*Object)
						fields.Set("sending", "anyone")
						fields.Set("talkLimit", Num(12))
					}
				}
				members, _ := Arr(object.Get("members"))
				for _, member := range members {
					if name, _ := Str(Path(member, "name")); strings.HasPrefix(name, "night") {
						effective := Path(member, "effective").(*Object)
						sending := effective.Get("sending").(*Object)
						sending.Set("value", "anyone")
						sending.Get("source").(*Object).Set("revision", Num(5))
						limit := sending.Clone()
						limit.Set("value", Num(12))
						effective.Set("talkLimit", limit)
					}
				}
			}
			return value, err
		}
		app.orch.requested = nil
		app.orch.apply(read, observe(appliedAPI, after))
	case "owner-conflict":
		app.orch.ownerPending = &ownerPending{id: "card", mutation: Encode(mutation)}
		if !app.ownerConflict(&SquadError{Code: "ORCH_CONFLICT", Message: "changed"}, mutation) {
			t.Fatal("a card's stale change is the owner's to word")
		}
	}
	return app
}

func TestOwnerPageMatchesTheNativeBoardInItsArea(t *testing.T) {
	oracle, err := loadBoardOracle()
	if err != nil {
		t.Fatal(err)
	}
	for _, scene := range []string{"owner-none", "owner-card", "owner-applied", "owner-conflict"} {
		for _, entry := range boardLooks() {
			for _, width := range []uint16{240, 160, 100} {
				want, ok := oracle.frames[oracleKey(scene, entry.name, width, 36)]
				if !ok {
					t.Fatalf("no recorded %s %s %d", scene, entry.name, width)
				}
				app := orchOwnerCase(t, scene, entry.look)
				buffer := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				app.screen = buffer.Area
				app.renderFrame(buffer)
				lines, _ := encodeFrame(buffer)
				layout := app.activityLayout(app.workspaceBody(buffer.Area))
				for _, region := range []struct {
					name string
					area tui.Rect
				}{{"matrix", layout.matrix}, {"context", layout.context}, {"deck", layout.deck}, {"timeline", layout.timeline}} {
					got, recorded := matrixRegion(lines, region.area), matrixRegion(want.Lines, region.area)
					for row := range recorded {
						if got[row] != recorded[row] {
							t.Errorf("%s %s %d %s row %d:\n got %q\nwant %q", scene, entry.name, width, region.name, row, got[row], recorded[row])
							break
						}
					}
				}
			}
		}
	}
}
