package core

import "encoding/json"

// StartedBesideKey is the identity metadata key of a start that somebody typed
// in another member's extra terminal. It stays until an extension that groups
// members has decided once what follows from that start.
const StartedBesideKey = "member.started-beside"

// StartedBeside names the owner of that terminal, and when the start was.
type StartedBeside struct {
	OwnerID IdentityID `json:"ownerId"`
	AtMs    uint64     `json:"atMs"`
}

// Document is the metadata value; one start has exactly one.
func (s StartedBeside) Document() string {
	document, _ := json.Marshal(s) // Two plain fields always encode.
	return string(document)
}

// ReadStartedBeside is nil for a value that Core did not write.
func ReadStartedBeside(document string) *StartedBeside {
	var started StartedBeside
	if json.Unmarshal([]byte(document), &started) != nil || !IsCanonicalIdentityID(string(started.OwnerID)) || started.AtMs == 0 {
		return nil
	}
	return &started
}
