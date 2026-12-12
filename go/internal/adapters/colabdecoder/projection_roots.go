package colabdecoder

import "errors"

// ErrRejected is a decoded update that cannot produce an admitted Colab projection.
var ErrRejected = errors.New("Colab decoder rejected the projection")

// rootShape describes both live aspects of a materialized Yjs root. Root names
// do not declare a type in an update, so a typed handle alone is insufficient.
type rootShape struct {
	MapEntries     int
	SequenceLength int
	PlainText      bool
}

type rootInventory struct {
	Roots               map[string]rootShape
	PendingUpdates      bool
	PendingDeleteRanges bool
}

func admitProjectionRoots(namespace string, inventory rootInventory, meta map[string]any) error {
	if inventory.PendingUpdates || inventory.PendingDeleteRanges {
		return ErrRejected
	}
	roots := inventory.Roots
	switch namespace {
	case "content":
		return admitContentRoots(roots, meta)
	case "own":
		if len(roots) != 4 {
			return ErrRejected
		}
		for _, name := range []string{"threads", "messages", "intents", "replies"} {
			if root, found := roots[name]; !found || root.SequenceLength != 0 {
				return ErrRejected
			}
		}
		return nil
	default:
		return ErrRejected
	}
}

func admitContentRoots(roots map[string]rootShape, meta map[string]any) error {
	html, htmlPresent := roots["html"]
	metadata, metaPresent := roots["meta"]
	if !htmlPresent || html.MapEntries != 0 || !html.PlainText ||
		!metaPresent || metadata.SequenceLength != 0 {
		return ErrRejected
	}

	pageType, _ := meta["pageType"].(string)
	_, hasPageType := meta["pageType"]
	for name, root := range roots {
		switch name {
		case "html", "meta":
		case "blocks":
			if root.SequenceLength != 0 || (pageType != "blocks" && (hasPageType || root.MapEntries != 0)) {
				return ErrRejected
			}
		default:
			return ErrRejected
		}
	}
	return nil
}
