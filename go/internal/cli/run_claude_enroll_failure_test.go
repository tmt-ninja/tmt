package cli

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
)

// claude-channel :389 (:479) met Go's Codex wording on a Claude enrollment
// failure. Native run_command/channel.rs enrollment_failure :149-157 codes by
// ChannelError kind and shows the error's own text (runtime/channel.rs
// Display :359-393).
func TestClaudeEnrollmentFailureIsNativeChannelErrorText(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: launch owner is unverified", channel.ErrEnrollment), "The channel enrollment could not be recorded."},
		{channel.ErrOccupied, "An earlier channel enrollment of this binding may still be in use or cannot be verified."},
		{channel.ErrPathTooLong, "The channel socket path is too long for a Unix socket."},
		{channel.ErrUnattributed, "The pane this launch runs in cannot be identified, so its channel enrollment could not be recorded."},
		{errors.New("core executable"), "The channel enrollment could not be recorded."},
	} {
		got := claudeEnrollmentFailure(tc.err)
		if got == nil || got.Code != "CHANNEL_UNAVAILABLE" || got.Message != tc.want || got.Status != 1 {
			t.Fatalf("claude enrollment failure for %v = %+v, want CHANNEL_UNAVAILABLE %q", tc.err, got, tc.want)
		}
	}
}
