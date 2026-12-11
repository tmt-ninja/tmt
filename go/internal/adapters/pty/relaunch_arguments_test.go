package pty

import (
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestRelaunchArgumentsMatchNative(t *testing.T) {
	const id core.IdentityID = "60000000-0000-4000-8000-000000000010"
	for _, tc := range []struct {
		fresh bool
		want  []string
	}{
		{false, []string{"resume", "--host", "pty", "--", string(id)}},
		{true, []string{"resume", "--host", "pty", "--new", "--", string(id)}},
	} {
		if got := RelaunchArguments(id, tc.fresh); !slices.Equal(got, tc.want) {
			t.Fatalf("fresh=%t: %q, want %q", tc.fresh, got, tc.want)
		}
	}
}
