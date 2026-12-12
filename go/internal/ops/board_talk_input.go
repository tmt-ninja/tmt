package ops

// The Talk composer's input (app.rs compose_row and ask for Compose::Talk):
// a message to the selected agent, edited in the conversation's band.

// composeTalk opens the composer for target, named name, in squad.
func (a *boardApp) composeTalk(target OpsTarget, name, squad string) {
	var key *draftKey
	row := a.snapshot().Rows[target]
	if id, ok := Str(row.Get("id")); ok && a.view.meID != nil {
		key = &draftKey{sender: *a.view.meID, recipient: id}
	}
	a.input = &boardInput{compose: composeTalk, to: name, squad: squad, target: &target, draftKey: key}
	// The validated message path reveals and focuses its conversation.
	if message := a.messageTarget(); message != nil && *message == target {
		a.focus = 1
	}
}

// composerFocused: the Talk input owns the keys in the composer band.
func (a *boardApp) composerFocused() bool {
	projection := a.composerProjection()
	return projection != nil && projection.focused
}
