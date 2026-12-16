package ops

import (
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestPerformanceReadout(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	b := &BoardSession{app: a}
	toggle := func() { b.Input(tui.KeyInputEvent(tui.FKey(12), tui.KeyModNone)) }
	if b.PerformanceVisible() {
		t.Fatal("enabled by default")
	}
	toggle()
	if !b.PerformanceVisible() {
		t.Fatal("F12 did not show stats")
	}
	for _, degraded := range []bool{false, true} {
		f := b.Draw(160, 40)
		b.PaintPerformance(f, FramePerformance{Paint: time.Millisecond, BytesPerSecond: 8192, Input: 4 * time.Millisecond, Degraded: degraded})
		if !bufferContains(f, "paint 1.00ms  8192 B/s  input 4.00ms") || bufferContains(f, "DEGRADED") != degraded {
			t.Fatal("wrong readout")
		}
	}
	a.say("notice")
	if b.PerformanceVisible() {
		t.Fatal("notice covered")
	}
	a.notice = nil
	a.flow.open = true
	toggle()
	if b.PerformanceVisible() || a.showPerformance {
		t.Fatal("Flow toggle")
	}
}

func TestPerformanceOffDoesNotPaint(t *testing.T) {
	b := &BoardSession{app: sceneBoard(t, boardLooks()[0].look)}
	f := b.Draw(100, 30)
	if n := testing.AllocsPerRun(100, func() {
		if b.PerformanceVisible() {
			b.PaintPerformance(f, FramePerformance{})
		}
	}); n != 0 || bufferContains(f, "F12 normal") {
		t.Fatalf("off readout %.0f allocations", n)
	}
}

func TestPerformanceRespectsBinding(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	cfg, err := configAt(t, sceneConfig+"[bind]\nf12='reverse-sort'\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.snapshot().configure(cfg); err != nil {
		t.Fatal(err)
	}
	before := a.order().reversed
	a.key(plainKey(tui.FKey(12)))
	if a.showPerformance || before == a.order().reversed {
		t.Fatal("F12 stole configured action")
	}
}
