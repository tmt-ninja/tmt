package cli

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Native digest.rs:972-987 proves availability before it claims: the idle
// flush talk gives a recipient it already judged offline gets no delivery
// target, so flushIdleDigest stops after its identity-level reads.
func TestTalkFlushGivesAnOfflineRecipientNoDeliveryTarget(t *testing.T) {
	binding := &core.Binding{PaneID: "%1"}
	if got := talkFlushBinding(binding, true); got != nil {
		t.Fatalf("offline recipient kept the binding %+v", got)
	}
	if got := talkFlushBinding(binding, false); got != binding {
		t.Fatalf("live recipient lost its binding: %+v", got)
	}
	if got := talkFlushBinding(nil, false); got != nil {
		t.Fatalf("unbound recipient gained a binding: %+v", got)
	}
}
