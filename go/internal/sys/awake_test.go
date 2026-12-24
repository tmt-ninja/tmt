//go:build darwin || linux

package sys

import (
	"testing"
	"time"
)

func TestAwakeTimeAdvances(t *testing.T) {
	before := AwakeMs()
	time.Sleep(30 * time.Millisecond)
	if after := AwakeMs(); before == 0 || after < before+25 {
		t.Fatalf("awake %d ms, then %d ms", before, after)
	}
}
