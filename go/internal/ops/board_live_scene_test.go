package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func liveScene(t *testing.T, state string, look Look) *boardApp {
	t.Helper()
	a := metered(t, look, meteredNow)
	a.snapshot().Preferences.LiveBoardOff = false
	a.localZone = time.UTC
	a.orch = newOrchState(meteredNow)
	switch state {
	case "live-activity":
		a.tab = TabActivity
	case "live-flow":
		a.flow.open, a.flow.history = true, true
		data, err := newExchangeTraffic(0, meteredNow, []trafficFlow{
			{ptr("core"), ptr("infra"), 32}, {ptr("gui"), ptr("core"), 22}, {ptr("core"), ptr("gui"), 12}, {ptr("infra"), ptr("gui"), 7}, {ptr("ops"), ptr("infra"), 17}, {ptr("gui"), ptr("ops"), 11},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.flow.apply(data, meteredNow)
	}
	return a
}
func TestActivityLiveFrames(t *testing.T) {
	for _, theme := range boardLooks() {
		for _, state := range []string{"live-providers", "live-activity", "live-flow"} {
			for _, width := range []uint16{160, 100, 60} {
				a := liveScene(t, state, theme.look)
				b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				a.renderFrame(b)
				assertFrame(t, state, theme.name, b)
			}
		}
	}
}

func TestActivityLiveListingHues(t *testing.T) {
	for _, theme := range boardLooks() {
		a := sceneBoard(t, theme.look)
		a.references.agents = map[string]inventoryAgent{
			"earlier": {runtime: ptr("unfamiliar")},
			"first":   {runtime: ptr("unfamiliar"), hue: "amber"},
			"second":  {runtime: ptr("another"), hue: "green"},
			"missing": {runtime: ptr("third")},
		}
		for _, tc := range []struct{ id, driver, hue string }{
			{"first", "unfamiliar", "amber"}, {"second", "another", "green"}, {"missing", "third", ""},
		} {
			style := providerStyle(a.look, tc.hue)
			if got := a.groupStyle(tc.driver); got != style {
				t.Errorf("%s group %s got %+v want %+v", theme.name, tc.driver, got, style)
			}
			if got, want := a.harnessStyle(tc.id), a.role(clistyle.RoleText).Patch(style); got != want {
				t.Errorf("%s member %s got %+v want %+v", theme.name, tc.id, got, want)
			}
		}
		if a.groupStyle("") != tui.NewStyle() || a.groupStyle("absent") != providerStyle(a.look, "") {
			t.Errorf("%s unknown group confused with a missing hue", theme.name)
		}
	}
}

func TestActivityFlowObservation(t *testing.T) {
	sample := func(n int) *exchangeTraffic {
		return readFlow(Obj("sinceMs", Num(0), "observedAtMs", Num(5000), "rows", []any{
			Obj("bucketStartMs", Num(0), "senderIdentityId", "a", "recipientIdentityId", "b", "kind", "talk", "count", Num(n)),
			Obj("bucketStartMs", Num(0), "senderIdentityId", "a", "recipientIdentityId", "b", "kind", "reply", "count", Num(1)),
			Obj("bucketStartMs", Num(0), "senderIdentityId", "a", "recipientIdentityId", "b", "kind", "result", "count", Num(100)),
		}))
	}
	var f liveFlow
	key := flowRoute{"a", "b"}
	if f.apply(sample(4), 5000) || f.traffic == nil || len(f.traffic.flows) != 1 || f.traffic.flows[0].count != 5 {
		t.Fatal("first read must establish one route without manufacturing new messages")
	}
	if !f.apply(sample(5), 6000) || !f.apply(sample(7), 7000) || len(f.gains[key]) != 1 || f.gains[key][0].n != 3 {
		t.Fatal("positive changes should share the five-second bin")
	}
	if f.apply(nil, 8000) || !f.failed || f.apply(sample(11), 9000) || f.failed {
		t.Fatal("recovery must not attribute traffic across a failed read")
	}
	if f.apply(sample(2), 130000) || len(f.gains) != 0 {
		t.Fatal("expired gains survived a rolling count decrease")
	}
}

func TestActivityFlowResizeAndPage(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	draw := func(w, h uint16) string {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, w, h))
		a.renderFrame(b)
		lines, _ := encodeFrame(b)
		return strings.Join(lines, "\n")
	}
	for _, w := range []uint16{160, 100, 80, 60, 32, 8} {
		draw(w, 36)
	}
	first := draw(60, 10)
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyRight}))
	if draw(60, 10) == first || a.flow.page != 1 {
		t.Fatal("page did not visibly advance")
	}
	for range len(a.flow.traffic.flows) {
		a.key(plainKey(tui.KeyCode{Kind: tui.KeyRight}))
	}
	if a.flow.page != a.flow.pages-1 {
		t.Fatal("past last page")
	}
	draw(160, 53)
	if a.flow.page != 0 {
		t.Fatal("resizing to a single page left stale routes")
	}
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyLeft}))
	if a.flow.page != 0 {
		t.Fatal("past first page")
	}
}

func TestActivityFlowLatePreview(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
	mutation := Obj("kind", "focus.clear")
	show := func() {
		a.orchPreviewed("End focus?", mutation, Obj("mutation", mutation), nil)
		a.renderFrame(b)
		lines, _ := encodeFrame(b)
		if !strings.Contains(strings.Join(lines, "\n"), "End focus?") || len(a.confirm.hits.Buttons) != 2 {
			t.Fatal("Flow did not paint the arriving preview")
		}
	}
	show()
	var route tui.Rect
	for r := range a.flow.heat.hits {
		if !a.confirm.hits.Outer.Contains(tui.Position{X: r.X, Y: r.Y}) {
			route = r
			break
		}
	}
	if route.IsEmpty() {
		t.Fatal("expected a painted route outside the dialog")
	}
	click := func(r tui.Rect) {
		a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: r.X, Row: r.Y})
	}
	a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: route.X, Row: route.Y})
	click(route)
	if a.confirm != nil || a.flow.heat.hovered != (flowRoute{}) || a.flow.heat.pinned != (flowRoute{}) || len(a.jobs) != 0 {
		t.Fatal("outside click must only cancel the preview")
	}
	show()
	click(*a.confirm.hits.Buttons[0])
	if a.confirm != nil || len(a.jobs) != 1 || !a.flow.open {
		t.Fatal("clicking the painted action must apply once without leaving Flow")
	}
	click(route)
	if a.flow.heat.pinned == (flowRoute{}) {
		t.Fatal("the route must accept clicks again after the dialog closes")
	}
}
