package cli

import (
	"testing"
	"time"
)

// Native workspace_hook.rs insufficient_headroom_skips_capture_and_keeps_context
// and tmt-core workspace::hook_capture_allowed: a parent captures only when the
// remainder exceeds HOOK_CAPTURE_BOUND (200 ms + 1 s cleanup) plus HOOK_RESERVE.
func TestHookCaptureNeedsNativeHeadroom(t *testing.T) {
	for _, tc := range []struct {
		remaining time.Duration
		want      bool
	}{
		{400 * time.Millisecond, false},
		{1400 * time.Millisecond, false},
		{1400*time.Millisecond + 999*time.Microsecond, false},
		{1401 * time.Millisecond, true},
		{2 * time.Second, true},
	} {
		if got := hookCaptureAllowed(tc.remaining); got != tc.want {
			t.Errorf("hookCaptureAllowed(%s) = %t, want %t", tc.remaining, got, tc.want)
		}
	}
}

// Native provider_hook_command.rs absent_worker_budget_keeps_two_seconds and
// worker_budget_preserves_remaining_time_and_caps_direct_calls.
func TestHookWorkerDurationMatchesNative(t *testing.T) {
	for raw, want := range map[string]time.Duration{
		"": 2 * time.Second, "0": 0, "731": 731 * time.Millisecond, "2000": 2 * time.Second,
		"18446744073709551615": 2 * time.Second,
	} {
		if got := hookWorkerDuration(raw); got != want {
			t.Errorf("hookWorkerDuration(%q) = %s, want %s", raw, got, want)
		}
	}
}
