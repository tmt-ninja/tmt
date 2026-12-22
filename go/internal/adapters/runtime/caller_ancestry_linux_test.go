package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// procFSRunner drives the real Linux sys.ReadProcessStartsFromProc reader
// against a controlled procfs directory, allowing tests to step btime or
// mutate /proc/<pid>/stat between exact reads without launching ps.
type procFSRunner struct {
	t        *testing.T
	procRoot string
	hz       uint64
	names    map[int]string
	argv     map[int][]string
	reads    map[int]int
	onRead   func(pid, readCount int)
}

func newProcFSRunner(t *testing.T, btime uint64) *procFSRunner {
	t.Helper()
	r := &procFSRunner{
		t:        t,
		procRoot: t.TempDir(),
		hz:       100,
		names:    map[int]string{},
		argv:     map[int][]string{},
		reads:    map[int]int{},
	}
	r.setBtime(btime)
	return r
}

func (r *procFSRunner) setBtime(btime uint64) {
	r.t.Helper()
	body := fmt.Sprintf("cpu  0 0 0 0 0 0 0 0 0 0\nbtime %d\n", btime)
	if err := os.WriteFile(filepath.Join(r.procRoot, "stat"), []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *procFSRunner) setProc(pid, parent int, state byte, ticks uint64, name string, argv ...string) {
	r.t.Helper()
	dir := filepath.Join(r.procRoot, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	line := fmt.Sprintf("%d (%s) %c %d 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 %d 20\n",
		pid, filepath.Base(name), state, parent, ticks)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(line), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.names[pid] = name
	if len(argv) > 0 {
		r.argv[pid] = argv
	}
}

func (r *procFSRunner) removeProc(pid int) {
	r.t.Helper()
	if err := os.RemoveAll(filepath.Join(r.procRoot, strconv.Itoa(pid))); err != nil {
		r.t.Fatal(err)
	}
}

func (r *procFSRunner) Run(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
	r.t.Fatal("controlled Linux procfs test must not launch ps")
	return ports.Bounded{}, nil
}

func (r *procFSRunner) NativeProcessStarts(ctx context.Context, pids []int) ([]sys.ProcessStart, bool) {
	for _, pid := range pids {
		r.reads[pid]++
		if r.onRead != nil {
			r.onRead(pid, r.reads[pid])
		}
	}
	return sys.ReadProcessStartsFromProc(ctx, r.procRoot, r.hz, pids)
}

func (r *procFSRunner) NativeProcessName(_ context.Context, pid int) (string, sys.ArgsStatus) {
	if name, ok := r.names[pid]; ok {
		return name, sys.ArgsRead
	}
	return "", sys.ArgsUnreadable
}

func (r *procFSRunner) NativeProcessArgv(_ context.Context, pid int) ([]string, sys.ArgsStatus) {
	if argv, ok := r.argv[pid]; ok {
		return argv, sys.ArgsRead
	}
	return nil, sys.ArgsUnreadable
}

func seedProcChain(r *procFSRunner) {
	r.setProc(1000, 900, 'S', 40_050, "tmt", "tmt", "whoami")
	r.setProc(900, 700, 'S', 30_025, "/opt/bin/codex", "/opt/bin/codex")
	r.setProc(700, 1, 'S', 20_000, "tmux", "tmux")
}

func TestLinuxProcFSWalkSurvivesWallClockStepForwardAndBackward(t *testing.T) {
	const baseBoot = 1_700_000_000
	for _, tc := range []struct {
		name     string
		nextBoot uint64
	}{
		{"forward step", baseBoot + 3_600},
		{"backward step", baseBoot - 3_600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Unnamed walk: step btime before the second read of the chain.
			r := newProcFSRunner(t, baseBoot)
			seedProcChain(r)
			r.onRead = func(pid, count int) {
				if pid == 1000 && count == 2 {
					r.setBtime(tc.nextBoot)
				}
			}
			got, err := (Observer{Process: r}).CallerAncestry(soonContext(t), 1000)
			if err != nil || !slices.Equal(got, []int{1000, 900, 700, 1}) {
				t.Fatalf("CallerAncestry across %s = %v, %v", tc.name, got, err)
			}
			for _, pid := range []int{1000, 900, 700} {
				if r.reads[pid] != 2 {
					t.Fatalf("pid %d read %d times, want 2 (no retry)", pid, r.reads[pid])
				}
			}

			// Named walk (ReadCallerProcessTable + Commands).
			named := newProcFSRunner(t, baseBoot)
			seedProcChain(named)
			named.onRead = func(pid, count int) {
				if pid == 1000 && count == 2 {
					named.setBtime(tc.nextBoot)
				}
			}
			table, err := (Observer{Process: named}).ReadCallerProcessTable(soonContext(t))
			if err != nil {
				t.Fatal(err)
			}
			cmds, err := table.Commands(1000)
			if err != nil || !slices.Equal(cmds, []string{"tmt", "codex", "tmux"}) {
				t.Fatalf("Commands across %s = %q, %v", tc.name, cmds, err)
			}

			// processText: step btime between before-read and after-read.
			textRunner := newProcFSRunner(t, baseBoot)
			seedProcChain(textRunner)
			textRunner.onRead = func(pid, count int) {
				if pid == 900 && count == 2 {
					textRunner.setBtime(tc.nextBoot)
				}
			}
			args, err := (Observer{Process: textRunner}).processText(soonContext(t), 900, psArgs, 1024)
			if err != nil || args != "/opt/bin/codex" {
				t.Fatalf("processText across %s = %q, %v", tc.name, args, err)
			}
			if textRunner.reads[900] != 2 {
				t.Fatalf("processText read pid 900 %d times, want 2", textRunner.reads[900])
			}

			// CodexDigestWorkerHost: step btime between initial attribution and recheck.
			hostRunner := newProcFSRunner(t, baseBoot)
			seedProcChain(hostRunner)
			hostRunner.onRead = func(pid, count int) {
				if pid == 900 && count == 2 {
					hostRunner.setBtime(tc.nextBoot)
				}
			}
			var host CodexDigestWorkerHost
			want := CodexDigestHostEvidence{Kind: CodexDigestHostIndependent, PID: 900}
			attribute := func() (CodexDigestHostEvidence, error) { return want, nil }
			if _, err := host.observe(soonContext(t), Observer{Process: hostRunner}, attribute); err != nil {
				t.Fatalf("initial host observe = %v", err)
			}
			if gotHost, err := host.observe(soonContext(t), Observer{Process: hostRunner}, attribute); err != nil || gotHost != want {
				t.Fatalf("rechecked host across %s = %+v, %v", tc.name, gotHost, err)
			}
		})
	}
}

func TestLinuxProcFSWalkStillRefusesMutationsWithNoRetry(t *testing.T) {
	const baseBoot = 1_700_000_000
	for _, tc := range []struct {
		name   string
		mutate func(r *procFSRunner)
	}{
		{
			name: "reused pid even with compensating btime",
			mutate: func(r *procFSRunner) {
				// Step btime back 3600s and advance ticks by 3600s so Seconds and Micros stay equal.
				r.setBtime(baseBoot - 3_600)
				r.setProc(900, 700, 'S', 30_025+360_000, "/opt/bin/codex", "/opt/bin/codex")
			},
		},
		{
			name: "changed parent",
			mutate: func(r *procFSRunner) {
				r.setBtime(baseBoot + 3_600)
				r.setProc(900, 500, 'S', 30_025, "/opt/bin/codex", "/opt/bin/codex")
			},
		},
		{
			name: "changed state to stopped",
			mutate: func(r *procFSRunner) {
				r.setBtime(baseBoot + 3_600)
				r.setProc(900, 700, 'T', 30_025, "/opt/bin/codex", "/opt/bin/codex")
			},
		},
		{
			name: "changed state to zombie",
			mutate: func(r *procFSRunner) {
				r.setProc(900, 700, 'Z', 30_025, "/opt/bin/codex", "/opt/bin/codex")
			},
		},
		{
			name: "process gone on second read",
			mutate: func(r *procFSRunner) {
				r.removeProc(900)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newProcFSRunner(t, baseBoot)
			seedProcChain(r)
			r.onRead = func(pid, count int) {
				if pid == 900 && count == 2 {
					tc.mutate(r)
				}
			}
			if got, err := (Observer{Process: r}).CallerAncestry(soonContext(t), 1000); !errors.Is(err, errCallerAncestry) {
				t.Fatalf("%s: got %v, %v; want errCallerAncestry", tc.name, got, err)
			}
			if r.reads[900] != 2 {
				t.Fatalf("%s: pid 900 read %d times, want 2 (no retry)", tc.name, r.reads[900])
			}
		})
	}
}

func TestLinuxProcFSPinnedAncestryOrdersByTicksAcrossWallClockStep(t *testing.T) {
	const baseBoot = 1_700_000_000
	// Forward btime step between reading child (1000) and parent (900):
	// parent's wall-clock Seconds > child's, but parent's ticks < child's.
	r := newProcFSRunner(t, baseBoot)
	seedProcChain(r)
	r.onRead = func(pid, _ int) {
		if pid == 900 {
			r.setBtime(baseBoot + 3_600)
		}
	}
	chain, err := (Observer{Process: r}).PinnedCallerAncestry(soonContext(t), 1000)
	if err != nil || len(chain) != 3 {
		t.Fatalf("PinnedCallerAncestry across forward step = %v, %v", chain, err)
	}

	// Backward btime step where parent has LATER ticks (reused PID), even though
	// parent's wall-clock Seconds < child's: must refuse.
	reused := newProcFSRunner(t, baseBoot)
	reused.setProc(1000, 900, 'S', 40_050, "tmt")
	reused.setProc(900, 1, 'S', 40_051, "codex")
	reused.onRead = func(pid, _ int) {
		if pid == 900 {
			reused.setBtime(baseBoot - 3_600)
		}
	}
	if chain, err := (Observer{Process: reused}).PinnedCallerAncestry(soonContext(t), 1000); err == nil {
		t.Fatalf("PinnedCallerAncestry admitted reused parent across backward step: %v", chain)
	}
}
