//go:build darwin || linux

package runtime

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const replacementStart = "ps-v1:Sun Nov 29 10:31:00 2026"

// replacementRunner answers one ps snapshot, a live or exited candidate, and
// Codex argv, and fails on any other probe.
func replacementRunner(t *testing.T, snapshot string, state string, argv map[int]string, calls *[]string) ancestryRunner {
	return func(spec ports.ProcessSpec) ports.Bounded {
		switch {
		case slices.Equal(spec.Args, []string{"-A", "-o", "pid=,ppid=,comm="}):
			if spec.MaxOut != ancestryLimit {
				t.Fatalf("snapshot bound %d", spec.MaxOut)
			}
			*calls = append(*calls, "snapshot")
			return ports.Bounded{Stdout: []byte(snapshot)}
		case len(spec.Args) == 6 && spec.Args[0] == "-p" && slices.Equal(spec.Args[2:], []string{"-o", "lstart=", "-o", "stat="}):
			*calls = append(*calls, "observe "+spec.Args[1])
			return ports.Bounded{Stdout: []byte("Sun Nov 29 10:31:00 2026 " + state)}
		case len(spec.Args) == 4 && spec.Args[1] == "args=":
			pid, _ := strconv.Atoi(spec.Args[3])
			*calls = append(*calls, "args "+spec.Args[3])
			text, ok := argv[pid]
			if !ok {
				t.Fatalf("argv of unexpected pid %d", pid)
			}
			return ports.Bounded{Stdout: []byte(text)}
		}
		t.Fatalf("unexpected process probe %q", spec.Args)
		return ports.Bounded{}
	}
}

// Native evidence.rs a_replacement_is_unique_only_on_a_snapshot_with_no_bad_row
// and a_bad_or_missing_row_on_the_walk_still_proves_nothing, for every driver
// with a native runtime (claude.rs, pi.rs, agy.rs observe_replacement).
func TestObserveReplacementIsUniqueOnlyOnASnapshotWithNoBadRow(t *testing.T) {
	for _, driver := range []core.DriverName{core.DriverClaude, "pi", core.DriverAgy} {
		name := string(driver)
		competing := "1 0 init\n10 1 sh\n20 10 " + name + "\n21 22 " + name + "\n22 10 sh\n"
		single := "1 0 init\n10 1 sh\n20 10 /opt/bin/" + name + "\n22 10 sh\n"
		for _, tc := range []struct {
			label, snapshot, state string
			want                   uint64
		}{
			{"single", single, "S", 20},
			{"pane is the provider", "1 0 init\n10 1 " + name + "\n", "S", 10},
			{"competing", competing, "S", 0},
			{"duplicate row", competing + "22 10 sh\n", "S", 0},
			{"duplicate provider row", single + "20 10 " + name + "\n", "S", 0},
			{"bad parent hides a provider", strings.Replace(competing, "21 22", "21 x", 1), "S", 0},
			{"row without a command", single + "90 1\n", "S", 0},
			{"unframed row", single + "bad row\n", "S", 0},
			{"nested same driver", "1 0 init\n10 1 sh\n20 10 " + name + "\n21 20 " + name + "\n", "S", 0},
			{"foreign pane", "1 0 init\n10 1 sh\n20 99 " + name + "\n99 1 sh\n", "S", 0},
			{"missing row on the walk", "1 0 init\n10 1 sh\n20 30 " + name + "\n", "S", 0},
			{"cycle", "10 1 sh\n20 30 " + name + "\n30 20 sh\n", "S", 0},
			{"other driver only", "1 0 init\n10 1 sh\n20 10 other\n", "S", 0},
			{"candidate exited", single, "Z", 0},
			{"candidate stopped", single, "T", 0},
		} {
			t.Run(name+"/"+tc.label, func(t *testing.T) {
				var calls []string
				o := Observer{Process: replacementRunner(t, tc.snapshot, tc.state, nil, &calls)}
				got, err := o.ObserveReplacement(t.Context(), 10, driver)
				want := core.ProcessIncarnation{}
				if tc.want != 0 {
					want = core.ProcessIncarnation{PID: tc.want, StartIdentity: replacementStart}
				}
				if err != nil || got != want {
					t.Fatalf("replacement = %+v (%v), want %+v; calls %v", got, err, want, calls)
				}
			})
		}
	}
}

// Native drivers/codex.rs observe_replacement: the one Codex under the pane is
// a replacement only when observe_host from it is Independent with its own pid.
func TestObserveCodexReplacementRequiresItsOwnIndependentHost(t *testing.T) {
	const snapshot = "1 0 init\n10 1 sh\n20 10 codex\n"
	for _, tc := range []struct {
		label, snapshot string
		argv            map[int]string
		want            uint64
	}{
		{"independent", snapshot, map[int]string{20: "codex --profile work"}, 20},
		{"app-server", snapshot, map[int]string{20: "codex app-server"}, 0},
		{"exec", snapshot, map[int]string{20: "/opt/bin/codex exec task"}, 20},
		{"two Codex processes under the pane", "1 0 init\n10 1 sh\n15 10 codex\n20 15 codex\n", nil, 0},
		{"pane inside a shared app-server", "1 0 init\n5 1 codex\n10 5 sh\n20 10 codex\n",
			map[int]string{20: "codex", 5: "codex app-server"}, 0},
		{"pane inside an independent Codex", "1 0 init\n5 1 codex\n10 5 sh\n20 10 codex\n",
			map[int]string{20: "codex", 5: "codex exec"}, 20},
		{"unparseable argv", snapshot, map[int]string{20: "node /x/codex.js"}, 0},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var calls []string
			o := Observer{Process: replacementRunner(t, tc.snapshot, "S", tc.argv, &calls)}
			got, err := o.ObserveReplacement(t.Context(), 10, core.DriverCodex)
			want := core.ProcessIncarnation{}
			if tc.want != 0 {
				want = core.ProcessIncarnation{PID: tc.want, StartIdentity: replacementStart}
			}
			if err != nil || got != want {
				t.Fatalf("replacement = %+v (%v), want %+v; calls %v", got, err, want, calls)
			}
		})
	}
}

func TestObserveReplacementReadsNothingWithoutANativeRuntimeOrPane(t *testing.T) {
	o := Observer{Process: ancestryRunner(func(spec ports.ProcessSpec) ports.Bounded {
		t.Fatalf("unexpected probe %q", spec.Args)
		return ports.Bounded{}
	})}
	for _, tc := range []struct {
		pane   uint64
		driver core.DriverName
	}{{10, core.DriverGemini}, {10, "unknown"}, {0, core.DriverClaude}, {1 << 31, core.DriverClaude}} {
		if got, err := o.ObserveReplacement(t.Context(), tc.pane, tc.driver); err != nil || got != (core.ProcessIncarnation{}) {
			t.Fatalf("%d %s = %+v, %v", tc.pane, tc.driver, got, err)
		}
	}
}

func TestObserveReplacementsUsesSingleSnapshot(t *testing.T) {
	const snapshot = "1 0 init\n10 1 sh\n20 10 codex\n"
	var calls []string
	o := Observer{Process: replacementRunner(t, snapshot, "S", map[int]string{20: "codex --profile work"}, &calls)}
	got, err := o.ObserveReplacements(t.Context(), 10, []core.DriverName{core.DriverClaude, core.DriverCodex, core.DriverAgy, "pi"})
	if err != nil {
		t.Fatal(err)
	}
	want := core.ProcessIncarnation{PID: 20, StartIdentity: replacementStart}
	if len(got) != 1 || got[core.DriverCodex] != want {
		t.Fatalf("replacements = %+v, want only codex=%+v", got, want)
	}
	snapshots := 0
	for _, call := range calls {
		if call == "snapshot" {
			snapshots++
		}
	}
	// One shared ps snapshot scans all four drivers, plus one snapshot inside
	// ObserveCodexDigestHost for the matched Codex candidate (2 total vs 5).
	if snapshots != 2 {
		t.Fatalf("ObserveReplacements took %d ps snapshots, want 2 (%v)", snapshots, calls)
	}
}
