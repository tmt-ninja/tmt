package pairing

import (
	"context"
	"testing"
	"time"
)

// A device that shows its words and waits for the owner keeps this run.
func TestAWaitingDeviceKeepsInvitesBusy(t *testing.T) {
	n := &Invites{}
	idle := func() bool {
		t.Helper()
		ran := false
		done, err := n.WhileIdle(time.Now().Add(time.Second), func() (bool, error) { ran = true; return true, nil })
		if err != nil || done != ran {
			t.Fatalf("idle = %t, ran %t, %v", done, ran, err)
		}
		return ran
	}
	if !idle() {
		t.Fatal("no device waits, but the invitations are busy")
	}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); n.confirmed(ctx, "one", [32]byte{1}) }()
	for deadline := time.Now().Add(10 * time.Second); idle(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a waiting device does not keep the run")
		}
	}
	cancel()
	<-ended
	if !idle() {
		t.Fatal("the device left, but the invitations are busy")
	}
}
