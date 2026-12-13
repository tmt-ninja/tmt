package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"testing"
	"time"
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
