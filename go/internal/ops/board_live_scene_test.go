package ops

import (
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
