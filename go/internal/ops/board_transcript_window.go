package ops

import "sort"

// The painter already has one anchor per visual row. Keep those rows and
// index the stable message headers once instead of splitting text on scroll.
func (r *renderedTranscript) indexWindow(seen map[string]bool) {
	r.keepIndex = make(map[string]int, len(r.keepable))
	for i, item := range r.keepable {
		r.keepIndex[item.key] = i
	}
	r.starts = make(map[string]int)
	for i, key := range r.anchors {
		if key != "" {
			r.starts[key] = i
		}
	}
	r.entryIDs = make(map[string]bool, len(r.timelineEntries))
	for _, id := range r.timelineEntries {
		r.entryIDs[id] = true
		if seen != nil && !seen[id] {
			r.newCount++
		}
	}
}

// A viewport belongs to the conversation, including while another member
// is selected. Walk back from its first row to the nearest message header.
type transcriptViewport struct {
	rendered *renderedTranscript
	row      int
	key      string
	delta    int
	// rows is how many rows the last frame showed from row on.
	rows int
	// top: the reader went to the very top, and goes on into an older page.
	top bool
}

func (v *transcriptViewport) selectRow(r *renderedTranscript, row int) {
	*v = transcriptViewport{rendered: r, row: row, rows: v.rows, top: v.top && row == 0}
	if v.top {
		return
	}
	if start := r.paneStart; start != nil && row < *start && *start < row+v.rows && r.anchors[*start] != "" {
		// An older page comes in between what stands above the stream and it.
		v.key, v.delta = r.anchors[*start], row-*start
		return
	}
	for i := min(row, len(r.anchors)-1); i >= 0; i-- {
		if key := r.anchors[i]; key != "" {
			v.key, v.delta = key, row-i
			return
		}
	}
	for i := row + 1; i < min(row+v.rows, len(r.anchors)); i++ {
		if key := r.anchors[i]; key != "" {
			v.key, v.delta = key, row-i
			return
		}
	}
}

func (v transcriptViewport) restore(r *renderedTranscript, fallback int) int {
	if v.rendered == nil && v.key == "" {
		return fallback
	}
	row, _ := v.place(r)
	return row
}

// place is where the first row in view is in r: by the header above it, else
// by the first header in view that r still has.
func (v transcriptViewport) place(r *renderedTranscript) (int, bool) {
	if start, ok := r.starts[v.key]; ok {
		return max(start+v.delta, 0), true
	}
	if v.key == "" || v.rendered == nil {
		return v.row, false
	}
	for i := v.row + 1; i < min(v.row+v.rows, len(v.rendered.anchors)); i++ {
		if key := v.rendered.anchors[i]; key != "" {
			if start, ok := r.starts[key]; ok && start >= i-v.row {
				return start - (i - v.row), true
			}
		}
	}
	return v.row, false
}

// Bodies are emitted in paint order, with headers and gaps between them.
func (r *renderedTranscript) answerAt(row int) *bodySpan {
	spans := r.timelineSpans
	i := sort.Search(len(spans), func(i int) bool { return spans[i].end > row })
	if i < len(spans) && spans[i].start <= row {
		return &spans[i]
	}
	return nil
}

// The picker needs the full list. Only visible rows can accept clicks.
func visibleKeepable(items []keepableReply, from, to int) []keepableReply {
	start := sort.Search(len(items), func(i int) bool { return items[i].end > from })
	end := start
	for end < len(items) && items[end].start < to {
		end++
	}
	return items[start:end]
}
