package pty

import (
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestRelaunchArgumentsMatchNative(t *testing.T) {
	const id core.IdentityID = "60000000-0000-4000-8000-000000000010"
	for _, tc := range []struct {
		fresh, headless bool
		want            []string
	}{
		{false, true, []string{"resume", "--host", "headless", "--", string(id)}},
		{false, false, []string{"resume", "--host", "pty", "--", string(id)}},
		{true, false, []string{"resume", "--host", "pty", "--new", "--", string(id)}},
	} {
		if got := RelaunchArguments(id, tc.fresh, tc.headless); !slices.Equal(got, tc.want) {
			t.Fatalf("fresh=%t: %q, want %q", tc.fresh, got, tc.want)
		}
	}
}
