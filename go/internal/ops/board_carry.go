package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// Talk drafts in a reload's resume document: the words, the caret, the
// folded pastes with their labels, and each quote's source message.

func draftsJSON(drafts map[draftKey]composerDraft) []any {
	out := []any{}
	for _, key := range sortedDrafts(drafts) {
		draft := drafts[key]
		folds := []any{}
		for _, fold := range draft.text.Folds() {
			var quote any
			if source, ok := draft.inlineQuotes[fold.ID]; ok {
				quote = Obj("exact", source.exact, "start", uint64(source.start), "end", uint64(source.end), "sender", source.key.sender,
					"lead", source.key.lead, "squad", source.key.squad, "request", source.key.request, "kind", uint64(source.key.kind))
			}
			folds = append(folds, Obj("id", fold.ID, "start", uint64(fold.Source.Start), "end", uint64(fold.Source.End),
				"label", fold.Label, "expanded", fold.Expanded, "quote", quote))
		}
		out = append(out, Obj("sender", key.sender, "recipient", key.recipient, "text", draft.text.String(),
			"cursor", uint64(draft.text.Cursor()), "folds", folds, "keepReply", draft.keepReply))
	}
	return out
}

// carriedFields reads one object's members; bad records a missing or
// mistyped one.
type carriedFields struct {
	value any
	bad   bool
}

func (f *carriedFields) text(name string) string {
	text, ok := Str(Path(f.value, name))
	f.bad = f.bad || !ok
	return text
}

func (f *carriedFields) number(name string) int {
	number, ok := U64(Path(f.value, name))
	f.bad = f.bad || !ok || number > 1<<31
	return int(min(number, 1<<31))
}

func (f *carriedFields) flag(name string) bool {
	flag, ok := Bool(Path(f.value, name))
	f.bad = f.bad || !ok
	return flag
}

func (f *carriedFields) list(name string) []any {
	items, ok := Arr(Path(f.value, name))
	f.bad = f.bad || !ok
	return items
}

func decodeDrafts(value any) (map[draftKey]composerDraft, bool) {
	items, ok := Arr(value)
	if !ok {
		return nil, false
	}
	drafts := map[draftKey]composerDraft{}
	for _, item := range items {
		in := carriedFields{value: item}
		key := draftKey{in.text("sender"), in.text("recipient")}
		draft := composerDraft{keepReply: in.flag("keepReply")}
		var folds []tui.Fold
		for _, each := range in.list("folds") {
			at := carriedFields{value: each}
			fold := tui.Fold{ID: uint64(at.number("id")), Source: tui.ByteRange{Start: at.number("start"), End: at.number("end")},
				Label: at.text("label"), Expanded: at.flag("expanded")}
			folds = append(folds, fold)
			if quote := Path(each, "quote"); quote != nil {
				from := carriedFields{value: quote}
				if draft.inlineQuotes == nil {
					draft.inlineQuotes = map[uint64]quoteSource{}
				}
				draft.inlineQuotes[fold.ID] = quoteSource{exact: from.flag("exact"), start: from.number("start"), end: from.number("end"),
					key: messageKey{sender: from.text("sender"), lead: from.text("lead"), squad: from.text("squad"),
						request: from.text("request"), kind: exchangeKind(from.number("kind"))}}
				at.bad = at.bad || from.bad
			}
			in.bad = in.bad || at.bad
		}
		text, whole := tui.RestoreEditor(in.text("text"), in.number("cursor"), folds)
		if in.bad || !whole {
			return nil, false
		}
		draft.text = text
		drafts[key] = draft
	}
	return drafts, true
}
