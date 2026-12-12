package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// The quota Details modal's opening and input (home/limits/detail.rs,
// app.rs overlay_input): Esc or q closes; other events scroll its body.
// It is a peek: an outside press closes it and still lands beneath.

func (a *boardApp) openQuotaDetails() {
	if a.snapshot() == nil || a.loading {
		a.say("Subscription details are available in Overview and Digest after loading.")
		return
	}
	a.quotaDetails = &quotaDetails{}
}

func (a *boardApp) quotaDetailsEvent(event tui.Event) {
	if event.Kind == tui.EventKey && event.Key.Kind != tui.KeyRelease &&
		(event.Key.Code.Kind == tui.KeyEsc || event.Key.Code == tui.CharKey('q')) {
		a.quotaDetails = nil
		return
	}
	if ui := a.quotaDetails.ui; ui != nil && ui.list.Scroll.Viewport().Height > 0 {
		ui.list.Scroll.Input(event)
	}
}

// quotaDetailsMouse takes presses inside the modal; an outside press
// closes it and reports false so the press lands, unless an input is open.
func (a *boardApp) quotaDetailsMouse(event tui.MouseEvent) bool {
	if left(event, tui.MouseDown) {
		if outer := a.quotaDetails.outer(); outer == nil || !outer.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			a.quotaDetails = nil
			return a.input != nil
		}
	}
	a.quotaDetailsEvent(tui.Event{Kind: tui.EventMouse, Mouse: event})
	return true
}

func (d *quotaDetails) outer() *tui.Rect {
	if d.ui == nil {
		return nil
	}
	return d.ui.outer()
}
