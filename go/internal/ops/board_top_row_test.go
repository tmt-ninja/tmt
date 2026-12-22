package ops

import (
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Agents and every Activity page draw the same top row, so a press on it does
// the same everywhere (#8711).
func TestTopRowControlsWorkOnEveryPage(t *testing.T) {
	pages := map[string]func(*boardApp){
		"agents":    func(*boardApp) {},
		"overview":  (*boardApp).openActivityOverview,
		"rankings":  (*boardApp).openRankings,
		"reminders": (*boardApp).openReminders,
	}
	for page, open := range pages {
		for _, size := range [][2]uint16{{80, 24}, {120, 40}} {
			for _, target := range []string{"snapshots", "web", "driver"} {
				t.Run(page+"/"+target+"/"+strconv.Itoa(int(size[0])), func(t *testing.T) {
					a := sceneBoard(t, boardLooks()[0].look)
					a.snapshot().Preferences.LiveBoardOff = false
					a.driverKeys = &KeyObservation{Driver: KeyTmux}
					open(a)
					screenOf(a, size[0], size[1])
					a.jobs = nil
					area := a.snapshotHit
					switch target {
					case "web":
						if a.webArea == nil {
							t.Fatal("Web not painted")
						}
						area = *a.webArea
					case "driver":
						if a.driverChipArea == nil {
							t.Fatal("driver chip not painted")
						}
						area = *a.driverChipArea
					}
					if area.IsEmpty() {
						t.Fatal("control not painted")
					}
					a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: area.X, Row: area.Y})
					if a.pointerCue != area {
						t.Fatalf("hover = %v, want %v", a.pointerCue, area)
					}
					clickAt(a, area)
					switch target {
					case "snapshots":
						if a.recovery == nil || !a.recovery.active {
							t.Fatal("Workspace snapshots did not open")
						}
					case "web":
						if len(a.jobs) != 1 {
							t.Fatalf("Web started %d jobs, want 1", len(a.jobs))
						}
					case "driver":
						if a.terminalKeys == nil && a.menu == nil {
							t.Fatal("terminal keys did not open")
						}
					}
				})
			}
		}
	}
}
