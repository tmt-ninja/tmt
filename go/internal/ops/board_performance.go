package ops

import (
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// FramePerformance describes the frame ready for diffing. Input is the
// last input batch's dispatch-to-ready time, excluding terminal output.
type FramePerformance struct {
	Paint, Input   time.Duration
	BytesPerSecond int
	Degraded       bool
}

func (b *BoardSession) PerformanceEnabled() bool { return b.app.showPerformance }

func (b *BoardSession) PerformanceVisible() bool {
	a := b.app
	return a.showPerformance && a.view != nil && !a.isFramed() && !a.typingSelectedTerminal() && !a.modalOpen() && !a.searching && a.input == nil && a.notice == nil && a.err == nil
}

// PaintPerformance only decorates the borrowed output, never the reusable
// Pulse base. No frame or timer is requested for a readout update.
func (b *BoardSession) PaintPerformance(frame *tui.Buffer, s FramePerformance) {
	r := frame.Area
	if r.Height < 3 || r.Width == 0 {
		return
	}
	state, role := "normal", clistyle.RoleMuted
	if s.Degraded {
		state, role = "DEGRADED", clistyle.RoleAccent
	}
	paint, input := float64(s.Paint)/1e6, float64(s.Input)/1e6
	label := fmt.Sprintf(" F12 %s  paint %.2fms  %d B/s  input %.2fms", state, paint, s.BytesPerSecond, input)
	if len(label) > int(r.Width) {
		label = fmt.Sprintf("%s P%.1fms %dB/s I%.1fms", state, paint, s.BytesPerSecond, input)
	}
	y := r.Bottom() - 1
	for x := r.X; x < r.Right(); x++ {
		frame.At(x, y).Reset()
	}
	frame.SetString(r.X, y, label[:min(len(label), int(r.Width))], b.app.role(role))
}
