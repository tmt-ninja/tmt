package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// Run the CLI with no inherited pane or socket, just as the scheduled
// workspace capture does. Only the recorded private server is eligible.
func (w *restoreWorld) captureAPI(ctx context.Context) (map[string]any, error) {
	res, err := clitest.RunSpec(ctx, ports.ProcessSpec{
		Path: w.rt.executable, Args: []string{"api"}, Dir: w.workspace, Env: w.env(restoreRun{outside: true}),
		Stdin: []byte(`{"version":1,"operation":"workspace.capture","input":{}}`), Timeout: 3 * time.Second, MaxOut: 1 << 20,
	})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 || len(res.Stderr) != 0 || res.Truncated {
		return nil, fmt.Errorf("api exit %d stdout=%q stderr=%q truncated=%t", res.ExitCode, res.Stdout, res.Stderr, res.Truncated)
	}
	var report map[string]any
	err = json.Unmarshal(res.Stdout, &report)
	return report, err
}

// captureThatRan answers with the first capture that read the host to its end.
// One that found the store held, or whose 200 ms ran out on a busy computer,
// saved nothing, so the snapshot still shows what was before it (#9202).
func (w *restoreWorld) captureThatRan(t *testing.T) map[string]any {
	t.Helper()
	for {
		resetCaptureAttempt(t, filepath.Dir(w.snapshotPath()))
		report, err := w.captureAPI(w.ctx)
		if err != nil {
			t.Fatal(err)
		}
		reasons, _ := report["reasons"].(map[string]any)
		switch {
		case fmt.Sprint(report["published"]) == "1" || reasons["unchanged"] != nil:
			return report
		case reasons["busy"] == nil && reasons["deadline"] == nil:
			t.Fatalf("the capture did not run: %v", report)
		}
		t.Logf("capture again, this one saved nothing: %v", report)
	}
}

func (w *restoreWorld) captureStage(deadline time.Time, meter string, changed bool, limit time.Duration, run func(context.Context) (map[string]any, error)) (map[string]any, error) {
	stage, detail := "unchanged acquisition", "unchanged capture"
	start := time.Now()
	ctx, cancel := context.WithTimeout(w.ctx, min(time.Until(deadline), limit))
	defer cancel()
	if changed {
		stage, detail = "changed-layout publication", "changed capture publishes through the real API"
		w.tmux("rename-window", "-t", meter, "capture-publish-control")
	}
	report, err := run(ctx)
	progress, failure := "none", "none"
	if report != nil {
		progress = fmt.Sprint(report)
	}
	if err != nil && ctx.Err() == nil {
		failure = err.Error()
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		tail := strings.TrimSpace(w.tmux("capture-pane", "-p", "-t", meter))
		return nil, fmt.Errorf("Stage %q failed after %s: %s: %w; Meter progress: %v; failure: %v; pane tail: %s", stage, time.Since(start), detail, err, progress, failure, tail)
	}
	return report, nil
}

func resetCaptureAttempt(t *testing.T, directory string) {
	t.Helper()
	path := filepath.Join(directory, "capture-attempt.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var attempt map[string]any
	if err := json.Unmarshal(data, &attempt); err != nil {
		t.Fatal(err)
	}
	attempt["attemptedAtMs"] = 0
	reset, err := json.Marshal(attempt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, reset, 0600); err != nil {
		t.Fatal(err)
	}
}

// logCaptureTiming says where a capture's time went when its report is not the
// expected one (#8695): a report of "deadline" alone cannot tell which part of
// the product's 200 ms budget ran long. The attempt stamp is written just
// before the host read. The commands include the unchanged capture's, so a
// single list-panes (and a negative time) means the budget ran out before this
// capture's read began.
func (w *restoreWorld) logCaptureTiming(t *testing.T, start time.Time, directory, trace string) {
	t.Helper()
	elapsed := time.Since(start)
	since := func(path string) string {
		info, err := os.Stat(path)
		if err != nil {
			return err.Error()
		}
		return info.ModTime().Sub(start).String()
	}
	t.Logf("capture call took %s; attempt stamped at +%s; last tmux command started at +%s; tmux commands: %q",
		elapsed, since(filepath.Join(directory, "capture-attempt.json")), since(trace), traceCommands(w.readFile(trace)))
}

// recoveryFile is one recovery file's name, bytes, mtime and file identity
// (os.SameFile compares the inode, so a rename-over rewrite is caught).
type recoveryFile struct {
	Name    string
	Bytes   string
	MtimeNs int64
	Info    os.FileInfo
}

func sameRecovery(before, after []recoveryFile) bool {
	return slices.EqualFunc(before, after, func(a, b recoveryFile) bool {
		return a.Name == b.Name && a.Bytes == b.Bytes && a.MtimeNs == b.MtimeNs && os.SameFile(a.Info, b.Info)
	})
}

func withCaptureWorld(t *testing.T, test func(*testing.T, *restoreWorld)) {
	t.Helper()
	withRestoreWorld(t, func(sub *testing.T, w *restoreWorld) {
		// The enclosing test runs this after the runtime subtest's cleanup.
		t.Cleanup(func() {
			for _, path := range []string{w.root, w.socket} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Errorf("fixture path survived cleanup: %s (%v)", path, err)
				}
			}
		})
		test(sub, w)
	})
}

// An unchanged 32-pane workspace is captured through the real api with one topology read, no ps and no
// recovery rewrite; a changed layout is the positive control that publishes.
// Each stage is a bounded wait named in its failure.
func TestWorkspaceCapturesAnUnchanged32PaneWorkspaceWithOneTopologyReadAndNoRecoveryRewrite(t *testing.T) {
	withCaptureWorld(t, func(t *testing.T, w *restoreWorld) {
		deadline := time.Now().Add(15*time.Second - 3*time.Second) // Reserve teardown time.
		bound := []string{w.pane}
		for index := 1; index < 8; index++ {
			bound = append(bound, w.createMockPane(fmt.Sprintf("meter-agent-%d", index)))
		}
		for index := 8; index < 31; index++ {
			w.createShellPane(fmt.Sprintf("meter-shell-%d", index))
		}
		meter := w.createShellPane("capture-meter")
		for index, pane := range bound {
			w.requireOK(w.runJSON(restoreRun{pane: pane}, nil, "name", fmt.Sprintf("Meter %d", index), "-s"), "name")
		}
		if panes := asMaps(w.readSnapshot()["panes"]); len(panes) != 32 {
			t.Fatalf("snapshot panes = %d, want 32", len(panes))
		}
		directory := filepath.Dir(w.snapshotPath())
		recovery := func() []recoveryFile {
			entries, err := os.ReadDir(directory)
			if err != nil {
				t.Fatal(err)
			}
			var files []recoveryFile
			for _, entry := range entries {
				if entry.Name() == "capture-attempt.json" {
					continue
				}
				path := filepath.Join(directory, entry.Name())
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, recoveryFile{entry.Name(), string(w.readFile(path)),
					info.ModTime().UnixNano(), info})
			}
			return files
		}
		before := recovery()

		trace := filepath.Join(w.root, "tmux-capture-trace.log")
		if err := os.WriteFile(trace, nil, 0600); err != nil {
			t.Fatal(err)
		}
		w.tmuxWrapper(restoreTmuxConfig{Trace: trace})
		psCalls, _ := w.countingPS()
		resetCaptureAttempt(t, directory)
		measured, err := w.captureStage(deadline, meter, false, 7*time.Second, w.captureAPI)
		if err != nil {
			t.Fatal(err)
		}
		jsonEqual(t, "unchanged report", measured, map[string]any{"attempted": 1, "published": 0, "skipped": 0,
			"reasons": map[string]any{"unchanged": 1}})
		commands := traceCommands(w.readFile(trace))
		if reads := len(slices.DeleteFunc(slices.Clone(commands), func(c string) bool { return c != "list-panes" })); reads != 1 {
			t.Fatalf("unchanged capture list-panes = %d, want 1 (%v)", reads, commands)
		}
		if calls := w.readFile(psCalls); len(calls) != 0 {
			t.Fatalf("the capture ran ps: %q", calls)
		}
		if after := recovery(); !sameRecovery(before, after) {
			t.Fatalf("an unchanged capture rewrote recovery files")
		}

		// The positive control: the same api path acquires and publishes.
		resetCaptureAttempt(t, directory)
		start := time.Now()
		published, err := w.captureStage(deadline, meter, true, 4*time.Second, w.captureAPI)
		if err != nil {
			w.logCaptureTiming(t, start, directory, trace)
			t.Fatal(err)
		}
		if fmt.Sprint(published["published"]) != "1" {
			w.logCaptureTiming(t, start, directory, trace)
		}
		jsonEqual(t, "changed report", published, map[string]any{"attempted": 1, "published": 1, "skipped": 0})
		changed := w.readFile(w.snapshotPath())
		for _, file := range before {
			if file.Name == "latest.json" && file.Bytes == string(changed) {
				t.Fatal("latest.json did not change")
			}
		}
		windows := asMaps(w.readSnapshot()["windows"])
		if !slices.ContainsFunc(windows, func(window map[string]any) bool { return window["name"] == "capture-publish-control" }) {
			t.Fatal("the published snapshot lacks the renamed window")
		}
		sum := sha256.Sum256(changed)
		digest := hex.EncodeToString(sum[:])
		if got := w.readFile(filepath.Join(directory, "auto-"+digest+".json")); string(got) != string(changed) {
			t.Fatal("auto-<digest>.json differs from latest.json")
		}
		var catalogue struct{ Entries []struct{ ID string } }
		if err := json.Unmarshal(w.readFile(filepath.Join(directory, "generations.json")), &catalogue); err != nil ||
			len(catalogue.Entries) == 0 || catalogue.Entries[len(catalogue.Entries)-1].ID != "g:"+digest {
			t.Fatalf("generations.json last entry = %+v, want g:%s", catalogue.Entries, digest)
		}
		commands = traceCommands(w.readFile(trace))
		if reads := len(slices.DeleteFunc(slices.Clone(commands), func(c string) bool { return c != "list-panes" })); reads != 2 {
			t.Fatalf("list-panes after publication = %d, want 2 (%v)", reads, commands)
		}
	})
}

// A stalled meter must fail inside the publication stage while its child
// is still live. The private server teardown owns that child, not the timeout.
func TestWorkspaceCaptureStalledPublicationProcess(t *testing.T) {
	withCaptureWorld(t, func(t *testing.T, w *restoreWorld) {
		start := time.Now()
		// Direct argv avoids an outer sh -c on Linux. The shell must
		// own the pane PID so exec transfers that PID to the stalled child.
		meter := w.tmuxTrim("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "e2e", "-n", "capture-meter", "-c", w.workspace,
			"/bin/bash", "--noprofile", "--norc", "-i")
		pidFile := filepath.Join(w.root, "stalled.pid")
		_, err := w.captureStage(start.Add(5*time.Second), meter, true, 1500*time.Millisecond, func(ctx context.Context) (map[string]any, error) {
			w.tmux("send-keys", "-t", meter, "-l", "echo $$ > "+shellWord(pidFile)+"; exec sleep 30")
			w.tmux("send-keys", "-t", meter, "Enter")
			// Wait for the actual pane command to finish. An early exit
			// must not be mistaken for a publication timeout.
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-tick.C:
					if !slices.Contains(strings.Fields(w.tmux("list-panes", "-a", "-F", "#{pane_id}")), meter) {
						return nil, fmt.Errorf("meter exited before deadline")
					}
				}
			}
		})
		if err == nil || time.Since(start) >= 5*time.Second {
			t.Fatalf("stalled stage: %v", err)
		}
		for _, part := range []string{`Stage "changed-layout publication" failed after`, "changed capture publishes through the real API", "context deadline exceeded", "Meter progress: none; failure: none; pane tail:"} {
			if !strings.Contains(err.Error(), part) {
				t.Fatal(err)
			}
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(w.readFile(pidFile))))
		if err != nil || strconv.Itoa(pid) != w.tmuxTrim("display-message", "-p", "-t", meter, "#{pane_pid}") {
			t.Fatal("stalled child not owned by meter pane", pid, err)
		}
		starts, ok := sys.ReadProcessStarts(w.ctx, []int{pid})
		if !ok || len(starts) != 1 || !processLive(w.ctx, pid, starts[0]) {
			t.Fatal("stall exited before teardown")
		}
		w.stop()
		if processLive(w.ctx, pid, starts[0]) {
			t.Fatal("stalled child outlived the fixture")
		}
	})
}
