package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// The board's digest feature joins the shared frame through these hooks; the
// shared wiring files call each one at its place and own nothing else of digest.

// digestReadJobs are the read-lane jobs digest asks for after a frame.
func (a *boardApp) digestReadJobs() []LaneJob { return nil }

// digestViewed takes each board view the read lane loads.
func (a *boardApp) digestViewed(view *boardView) {}

// digestKey handles a key before the workspace keys; true when it took it.
func (a *boardApp) digestKey(key tui.KeyEvent) bool { return false }

// digestMouse handles a pointer event before the panels; true when it took it.
func (a *boardApp) digestMouse(event tui.MouseEvent) bool { return false }

// digestPaste takes a paste when digest owns the input; true when it took it.
func (a *boardApp) digestPaste(text string) bool { return false }

// paintDigestOver paints over the finished frame, before the selection.
func (a *boardApp) paintDigestOver(buffer *tui.Buffer) {}

// boardDigest is the Digest feature's board state.
type boardDigest struct{}

// digestHints are the Activity tab's keys for the footer.
func (a *boardApp) digestHints(width int) []keyHint { return nil }

// activitySummaryChart is the summary band's height when it draws the
// chart (digest_dashboard/summary.rs CHART_BAND).
const activitySummaryChart = 8

// activityBands splits area into the summary band, the budgets strip and
// the rest (digest_dashboard.rs activity_bands). The budgets strip joins
// with tui-codex's allowance painter; until then it takes no rows.
func (a *boardApp) activityBands(area tui.Rect) [3]tui.Rect {
	band := min(uint16(3), area.Height)
	if area.Height >= 18 {
		band = activitySummaryChart
	}
	return [3]tui.Rect{tui.NewRect(area.X, area.Y, area.Width, band), tui.NewRect(area.X, area.Y+band, area.Width, 0),
		tui.NewRect(area.X, area.Y+band, area.Width, area.Height-band)}
}

// activityCharted is whether a summary band this tall draws the chart.
func activityCharted(band tui.Rect) bool { return band.Height >= activitySummaryChart }

// paintActivitySummary paints the summary band and budgets
// (digest_dashboard.rs paint_activity_summary).
func (a *boardApp) paintActivitySummary(buffer *tui.Buffer, layout activityLayout) {}

// paintActivityAgents paints Agents by TOK (digest_dashboard.rs).
func (a *boardApp) paintActivityAgents(buffer *tui.Buffer, area tui.Rect) {}
