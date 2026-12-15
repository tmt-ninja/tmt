package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// BenchmarkBoardPaint is one loop pass's paint of the conversation scene at
// 200×60: render the frame, diff it against the previous one and encode the
// changed cells, first a full repaint and then an unchanged frame.
func BenchmarkBoardPaint(b *testing.B) {
	for _, step := range []string{"full", "unchanged"} {
		b.Run(step, func(b *testing.B) {
			app := sceneCaseAt(&testing.T{}, "conversation", boardLooks()[0].look, [2]uint16{200, 60})
			previous := tui.EmptyBuffer(tui.NewRect(0, 0, 200, 60))
			if step == "unchanged" {
				app.renderFrame(previous)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				next := tui.EmptyBuffer(tui.NewRect(0, 0, 200, 60))
				app.renderFrame(next)
				var out strings.Builder
				tui.WriteUpdates(&out, tui.Diff(previous, next))
			}
		})
	}
}
