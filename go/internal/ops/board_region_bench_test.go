package ops

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Use the real region painters with warm projections and a fixed board
// clock. The common frame buffer allocation and terminal diff are excluded.
// Regions overlap (e.g. Digest in Measure), so these timings are not additive.
func TestBoardRegionCosts(t *testing.T) {
	baseline := map[string]float64{}
	for _, n := range []int{10, 200, 1000} {
		look := boardLooks()[0].look
		a := liveScene(t, "live-providers", look)
		flows := make([][3]uint64, n)
		for i := range flows {
			flows[i] = [3]uint64{uint64(i), uint64((i + 1) % n), uint64(i + 1)}
		}
		measureExchanges(t, a, n-1, flows)
		populateFinal(t, a)
		a.history.meter = a.meters["product"]
		a.rosterGen = 1
		a.snapshot().Preferences.LiveWindow = ActivityHour
		a.syncChartRange()
		a.projectActivityRing()
		a.flow.apply(a.usageReport.exchange, meteredNow)
		if len(a.history.meter.rate.members) != n || len(a.flow.traffic.flows) != n {
			t.Fatal("incomplete fixture")
		}
		screen := tui.NewRect(0, 0, 200, 60)
		a.screen = screen
		body := tui.NewRect(0, 8, 200, 51)
		half := tui.NewRect(0, 8, 99, 51)
		footer := tui.NewRect(0, 59, 200, 1)
		measure := func(region string, app *boardApp, paint func(*tui.Buffer)) {
			t.Helper()
			buf := tui.EmptyBuffer(screen)
			var elapsed time.Duration
			frames := 0
			step := func() {
				app.clock.begin()
				app.pulse = boardPulse{}
				app.beginScrollFrame()
				app.links.beginFrame()
				app.hits = nil
				app.tabHits = nil
				start := time.Now()
				paint(buf)
				elapsed += time.Since(start)
				frames++
			}
			step()
			empty := true
			for _, cell := range buf.Content {
				if strings.TrimSpace(cell.Symbol) != "" {
					empty = false
					break
				}
			}
			if empty {
				t.Fatalf("%s painted no text", region)
			}
			elapsed, frames = 0, 0
			allocs := testing.AllocsPerRun(15, step)
			// Leave room for changes in visible decoration, while catching a
			// return to formatting the hidden rows on every frame.
			ceilings := map[string]float64{"Tree": 5600, "Lines": 750, "3D Globe": 850, "Checklist": 100, "Checklist page": 800, "Composer": 250, "Activity": 4000, "Measure": 3600, "Digest": 3200}
			if limit, ok := ceilings[region]; ok && allocs > limit {
				t.Errorf("%s at %d: %.0f allocations exceed %.0f", region, n, allocs, limit)
			}
			if _, guarded := ceilings[region]; guarded {
				if n == 200 {
					baseline[region] = allocs
				}
				if n == 1000 && allocs > baseline[region]+100 {
					t.Errorf("%s hidden rows added %.0f allocations", region, allocs-baseline[region])
				}
			}
			t.Logf("%-16s %3d %.3f ms %.0f allocs", region, n, float64(elapsed)/float64(time.Millisecond)/float64(frames), allocs)
		}
		measure("Tree", a, func(b *tui.Buffer) { a.paintTree(b, half, true) })
		a.tab = TabActivity
		measure("Activity", a, func(b *tui.Buffer) { a.renderActivity(b, body) })
		a.tab = TabAgents
		a.flow.open, a.flow.history = true, true
		for _, v := range []flowView{flowLines, flowGlobe} {
			a.flow.view = v
			measure(flowViewNames[v], a, func(b *tui.Buffer) { a.paintFlow(b, body, footer, a.liveUsageAt(meteredNow)) })
		}
		a.flow.open = false
		measure("Measure", a, func(b *tui.Buffer) { a.renderMeasure(b, half) })
		measure("Digest", a, func(b *tui.Buffer) { m := a.projectDigestMatrix(half.Height); paintDigestMatrix(b, half, m.rows, look) })
		for _, span := range []string{"1h", "30d"} {
			w, ok := parseLiveWindow(span)
			if !ok {
				t.Fatal(span)
			}
			a.snapshot().Preferences.LiveWindow = w
			a.syncChartRange()
			if span == "30d" {
				a.holdRollups(chartRetained(a), meteredNow)
				if len(a.activityData.rows) != n {
					t.Fatal("missing rollups")
				}
			}
			measure("Usage "+span, a, func(b *tui.Buffer) { a.renderUsagePanel(b, half, meteredNow) })
			measure("Header "+span, a, func(b *tui.Buffer) { a.paintInstruments(b, tui.NewRect(0, 2, 200, 5), a.liveUsageAt(meteredNow)) })
			measure("Providers "+span, a, func(b *tui.Buffer) {
				a.paintProviderPanel(b, tui.NewRect(0, 2, 120, 5), a.liveUsageAt(meteredNow), 0, true)
			})
		}
		items := make([]ChecklistItemView, n)
		for i := range items {
			items[i] = notesTodo(i)
			items[i].Item.ID = ChecklistID(fmt.Sprintf("33333333-3333-4333-8333-%012d", i))
		}
		notes, _ := notesOpened(t, look, items)
		measure("Checklist", notes, func(b *tui.Buffer) { notes.notesOverlay.render(notes, b, look, body) })
		measure("Checklist page", notes, func(b *tui.Buffer) { notes.notesOverlay.renderPage(notes, b, half) })
		draft := sceneCase(t, "composer-empty", look)
		draft.input.text.Insert(strings.Repeat("line of draft text\n", n), 1<<20)
		draft.renderFrame(tui.EmptyBuffer(screen))
		measure("Composer", draft, func(b *tui.Buffer) { draft.paintComposer(b, body) })
	}
}

func TestChecklistProjectionRefresh(t *testing.T) {
	look := boardLooks()[0].look
	a, key := notesOpened(t, look, []ChecklistItemView{notesTodo(1), notesTodo(2)})
	c := a.notesOverlay
	draw := func(w uint16) *tui.Buffer {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, w, 40))
		c.render(a, b, look, b.Area)
		return b
	}
	first := draw(120)
	sheet := c.cache.sheet
	if sheet == nil || !slices.Equal(first.Content, draw(120).Content) || sheet != c.cache.sheet {
		t.Fatal("cached sheet differs from fresh frame")
	}
	pressKey(a, tui.KeyDown, 0)
	if slices.Equal(first.Content, draw(120).Content) {
		t.Fatal("selection was not repainted")
	}
	e := a.notes.entry(key)
	current := e.preview.Current
	current.Items = []ChecklistItemView{notesTodo(1), notesTodo(2)}
	current.Items[1].Item.Content.Title = "updated item"
	e.adoptCurrent(current)
	for _, w := range []uint16{120, 80, 120} {
		b := draw(w)
		if !bufferContains(b, "updated item") || bufferContains(b, "item 2") {
			t.Fatal("stale checklist after update or resize")
		}
		c.renderPage(a, b, b.Area)
		if !bufferContains(b, "updated item") {
			t.Fatal("page missed edit")
		}
	}
}

func TestRegionInputRevisions(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	measureExchanges(t, a, 9, [][3]uint64{{0, 1, 12}, {2, 1, 7}})
	populateFinal(t, a)
	a.history.meter = a.meters["product"]
	a.rosterGen = 1
	a.snapshot().Preferences.LiveWindow = ActivityHour
	a.syncChartRange()
	a.projectActivityRing()
	a.tab = TabActivity
	rows := a.rows()
	if len(rows) != 11 || &a.rows()[0] != &rows[0] {
		t.Fatal("activity projection")
	}
	a.activityBarData()
	bars := a.activityData.projection.bars
	visible := a.activityVisibleRows()
	a.activityBarData()
	if bars == nil || a.activityData.projection.bars != bars || len(visible) == 0 || &visible[0] != &a.activityVisibleRows()[0] {
		t.Fatal("activity aggregates rebuilt without a change")
	}
	a.activityData.failed = true
	if len(a.activityVisibleRows()) != len(rows) || a.activityData.projection.bars != nil {
		t.Fatal("failed read kept stale filter or bars")
	}
	a.activityData.failed = false
	a.workspace.Query = "no matches here"
	if len(a.rows()) != 1 || a.activityData.projection.total != nil || len(a.activityVisibleRows()) != 1 {
		t.Fatal("stale query")
	}
	a.workspace.Query = ""
	a.projectActivityRing()
	if &a.rows()[0] == &rows[0] {
		t.Fatal("stale meter")
	}
	matrix := a.projectDigestMatrix(10)
	if len(matrix.rows) < 3 || &a.projectDigestMatrix(10).rows[0] != &matrix.rows[0] {
		t.Fatal("matrix projection")
	}
	if len(a.projectDigestMatrix(3).rows) != 2 {
		t.Fatal("matrix height")
	}
	a.rosterGen++
	if &a.projectDigestMatrix(10).rows[0] == &matrix.rows[0] {
		t.Fatal("stale roster")
	}
	f := &a.flow
	f.apply(a.usageReport.exchange, meteredNow)
	routes := f.projectRoutes()
	if len(routes.history) != 2 || routes.history[0].count != 12 || f.projectRoutes() != routes {
		t.Fatal("route projection")
	}
	bands := routes.heatBands(2, 1)
	if bands.pages != 2 || len(bands.rows) != 2 || &bands.rows[0] != &routes.heatBands(2, 1).rows[0] || routes.heatBands(2, 2).pages != 1 {
		t.Fatal("heat layout did not follow viewport")
	}
	a.overviewSummary()
	squad := &a.snapshot().Roster.Squads[0]
	ranked := a.rankedExchanges(squad, f.traffic)
	if len(ranked) == 0 || &ranked[0] != &a.rankedExchanges(squad, f.traffic)[0] || &ranked[0] == &a.rankedExchanges(squad, nil)[0] {
		t.Fatal("exchange ranking did not follow traffic")
	}
	plot := tui.NewRect(2, 3, 80, 30)
	g := f.globeLayout(plot, false)
	if g != f.globeLayout(plot, false) || len(g.node) != 3 {
		t.Fatal("globe layout reuse")
	}
	f.rotation++
	rotated := f.globeLayout(plot, false)
	if rotated == g || maps.Equal(rotated.points, g.points) {
		t.Fatal("rotation did not move nodes")
	}
	plot.Width = 60
	if f.globeLayout(plot, false) == rotated {
		t.Fatal("resize kept old node geometry")
	}
	f.apply(a.usageReport.exchange, meteredNow+1000)
	if f.projectRoutes() == routes {
		t.Fatal("stale routes after traffic sample")
	}
}

func TestGroupChanges(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	measureExchanges(t, a, 2, nil)
	populateFinal(t, a)
	a.history.meter = a.meters["product"]
	a.rosterGen = 1
	a.snapshot().Preferences.LiveWindow = ActivityHour
	a.syncChartRange()
	squad := &a.snapshot().Roster.Squads[0]
	lead := squad.Members[1]
	squad.Lead = &lead
	squad.Members = append(squad.Members, lead)
	g := a.group(squad)
	if len(g.ids) != 3 || g.strip[0].id != lead || a.group(squad) != g {
		t.Fatal("expected unique members with lead first")
	}
	a.clock.begin()
	p := a.squadReadings(squad)
	if !p.known || !p.values[0].known || a.squadReadings(squad) != p {
		t.Fatal("expected stable readings")
	}
	delete(a.history.meter.rate.members, lead)
	if !a.clock.due(a.nowMS + 1) {
		t.Fatal("meter change did not schedule repaint")
	}
	next := a.squadReadings(squad)
	if next.values[0].known || !next.partial || next.total != p.total-p.values[0].reading.tokens {
		t.Fatal("stale aggregate after loss of member reading")
	}
	squad.Members = squad.Members[:1]
	a.rosterGen++
	if len(a.group(squad).strip) != 1 {
		t.Fatal("stale roster")
	}
}
