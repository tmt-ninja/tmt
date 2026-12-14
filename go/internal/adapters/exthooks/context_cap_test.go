//go:build !contextcapfixture

package exthooks

import (
	"testing"
	"time"
)

// The shipped build keeps native extension_hooks.rs's 300 ms context cap;
// only the contextcapfixture test build raises it.
func TestShippedContextCapIsNatives(t *testing.T) {
	if contextDeadline != 300*time.Millisecond {
		t.Fatalf("context cap = %v, want native's 300ms", contextDeadline)
	}
}
