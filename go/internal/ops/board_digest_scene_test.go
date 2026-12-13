package ops

import (
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"testing"
)

// The eight scenes in board/digest/held.rs share a frozen member and clock.
func TestBoardDigestHeldFrames(t *testing.T) {
	frozenNowMS = 1_791_600_000_000
	defer func() { frozenNowMS = 0 }()
	for _, scene := range []string{"held-loading", "held-count", "held-hover", "held-open", "held-unavailable", "held-empty", "held-sent", "held-off"} {
		for _, look := range boardLooks() {
			for _, size := range oracleSizes(t, scene, look.name) {
				t.Run(fmt.Sprintf("%s/%s/%d", scene, look.name, size[0]), func(t *testing.T) {
					a := sceneBoard(t, look.look)
					clear(a.snapshot().SquadLooks)
					now := a.nowMS
					count := 3
					switch scene {
					case "held-count":
						count = 142
					case "held-sent":
						count = 2
					}
					global := Obj("enabled", true, "text", "On")
					m := Obj("identityId", sceneMember, "name", "worker", "mode", "interval", "intervalMs", Num(300000), "settingSource", "member", "settingValue", "5m", "heldCount", Num(count), "statsObservedAtMs", Num(now), "oldestHeldAgeMs", Num(2460000), "nextSendAtMs", Num(now+300000), "timeToSendMs", Num(300000), "labels", []any{})
					if scene == "held-off" {
						global.Set("enabled", false).Set("text", "Off")
						m.Set("nextSendAtMs", nil).Set("timeToSendMs", nil)
					}
					a.labels = labelsFromDocument("digest", Obj("version", Num(1), "observedAtMs", Num(now), "global", global, "members", []any{m}), scene == "held-unavailable")
					draw := func() *tui.Buffer {
						b := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
						a.renderFrame(b)
						return b
					}
					if scene == "held-loading" {
						a.labels = suppliedLabels{digestSource: 1}
					} else {
						draw()
						if len(a.digest.cells) != 1 {
							t.Fatal("missing held hit")
						}
						cell := a.digest.cells[0]
						if scene == "held-hover" {
							a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: cell.area.X, Row: cell.area.Y})
						} else if scene != "held-count" {
							a.openHeld(cell)
							p := a.digest.held
							p.busy = false
							if scene == "held-empty" {
								count = 0
							}
							for i := 0; i < count; i++ {
								sender := "lead"
								if i == 1 {
									sender = "gui-1"
								}
								preview := []string{"The store interface is ready to rebase.", "I will wait for the header merge.", "Send the CI head when green."}[i]
								p.page.items = append(p.page.items, heldItem{fmt.Sprintf("req_%d", i), sender, preview, now - uint64(count-i)*60000})
							}
							if scene == "held-sent" {
								a.say("Sent now to worker.")
							}
						}
					}
					assertFrame(t, scene, look.name, draw())
					assertBoardState(t, scene, look.name, size[0], size[1], a)
				})
			}
		}
	}
}
