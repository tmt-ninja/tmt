package ops

import (
	"cmp"
	"slices"
	"strings"
)

// The place of a reader further up in a chat: it stays while the filter goes
// on and off and over a reload, until the reader moves.

// chatPlace is the first row in view, counted from a message's header.
type chatPlace struct {
	key   string
	delta int
}

// carriedPlace is one from before a reload; pages and cursor bound the search
// for its message.
type carriedPlace struct {
	chatPlace
	pages  int
	cursor *recentCursor
}

// carriedPages is how many older pages a reload reads to find a place.
const carriedPages = 40

// savedPlace is one chat's place in a reload's resume document.
type savedPlace struct {
	viewer, agent string
	chatPlace
}

// placed is the first row in view, by the header above it that wanted admits,
// or by the first one below it at the top of a chat.
func (v *transcriptViewport) placed(wanted func(key string) bool) *chatPlace {
	if v.rendered == nil {
		return nil
	}
	anchors := v.rendered.anchors
	for i := min(v.row, len(anchors)-1); i >= 0; i-- {
		if anchors[i] != "" && wanted(anchors[i]) {
			return &chatPlace{anchors[i], v.row - i}
		}
	}
	for i := v.row + 1; i < len(anchors); i++ {
		if anchors[i] != "" && wanted(anchors[i]) {
			return &chatPlace{anchors[i], v.row - i}
		}
	}
	return nil
}

// throughFilter goes back to where the reader was before the filter was last
// pressed, else to the nearest message that is shown now.
func (v *transcriptViewport) throughFilter(next *renderedTranscript, before **chatPlace) {
	back := *before
	*before = v.placed(func(string) bool { return true })
	if back != nil {
		if _, held := next.starts[back.key]; held {
			v.key, v.delta = back.key, back.delta
			return
		}
	}
	v.nearest(next)
}

// committedAnchor: another process gives this message the same key.
func committedAnchor(key string) bool {
	return strings.HasPrefix(key, "input ") || strings.HasPrefix(key, "reply ")
}

// places are those of every chat that the person reads further up.
func (c *convState) places() []savedPlace {
	var out []savedPlace
	for key, session := range c.sessions {
		if session.follow || !key.hasViewer {
			continue
		}
		place := session.viewport.placed(committedAnchor)
		if session.carried != nil {
			place = &session.carried.chatPlace
		}
		if place != nil {
			out = append(out, savedPlace{key.viewer, key.agent, *place})
		}
	}
	slices.SortFunc(out, func(a, b savedPlace) int {
		return cmp.Or(strings.Compare(a.agent, b.agent), strings.Compare(a.viewer, b.viewer))
	})
	return out
}

func (c *convState) restorePlaces(places []savedPlace) {
	for _, each := range places {
		session := c.session(keyOf(&each.viewer, each.agent))
		session.setFollow(false)
		session.carried = &carriedPlace{chatPlace: each.chatPlace}
	}
}

// seekCarried puts the reader back once the message is here, and reads older
// pages until then. One that Core no longer has leaves the chat at its end.
func (s *convSession) seekCarried(a *boardApp) {
	c := s.carried
	if c == nil || s.rendered == nil {
		return
	}
	if _, held := s.rendered.starts[c.key]; held {
		s.viewport = transcriptViewport{key: c.key, delta: c.delta, rows: s.viewport.rows}
		s.carried = nil
		return
	}
	if a.paneOutputEnabled() && (s.olderDemand || !s.paneFresh || s.stale) {
		return
	}
	if s.paneFailure == answerOK && s.paneOutput.kind == observationObserved && c.pages < carriedPages {
		if cursor := s.paneOutput.page.cursor(); cursor != nil && !cursorsEqual(c.cursor, cursor) {
			c.cursor, s.olderDemand = cursor, true
			c.pages++
			return
		}
	}
	s.setFollow(true)
}

func placesJSON(places []savedPlace) []any {
	out := []any{}
	for _, each := range places {
		// How far below its header the first row is, or above the first header.
		below, above := uint64(max(each.delta, 0)), uint64(max(-each.delta, 0))
		out = append(out, Obj("viewer", each.viewer, "agent", each.agent, "message", each.key, "below", below, "above", above))
	}
	return out
}

func decodePlaces(value any) ([]savedPlace, bool) {
	items, ok := Arr(value)
	if !ok {
		return nil, false
	}
	var out []savedPlace
	for _, item := range items {
		in := carriedFields{value: item}
		place := savedPlace{in.text("viewer"), in.text("agent"), chatPlace{in.text("message"), in.number("below") - in.number("above")}}
		if in.bad {
			return nil, false
		}
		out = append(out, place)
	}
	return out, true
}

// pageChat scrolls the selected member's chat by a page, whatever has the
// keys. False without an open chat: then the keys belong to the list.
func (a *boardApp) pageChat(up bool) bool {
	c, selected := &a.conversation, a.workspace.Selected
	if a.tab != TabAgents || a.rightTab != RightTalk || a.flow.open || c.screenMode || selected == nil || selected.Kind != TargetMember ||
		!a.scrollVisible(PaneReplies) {
		return false
	}
	if c.active == nil || c.active.agent != selected.Identity {
		return true // the chat of a member that was just selected is not drawn yet
	}
	pages := 1
	if up {
		pages = -1
	}
	a.scrollPane(PaneReplies, scrollStep{pages: pages})
	return true
}
