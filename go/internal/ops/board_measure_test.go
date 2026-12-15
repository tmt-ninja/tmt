package ops

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// valuedDocument is digest_dashboard::tests::valued_document: the first
// status vector, one member with complete savings, cost, percent and pricing.
func valuedDocument(t *testing.T) *Object {
	t.Helper()
	vectors, _ := Arr(Path(digestVectors(t), "status"))
	document := Path(vectors[0], "response").(*Object)
	members, _ := Arr(document.Get("members"))
	row := members[0].(*Object)
	row.Set("identityId", sceneMember)
	labels, _ := Decode([]byte(`[{"text":"Auto","colorClass":"text"}]`))
	row.Set("labels", labels)
	savings, _ := Decode([]byte(`{"method":"context-input-avoided-v1","window":"24h","fromMs":0,"throughMs":1000,"estimatedInputTokensAvoided":18200,"complete":true,"gap":null,
	 "cost":{"usdMicros":12398600,"modelId":"gpt-6-sol","modelObservedAtMs":1000,"pricingVersion":"2026-10-14","usdMicrosPerMillion":{"input":2000000},"lowerBound":false},
	 "percent":{"basisPoints":1820,"estimatedInputTokensAvoided":18200,"observedInputTokens":81800,"fromMs":60000,"throughMs":120000}}`))
	row.Set("savings", savings)
	document.Set("members", []any{row})
	pricing, _ := Decode([]byte(`{"version":"2026-10-14","asOf":"2026-10-14","basis":"standard-base-input","origin":"fetched","models":[
	 {"modelId":"claude-opus-5-5","usdMicrosPerMillion":{"input":4000000},"source":"https://example.test/anthropic-pricing"},
	 {"modelId":"gpt-6-sol","usdMicrosPerMillion":{"input":2000000},"source":"https://example.test/openai-pricing"}]}`))
	document.Set("pricing", pricing)
	return document
}

// digestRowsDocument gives every roster member the template row.
func digestRowsDocument(t *testing.T, app *boardApp, keepSavings bool) *Object {
	document := valuedDocument(t)
	members, _ := Arr(document.Get("members"))
	template := members[0].(*Object)
	document.Set("observedAtMs", Number(fmt.Sprint(app.nowMS)))
	var rows []any
	roster := app.view.home.workspace.Roster
	for _, id := range sortedKeys(roster.Members) {
		row := template.Clone()
		row.Set("identityId", id)
		row.Set("name", roster.Members[id].Name)
		if !keepSavings {
			row.Set("savings", nil)
		}
		row.Set("statsObservedAtMs", Number(fmt.Sprint(app.nowMS-1_000)))
		rows = append(rows, row)
	}
	document.Set("members", rows)
	return document
}

// cronViews is cronboard::tests::views: count jobs c1..cN of one squad.
func cronViews(t *testing.T, count int, squad, room string) []JobView {
	t.Helper()
	const now = int64(1_791_124_200_000)
	var views []JobView
	for index := 1; index <= count; index++ {
		schedule, err := ParseCronSchedule(jobcalendar.Every("30m", nil), "Asia/Tokyo", now)
		if err != nil {
			t.Fatal(err)
		}
		views = append(views, JobView{Squad: squad, OwnerName: ptr("someone"), NextMS: []int64{now + 3_600_000},
			Job: CronJob{number: uint64(index), RoomID: room, OwnerID: ptr("owner-id"), Message: fmt.Sprintf("job number %d", index), Schedule: schedule}})
	}
	return views
}

// populateLowerBand is overview::capture::populate_lower_band for "digest-rows".
func populateLowerBand(t *testing.T, app *boardApp) {
	now := int64(app.nowMS)
	app.labels = labelsFromDocument("digest", digestRowsDocument(t, app, false), false)
	core, infra, ux := cronViews(t, 4, "tmt-core", "core-room"), cronViews(t, 2, "tmt-infra", "infra-room"), cronViews(t, 1, "tmt-ux", "ux-room")[0]
	ux.OwnerMissing = true
	jobs := []JobView{core[3], infra[0], core[0], infra[1], ux}
	for i, minutes := range []int64{19, 21, 49, 3*24*60 + 11*60, 0} {
		jobs[i].NextMS = []int64{now + minutes*60_000}
	}
	app.cron.replace(&boardCron{jobs: jobs, readMS: now, clock: cronClock{kind: clockRunning,
		holder: clockHolder{pid: 7, pane: ptr("%41"), sinceMS: now - 60_000, expires: now + 5_000}}}, "")
}

// populateFinal is overview::capture::populate_final for "digest-rows".
func populateFinal(t *testing.T, app *boardApp) {
	app.labels = labelsFromDocument("digest", digestRowsDocument(t, app, true), false)
	squad := app.view.home.workspace.Roster.Squads[0]
	roster := app.view.home.workspace.Roster
	fixture := historyFixture(t)
	seeds := map[string]*historySeed{}
	input := rateInput{room: squad.RoomID, resumes: map[string]any{}, names: map[string]string{}}
	offset := app.nowMS/5_000*5_000 - 25_000
	for index, id := range squad.Members {
		seed := fixtureSeeds(t, fixture)["a"]
		factor := uint64(len(squad.Members) - index)
		seed.from += offset
		seed.through += offset
		if seed.available != nil {
			seed.available = ptr(*seed.available + offset)
		}
		if seed.sampled != nil {
			seed.sampled = ptr(*seed.sampled + offset)
		}
		for i := range seed.buckets {
			bucket := &seed.buckets[i]
			bucket.fromMS += offset
			bucket.toMS += offset
			bucket.inputTokens *= factor
			bucket.outputTokens *= factor
			bucket.cachedTokens *= factor
		}
		latest := seed.latest.(*Object).Clone()
		latest.Set("session", id)
		consumption := latest.Get("consumption").(*Object).Clone()
		observed, _ := U64(consumption.Get("observedAtMs"))
		consumption.Set("observedAtMs", Number(fmt.Sprint(observed+offset)))
		for _, field := range []string{"inputTokens", "outputTokens", "cachedInputTokens"} {
			value, _ := U64(consumption.Get(field))
			consumption.Set(field, Number(fmt.Sprint(value*factor)))
		}
		latest.Set("consumption", consumption)
		seed.latest = latest
		seeds[id] = seed
		input.resumes[id] = latest
		input.names[id] = roster.Members[id].Name
	}
	settings := TokenRate{Enabled: true, Every: 5 * time.Second, Window: defaultTokenWindows[0], Windows: defaultTokenWindows}
	meter := newBoardMeter(settings, input, app.nowMS)
	meter.seed(input, seeds, app.nowMS, false)
	app.meters = map[string]*boardMeter{squad.Name: meter}
	app.view.homeRate = map[string]rateView{squad.Name: {input: input, settings: settings}}
}

// installRate is install_rate_observation: a squad's meter, seeded.
func installRate(app *boardApp, name string, input rateInput, settings TokenRate, seeds map[string]*historySeed) {
	meter := app.meters[name]
	if meter == nil || meter.room != input.room {
		meter = newBoardMeter(settings, input, app.nowMS)
	} else {
		meter.settings = settings
		meter.rate.retain(input)
	}
	if seeds != nil {
		meter.seed(input, seeds, app.nowMS, false)
	}
	if app.meters == nil {
		app.meters = map[string]*boardMeter{}
	}
	if app.view.homeRate == nil {
		app.view.homeRate = map[string]rateView{}
	}
	app.meters[name] = meter
	app.view.homeRate[name] = rateView{input: input, settings: settings}
}

const meteredNow = uint64(1_791_600_000_000)

func publishTestHues(app *boardApp) {
	if app.references.agents == nil {
		app.references.agents = map[string]inventoryAgent{}
	}
	for driver, hue := range map[string]string{"claude": "amber", "codex": "green"} {
		app.references.agents["hue-"+driver] = inventoryAgent{runtime: ptr(driver), hue: hue}
	}
}

// metered is home::tests::oracle::metered: the overview with the product
// squad's rate seeded from the contract history and two limit standings.
func metered(t *testing.T, look Look, now uint64) *boardApp {
	app := sceneCase(t, "overview", look)
	publishTestHues(app)
	app.nowMS = now
	seed := fixtureSeeds(t, historyFixture(t))["a"]
	offset := meteredNow/5_000*5_000 - 25_000
	seed.from += offset
	seed.through += offset
	if seed.available != nil {
		seed.available = ptr(*seed.available + offset)
	}
	if seed.sampled != nil {
		seed.sampled = ptr(*seed.sampled + offset)
	}
	for i := range seed.buckets {
		seed.buckets[i].fromMS += offset
		seed.buckets[i].toMS += offset
	}
	squad := &app.view.home.workspace.Roster.Squads[0]
	squad.Lead = ptr(sceneMember)
	input := rateInput{room: squad.RoomID, resumes: map[string]any{sceneMember: seed.latest}, names: map[string]string{sceneMember: "worker"}}
	settings := TokenRate{Enabled: true, Every: 5 * time.Second, Window: defaultTokenWindows[0], Windows: defaultTokenWindows}
	installRate(app, "product", input, settings, map[string]*historySeed{sceneMember: seed})
	const hour = uint64(3_600_000)
	app.limits = []limitStanding{
		{provider: boardProviderNamed("claude"), latest: &limitReading{observedAtMs: meteredNow - 60_000,
			weekly: limitWindow{44, meteredNow + 87*hour}, short: &limitWindow{94, meteredNow + 3*hour}},
			burn: ptr(1.1), trend: ptr(trendUp)},
		{provider: boardProviderNamed("codex"), latest: &limitReading{observedAtMs: meteredNow - 60_000,
			weekly: limitWindow{5, meteredNow + 83*hour}}, burn: ptr(1.5), trend: ptr(trendSame)},
	}
	return app
}

// activityScene is agents_activity_frames for its static states.
func activityScene(t *testing.T, state string, look Look, size [2]uint16) *boardApp {
	windowMS, window := uint64(3_600_000), ActivityHour
	switch state {
	case "activity-1m", "activity-partial":
		windowMS, window = 60_000, 0
	case "activity-5m":
		windowMS, window = 300_000, 1
	case "activity-10m":
		windowMS, window = 600_000, 2
	}
	offset := windowMS / 12 * 3 / 5
	now := meteredNow + ceilDiv(offset, 800)*800
	app := metered(t, look, now)
	workspace := &app.view.home.workspace
	preferences := workspace.Preferences
	preferences.LiveWindow = window
	preferences.TokRange = TokHour
	switch state {
	case "tokens-10m-quiet":
		preferences.LiveWindow = ActivityTenMinutes
	case "tokens-5m-burning":
		preferences.LiveWindow = ActivityFiveMinutes
	}
	preferences.MotionOff = state == "activity-motion-off"
	workspace.setPreferences(preferences)
	app.syncChartRange()
	member := workspace.Roster.Members[sceneMember]
	member.Activity.Phase = PhaseWorking
	member.Activity.SinceMS = ptr(now - 192_000)
	room := workspace.Roster.Squads[0].RoomID
	if state == "activity-row-flash" {
		squad := squadTarget(room)
		app.workspace.Selected = &squad
		membership := workspace.Roster.Squads[0].MemberStates[sceneMember]
		membership.Waiting = true
		workspace.Roster.Squads[0].MemberStates[sceneMember] = membership
	}
	if state == "activity-squad" {
		app.workspace.Expanded = map[string]bool{}
		squad := squadTarget(room)
		app.workspace.Selected = &squad
	}
	seed := fixtureSeeds(t, historyFixture(t))["a"]
	seed.from, seed.through = meteredNow-3_600_000, now
	seed.available, seed.sampled = ptr(seed.from), ptr(now)
	seed.buckets = nil
	for i := uint64(0); i < 720; i++ {
		from := seed.from + i*5_000
		gap := false
		switch state {
		case "activity-1m":
			gap = i == 714
		case "activity-5m":
			gap = i >= 705 && i < 710
		case "activity-10m":
			gap = i >= 700 && i < 710
		case "activity-partial":
			gap = i%17 == 0
		}
		age := 719 - i
		tokens := 2*(1+age/60%6)*(1+age/5*7%12) + age%5
		if state == "activity-partial" && i == 718 {
			tokens = 0
		}
		slice := historySlice{fromMS: from, toMS: from + 5_000, complete: !gap, gap: gap}
		if !gap {
			slice.inputTokens, slice.coveredMS = tokens, 5_000
			slice.byDriver = []driverTokens{{"codex", tokens}}
		}
		seed.buckets = append(seed.buckets, slice)
	}
	for from := meteredNow; from < seed.through; from += 5_000 {
		seed.buckets = append(seed.buckets, historySlice{fromMS: from, toMS: min(from+5_000, now), inputTokens: 25,
			coveredMS: min(now-from, 5_000), complete: now-from >= 5_000, byDriver: []driverTokens{{"codex", 25}}})
	}
	rate := app.view.homeRate["product"]
	installRate(app, "product", rate.input, rate.settings, map[string]*historySeed{sceneMember: seed})
	future := now + 60_000
	switch state {
	case "tokens-5m-burning", "activity-motion-off":
		app.observeBurn(map[string]*bool{sceneMember: ptr(true)}, future)
	case "activity-count-mid", "activity-count-settled":
		// Establish the visible cell, then place the count at a fixed frame.
		app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1])))
		if target, ok := app.overviewMemberUsage(sceneMember); ok {
			key := app.memberCounterKey(sceneMember)
			start := target
			start.tokens /= 2
			app.counters.live(key, &start, false, now)
			app.counters.live(key, &target, false, now)
			app.counters.tick(now + map[bool]uint64{true: 250, false: 800}[state == "activity-count-mid"])
		}
	case "activity-row-flash":
		key := targetKey(memberTarget(&room, sceneMember))
		app.rowFlashStage(key, false, false, 0, true, future)
		app.rowFlashStage(key, true, false, 0, true, future)
	}
	return app
}

// sessionScene is member_session::tests::capture_case: the remembered
// inventory row, then the scene's evidence and the modal's held state.
func sessionScene(t *testing.T, scene string, look Look) *boardApp {
	app := sceneBoard(t, look)
	host, support, location, resume, session := "tmux", "full", true, `{"driver":"codex","session":"remembered-session","staleAtMs":null}`, ""
	switch scene {
	case "session-stale":
		resume, host = `{"driver":"codex","session":"remembered-session","staleAtMs":1}`, "herdr"
	case "session-basic":
		support = "basic"
	case "session-no-memory":
		resume = ""
	case "session-unknown-host":
		location = false
	}
	if strings.Contains(scene, "unbound") {
		session = `,"session":{"unbound":true}`
		if strings.Contains(scene, "external") {
			host = "herdr"
		}
	}
	row := `{"id":"` + sceneMember + `","name":"worker","driverSupport":"` + support + `"`
	if location {
		row += `,"location":{"host":"` + host + `","session":"work","window":"agents"}`
	}
	if resume != "" {
		row += `,"resume":` + resume
	}
	listed, err := Decode([]byte(`{"identities":[` + row + session + `}]}`))
	if err != nil {
		t.Fatal(err)
	}
	app.references = inventoryFromListed(listed.(*Object))
	workspace := &app.view.home.workspace
	if scene != "session-unknown-host" {
		workspace.Roster.Members[sceneMember].Activity.LastMS = ptr(app.nowMS - 3_600_000)
	}
	if strings.HasPrefix(scene, "session-rows-") {
		policy := defaultPanels(overviewPanelKind)
		policy.sideShown = false
		workspace.Preferences.OverviewPanels = &PanelSetting{policy: policy}
		return app
	}
	modal := &memberSession{identity: sceneMember, evidence: app.memberSessionEvidence(sceneMember)}
	command := func(move bool) string {
		line := "'/opt/tmt bin/tmt' resume "
		if move {
			line += "--move "
		}
		return line + "-- " + sceneMember
	}
	switch scene {
	case "session-loading":
	case "session-failed":
		modal.loadFailed = ptr("Public session read failed; no launch attempted.")
	default:
		modal.loaded = &sessionObserved{}
		if modal.evidence.isUnbound() && modal.evidence.remembered() {
			modal.recovery = ptr(command(false))
		}
		if scene == "session-resume" || scene == "session-move" {
			modal.confirmation = &sessionCommand{line: command(scene == "session-move"), move: scene == "session-move"}
		}
	}
	app.memberSession, app.modal = modal, true
	return app
}

// measureExchanges is workspace::tests::measure_exchanges: extra agents in
// the squad and the report's message flows between them.
func measureExchanges(t *testing.T, app *boardApp, extra int, flows [][3]uint64) {
	id := func(i int) string { return fmt.Sprintf("40000000-0000-4000-8000-%012d", i) }
	app.tab, app.rightTab = TabAgents, RightMeasure
	workspace := &app.view.home.workspace
	template := *workspace.Roster.Members[sceneMember]
	room := workspace.Roster.Squads[0].RoomID
	for i := 1; i <= extra; i++ {
		member := template
		member.ID, member.Name = id(i), fmt.Sprintf("agent-%d", i)
		workspace.Roster.Members[id(i)] = &member
		workspace.Roster.Squads[0].Members = append(workspace.Roster.Squads[0].Members, id(i))
		row, _ := Decode([]byte(fmt.Sprintf(`{"id":%q,"name":"agent-%d","state":"working"}`, id(i), i)))
		workspace.Rows[memberTarget(&room, id(i))] = row.(*Object)
	}
	workspace.ShellCounts = workspace.Roster.counts(nil)
	ids := []string{sceneMember}
	for i := 1; i <= extra; i++ {
		ids = append(ids, id(i))
	}
	var pairs []trafficFlow
	for _, flow := range flows {
		pairs = append(pairs, trafficFlow{sender: ptr(ids[flow[0]]), recipient: ptr(ids[flow[1]]), count: flow[2]})
	}
	traffic, err := newExchangeTraffic(100_000_000, 103_600_000, pairs)
	if err != nil {
		t.Fatal(err)
	}
	app.usageReport = &heldUsageReport{since: app.tokRange(), observedAtMS: 103_600_000, exchange: traffic}
}
