//go:build darwin || linux

package runtime

import (
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestCallerAncestryUsesOneBoundedCompleteChain(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       []int
	}{
		{"complete", "101 71 caller\n71 1 pane shell\n1 0 init", []int{101, 71, 1}},
		{"unrelated malformed", "80 x ignored\n101 71 caller\n71 1 pane\n1 0 init", []int{101, 71, 1}},
		{"malformed on chain", "101 71 caller\n71 x pane\n1 0 init", nil},
		{"duplicate on chain", "101 71 caller\n71 1 pane\n71 2 stale\n1 0 init", nil},
		{"truncated", "101 71 caller\n1 0 init", nil},
		{"cyclic", "101 71 caller\n71 101 pane", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			observer := Observer{Process: ancestryRunner(func(spec ports.ProcessSpec) ports.Bounded {
				calls++
				if spec.MaxOut != ancestryLimit || !slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}) {
					t.Fatalf("ancestry query = %+v", spec)
				}
				return ports.Bounded{Stdout: []byte(tc.text)}
			})}
			got, err := observer.CallerAncestry(t.Context(), 101)
			if !slices.Equal(got, tc.want) || (err == nil) != (tc.want != nil) || calls != 1 {
				t.Fatalf("caller ancestry = %v, %v, query count %d", got, err, calls)
			}
		})
	}
}
