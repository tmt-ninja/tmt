package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// The board's cron feature joins the shared frame through these hooks; the
// shared wiring files call each one at its place and own nothing else of cron.

// cronReadJobs are the read-lane jobs cron asks for after a frame.
func (a *boardApp) cronReadJobs() []LaneJob { return nil }

// cronViewed takes each board view the read lane loads.
func (a *boardApp) cronViewed(view *boardView) {}

// cronKey handles a key before the workspace keys; true when it took it.
func (a *boardApp) cronKey(key tui.KeyEvent) bool { return false }

// cronMouse handles a pointer event before the panels; true when it took it.
func (a *boardApp) cronMouse(event tui.MouseEvent) bool { return false }

// cronPaste takes a paste when cron owns the input; true when it took it.
func (a *boardApp) cronPaste(text string) bool { return false }

// paintCronOver paints over the finished frame, before the selection.
func (a *boardApp) paintCronOver(buffer *tui.Buffer) {}
