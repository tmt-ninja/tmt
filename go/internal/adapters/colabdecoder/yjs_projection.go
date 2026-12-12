package colabdecoder

import "github.com/reearth/ygo/crdt"

// applyProjectionUpdates is the child-side root admission step. Raw merge
// does not call it: a merge may carry pending dependencies and foreign roots
// without admitting either into a visible projection.
func applyProjectionUpdates(request Request) (*crdt.Doc, error) {
	doc := crdt.New(crdt.WithGC(false))
	var admit func(string) bool
	switch request.Namespace {
	case "content":
		doc.GetText("html")
		doc.GetMap("meta")
		admit = func(name string) bool { return name == "html" || name == "meta" || name == "blocks" }
	case "own":
		for _, name := range []string{"threads", "messages", "intents", "replies"} {
			doc.GetMap(name)
		}
		admit = func(name string) bool {
			switch name {
			case "threads", "messages", "intents", "replies":
				return true
			}
			return false
		}
	default:
		return nil, ErrRejected
	}

	if len(request.Baseline) != 0 {
		if err := crdt.ApplyUpdateV1(doc, request.Baseline, nil); err != nil {
			return nil, ErrRejected
		}
	}
	for _, update := range request.Updates {
		if err := crdt.ApplyUpdateV1(doc, update, nil); err != nil {
			return nil, ErrRejected
		}
	}
	if pending := doc.PendingStats(); pending.Items != 0 || pending.DeleteRanges != 0 {
		return nil, ErrRejected
	}
	if err := scanV1Roots(crdt.EncodeStateAsUpdateV1(doc, nil), admit); err != nil {
		return nil, err
	}
	return doc, nil
}
