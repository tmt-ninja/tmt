package cli

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// A turn end without consent publishes an event with no usage, learning or
// transcript follow-up, whatever the payload carried; with consent it
// carries usage and the payload's transcript path and still no learning.
func TestTurnEndFollowUpCarriesUsageOnlyWithConsent(t *testing.T) {
	source := "/provider/projects/p/session.jsonl"
	if got := turnEndFollowUp(false, &source); got != (core.HookCaptureFollowUp{}) {
		t.Fatalf("follow-up without consent = %+v, want none", got)
	}
	got := turnEndFollowUp(true, &source)
	if !got.Usage || got.Transcript == nil || *got.Transcript != source || got.Learning != nil {
		t.Fatalf("follow-up with consent = %+v", got)
	}
	if got := turnEndFollowUp(true, nil); !got.Usage || got.Transcript != nil || got.Learning != nil {
		t.Fatalf("follow-up with consent and no transcript = %+v", got)
	}
}
