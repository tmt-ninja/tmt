package ops

import (
	"fmt"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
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
