//go:build darwin || linux

package runtime

import (
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestObserveClaudeReplacementRequiresGoneAndUniquePaneProcess(t *testing.T) {
	const oldStart = "ps-v1:Sun Nov 29 10:30:00 2026"
	const newStart = "ps-v1:Sun Nov 29 10:31:00 2026"
	const rows = "10 1 sh\n20 10 /opt/claude\n99 1 other\n"
	old := core.ProcessIncarnation{PID: 30, StartIdentity: oldStart}
	for _, tt := range []struct {
		name, oldState, snapshot, candidate string
		wantSnapshot, wantCandidate         bool
		want                                core.ProcessIncarnation
	}{
		{"replacement", "Z", rows, "S", true, true, core.ProcessIncarnation{PID: 20, StartIdentity: newStart}},
		{"incumbent alive", "S", rows, "S", false, false, core.ProcessIncarnation{}},
		{"incumbent suspended", "T", rows, "S", false, false, core.ProcessIncarnation{}},
		{"incumbent unknown", "?", rows, "S", false, false, core.ProcessIncarnation{}},
		{"ambiguous", "Z", rows + "21 10 claude\n", "S", true, false, core.ProcessIncarnation{}},
		{"bad unrelated row", "Z", rows + "88 invalid\n", "S", true, false, core.ProcessIncarnation{}},
		{"foreign pane", "Z", "10 1 sh\n20 99 claude\n99 1 sh\n", "S", true, false, core.ProcessIncarnation{}},
		{"candidate exited", "Z", rows, "Z", true, true, core.ProcessIncarnation{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			o := Observer{Process: ancestryRunner(func(spec ports.ProcessSpec) ports.Bounded {
				if slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}) {
					calls = append(calls, "snapshot")
					if spec.MaxOut != ancestryLimit {
						t.Fatalf("unexpected snapshot bound %d", spec.MaxOut)
					}
					return ports.Bounded{Stdout: []byte(tt.snapshot)}
				}
				if slices.Equal(spec.Args, []string{"-p", "30", "-o", "lstart=", "-o", "stat="}) {
					calls = append(calls, "incumbent")
					return ports.Bounded{Stdout: []byte("Sun Nov 29 10:30:00 2026 " + tt.oldState)}
				}
				if slices.Equal(spec.Args, []string{"-p", "20", "-o", "lstart=", "-o", "stat="}) {
					calls = append(calls, "candidate")
					return ports.Bounded{Stdout: []byte("Sun Nov 29 10:31:00 2026 " + tt.candidate)}
				}
				t.Fatalf("unexpected process probe %q", spec.Args)
				return ports.Bounded{}
			})}
			got, err := o.ObserveClaudeReplacement(t.Context(), 10, old)
			if err != nil || got != tt.want {
				t.Fatalf("replacement = %+v (%v), want %+v", got, err, tt.want)
			}
			wantCalls := []string{"incumbent"}
			if tt.wantSnapshot {
				wantCalls = append(wantCalls, "snapshot")
			}
			if tt.wantCandidate {
				wantCalls = append(wantCalls, "candidate")
			}
			if !slices.Equal(calls, wantCalls) {
				t.Fatalf("process probes = %v, want %v", calls, wantCalls)
			}
		})
	}
}
