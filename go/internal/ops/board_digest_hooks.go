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

// paintDigestActivity paints the Activity tab's body.
func (a *boardApp) paintDigestActivity(buffer *tui.Buffer, area tui.Rect) {}

// digestHints are the Activity tab's keys for the footer.
func (a *boardApp) digestHints(width int) []keyHint { return nil }
