//go:build darwin || linux

package runtime

import (
	"slices"
	"strings"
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

func TestPinnedCallerAncestryUsesExactBoundedLinks(t *testing.T) {
	const child = "101 71 Tue Jan 2 01:00:00 2024 S"
	const parent = "71 1 Tue Jan 2 00:00:00 2024 T"
	const init = "1 0 Mon Jan 1 00:00:00 2024 R"
	for _, scenario := range []struct {
		name      string
		parent    string
		exit      int
		truncated bool
		want      []int
	}{
		{name: "complete", parent: parent, want: []int{101, 71, 1}},
		{name: "wrong PID", parent: strings.Replace(parent, "71", "72", 1)},
		{name: "later parent", parent: strings.Replace(parent, "00:00:00", "02:00:00", 1)},
		{name: "multiple rows", parent: parent + "\n" + init},
		{name: "cycle", parent: strings.Replace(parent, "71 1 ", "71 101 ", 1)},
		{name: "vanished", parent: parent, exit: 1},
		{name: "truncated", parent: parent, truncated: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var calls []string
			obs := Observer{Process: ancestryRunner(func(spec ports.ProcessSpec) ports.Bounded {
				if spec.Path != "/bin/ps" || spec.Timeout <= 0 || spec.MaxOut != probeLimit ||
					len(spec.Args) != 10 || !slices.Equal(spec.Args[2:], []string{"-o", "pid=", "-o", "ppid=", "-o", "lstart=", "-o", "stat="}) ||
					spec.Args[0] != "-p" {
					t.Fatalf("link query = %+v", spec)
				}
				pid := spec.Args[1]
				calls = append(calls, pid)
				switch pid {
				case "101":
					return ports.Bounded{Stdout: []byte(child)}
				case "71":
					return ports.Bounded{Stdout: []byte(scenario.parent), ExitCode: scenario.exit, Truncated: scenario.truncated}
				case "1":
					return ports.Bounded{Stdout: []byte(init)}
				default:
					t.Fatalf("queried an unrelated process: %s", pid)
					return ports.Bounded{}
				}
			})}
			chain, err := obs.PinnedCallerAncestry(t.Context(), 101)
			var got []int
			for _, link := range chain {
				got = append(got, link.PID)
			}
			wantCalls := []string{"101", "71"}
			if scenario.want != nil {
				wantCalls = append(wantCalls, "1")
			}
			if (err == nil) != (scenario.want != nil) || !slices.Equal(got, scenario.want) || !slices.Equal(calls, wantCalls) {
				t.Fatalf("pinned chain = %v, error %v, calls %v", chain, err, calls)
			}
		})
	}
}
