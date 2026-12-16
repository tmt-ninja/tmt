package colabdecoder

import (
	"bytes"
	"maps"

	"github.com/reearth/ygo/crdt"
)

// rebuildContent re-encodes one writer's complete content document with its
// deleted content collected, keeping every client clock, and admits the
// result only when a fresh document built from it projects the same page at
// the same state vector and encodes back to the same update.
func rebuildContent(doc *crdt.Doc, inputs [][]byte) ([]byte, error) {
	before, err := project(doc, "content")
	if err != nil {
		return nil, err
	}
	// Apply the complete stream in one transaction. Applying each chunk
	// separately leaves adjacent text structs split at transport boundaries
	// that a fresh checkpoint replay coalesces.
	merged, err := crdt.MergeUpdatesV1(inputs...)
	if err != nil {
		return nil, ErrRejected
	}
	collected, err := collectedState("content", [][]byte{merged})
	if err != nil {
		return nil, err
	}
	encoded, err := canonicalUpdate(collected)
	if err != nil {
		return nil, err
	}
	candidate := crdt.New(crdt.WithGC(true))
	declare(candidate, "content")
	if crdt.ApplyUpdateV1(candidate, encoded, nil) != nil {
		return nil, ErrRejected
	}
	replayed, err := canonicalUpdate(crdt.EncodeStateAsUpdateV1(candidate, nil))
	if err != nil {
		return nil, err
	}
	after, err := project(candidate, "content")
	if err != nil || !bytes.Equal(appendJSON(nil, before), appendJSON(nil, after)) ||
		!maps.Equal(candidate.StateVector(), doc.StateVector()) ||
		!bytes.Equal(replayed, encoded) {
		return nil, ErrRejected
	}
	return encoded, nil
}
