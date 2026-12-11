//go:build darwin || linux

package channel

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const otherBinding = "30000000-0000-4000-8000-000000000003"

func TestClaudePasteEvidenceSurvivesBindingReplacement(t *testing.T) {
	in := fixtureEnrollment(t)
	address := PaneAddress{Server: in.Binding.Server, PaneID: in.Binding.PaneID, PanePID: in.Binding.PanePID}
	dir, record := fixtureChannelRecord(t, in)
	// An unattributed record must not block an unrelated pane.
	unknown := record
	unknown.BindingID = otherBinding
	unknown.Pane = nil
	if err := dir.writeClaude(unknown); err != nil {
		t.Fatal(err)
	}

	calls := 0
	runner := testRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		return ports.Bounded{Stdout: []byte("Sat Jan  1 00:00:00 2000 T\n")}, nil
	})
	for _, binding := range []string{"", otherBinding} {
		got, err := ClaudePaneEvidence(t.Context(), runner, in.Root, address, core.BindingID(binding))
		if err != nil || !got.Enrolled || got.Record != recordPath(in.Root, testBinding) {
			t.Fatalf("paste evidence for %q = %+v, %v", binding, got, err)
		}
	}
	if calls != 2 {
		t.Fatalf("probed %d records, want only the attributed stopped process per call", calls)
	}
	other := address
	other.Server.StartTime += "1"
	got, err := ClaudePaneEvidence(t.Context(), runner, in.Root, other, "")
	if err != nil || got.Enrolled || calls != 2 || !slices.Equal(got.Skipped, []string{recordPath(in.Root, otherBinding)}) {
		t.Fatalf("other server evidence = %+v, %v, probes=%d", got, err, calls)
	}
}

func TestClaudePasteEvidenceDistinguishesEndedAndUnconfirmed(t *testing.T) {
	in := fixtureEnrollment(t)
	dir, current := fixtureChannelRecord(t, in)
	address := PaneAddress{Server: in.Binding.Server, PaneID: in.Binding.PaneID, PanePID: in.Binding.PanePID}
	ended := reusedProcess()
	_, err := ClaudePaneEvidence(t.Context(), ended, in.Root, address, "")
	if err == nil || !strings.Contains(err.Error(), recoverCommand(testBinding, current.Generation)) {
		t.Fatalf("unconfirmed record allowed paste: %v", err)
	}
	// A recorded Claude parent stands in for the unpublished foreground.
	current.Claude = &processRecord{PID: 9876, Start: testStart}
	if err := dir.writeClaude(current); err != nil {
		t.Fatal(err)
	}
	if got, err := ClaudePaneEvidence(t.Context(), ended, in.Root, address, ""); err != nil || got.Enrolled {
		t.Fatalf("ended evidence = %+v, %v", got, err)
	}
	if err := os.WriteFile(recordPath(in.Root, testBinding), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	check, err := ClaudePaneEvidence(t.Context(), ended, in.Root, address, testBinding)
	var evidenceErr *EvidenceError
	if check.Enrolled || !errors.As(err, &evidenceErr) || evidenceErr.Fault != ChannelInvalidRecord {
		t.Fatalf("invalid current record permitted paste: %+v, %v", check, err)
	}
}

func TestClaudeRecoveryPreservesLiveUnknownAndChangedEnrollments(t *testing.T) {
	in := fixtureEnrollment(t)
	dir, record := fixtureChannelRecord(t, in)
	observe := func(line string) testRunner {
		return func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			return ports.Bounded{Stdout: []byte(line)}, nil
		}
	}
	for _, tc := range []struct {
		runner testRunner
		want   error
	}{
		{observe("Sat Jan  1 00:00:00 2000 T\n"), ErrEnrollmentLive},
		{observe("invalid output"), ErrEnrollmentUnverifiable},
	} {
		if result, err := RecoverClaude(t.Context(), tc.runner, in.Root, testBinding, record.Generation); result.Recovered || !errors.Is(err, tc.want) {
			t.Fatalf("recover = %+v, %v, want %v", result, err, tc.want)
		}
	}
	replaced := record
	replaced.Foreground = &processRecord{PID: 9876, Start: testStart}
	calls := 0
	replacing := testRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		if calls == 1 {
			if err := dir.writeClaude(replaced); err != nil {
				t.Fatal(err)
			}
		}
		return reusedProcess().Run(ctx, spec)
	})
	if got, err := RecoverClaude(t.Context(), replacing, in.Root, testBinding, record.Generation); got.Recovered || !errors.Is(err, ErrEnrollmentChanged) {
		t.Fatalf("recovery ignored update: %+v, %v", got, err)
	}
	if got, err := dir.readClaude(testBinding); err != nil || got == nil || !sameRecord(*got, replaced) {
		t.Fatalf("updated record = %+v, %v", got, err)
	}
}

func TestRecoveryRemovesOnlyTheNamedEnrollmentAndSocket(t *testing.T) {
	for _, socket := range []bool{false, true} {
		name := "regular file"
		if socket {
			name = "socket"
		}
		t.Run(name, func(t *testing.T) {
			in := fixtureEnrollment(t)
			dir, record := fixtureChannelRecord(t, in)
			path := socketPath(in.Root, testBinding)
			if socket {
				listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
				if err != nil {
					t.Fatal(err)
				}
				listener.SetUnlinkOnClose(false)
				if err := listener.Close(); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			runner := reusedProcess()
			inspection, err := InspectClaude(t.Context(), runner, in.Root, testBinding)
			if err != nil || inspection == nil || inspection.State != EnrollmentUnconfirmed || inspection.Recover == nil ||
				!strings.Contains(inspection.Verification, "pane %7") || inspection.ForegroundRecorded ||
				inspection.Processes[0].State != "gone" {
				t.Fatalf("inspect = %+v, %v", inspection, err)
			}
			if _, err := dir.root.Lstat(lockName); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("inspection touched lock: %v", err)
			}
			if _, err := RecoverClaude(t.Context(), runner, in.Root, testBinding, otherBinding); !errors.Is(err, ErrEnrollmentChanged) {
				t.Fatalf("wrong generation recovered: %v", err)
			}
			result, err := RecoverClaude(t.Context(), runner, in.Root, testBinding, record.Generation)
			if err != nil || !result.Recovered || !slices.Equal(result.Removed, inspection.Removes) ||
				result.Kept == nil || !slices.Equal(*result.Kept, inspection.Keeps) {
				t.Fatalf("recovery = %+v, %v", result, err)
			}
			_, err = dir.root.Lstat(filepath.Base(path))
			if socket && !errors.Is(err, fs.ErrNotExist) || !socket && err != nil {
				t.Fatalf("socket name %s: %v", name, err)
			}
			if _, err := dir.root.Lstat(lockName); err != nil {
				t.Fatalf("recovery removed lock: %v", err)
			}
			if result, err := RecoverClaude(t.Context(), runner, in.Root, testBinding, record.Generation); err != nil || result.Recovered {
				t.Fatalf("repeat recovery = %+v, %v", result, err)
			}
		})
	}
}

func fixtureChannelRecord(t *testing.T, in ClaudeEnrollment) (*channelDir, claudeRecord) {
	t.Helper()
	dir, err := openChannelDir(in.Root, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dir.close)
	pane := recordedPane(in.Binding)
	record := claudeRecord{
		Version: 1, BindingID: testBinding, IdentityID: testIdentity, Generation: launchGeneration(),
		LaunchOwner: storedProcess(in.LaunchOwner), Pane: &pane,
	}
	if err := dir.writeClaude(record); err != nil {
		t.Fatal(err)
	}
	return dir, record
}

func reusedProcess() testRunner {
	return func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{Stdout: []byte("Mon Jan  1 00:00:00 2001 S\n")}, nil
	}
}

func TestCodexRecoveryCleansOnlyProvenGenerationFiles(t *testing.T) {
	for _, mode := range []string{"proven", "unknown app-server", "links and unknown entries"} {
		t.Run(mode, func(t *testing.T) {
			in := fixtureEnrollment(t)
			dir, record := fixtureCodexRecovery(t, in, mode != "unknown app-server")
			generation := filepath.Join(dir.root.Name(), record.Generation)
			for _, name := range []string{codexCapabilityFile, codexServerLog} {
				if err := os.WriteFile(filepath.Join(generation, name), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "links and unknown entries" {
				log := filepath.Join(generation, codexServerLog)
				if err := os.Remove(log); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(generation, "unknown"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(generation, "unknown"), log); err != nil {
					t.Fatal(err)
				}
			}
			runner := reusedProcess()
			reports, err := InspectEnrollments(t.Context(), runner, in.Root, testBinding)
			if err != nil || len(reports) != 1 || reports[0].Driver != "codex" ||
				reports[0].State != EnrollmentUnconfirmed || reports[0].Recover == nil || reports[0].Pane == nil {
				t.Fatalf("report = %+v, %v", reports, err)
			}
			if _, err := dir.root.Lstat(testBinding + ".lock"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("inspect created lock: %v", err)
			}
			result, err := RecoverEnrollment(t.Context(), runner, in.Root, testBinding, record.Generation)
			if err != nil || !result.Recovered || result.Driver != "codex" || result.Report == nil ||
				result.Report.Generation != record.Generation || result.Kept == nil {
				t.Fatalf("recovery = %+v, %v", result, err)
			}
			wantRemoved, wantKept := reports[0].Removes, reports[0].Keeps
			if mode == "links and unknown entries" {
				wantRemoved = wantRemoved[:2]
				wantKept = []string{filepath.Join(generation, codexServerLog), filepath.Join(generation, "unknown"), generation}
			}
			if !slices.Equal(result.Removed, wantRemoved) || !slices.Equal(*result.Kept, wantKept) {
				t.Fatalf("removed %v, kept %v", result.Removed, *result.Kept)
			}
			for _, path := range wantRemoved {
				if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("removed path still exists: %s: %v", path, err)
				}
			}
			for _, path := range wantKept {
				if _, err := os.Lstat(path); err != nil {
					t.Fatalf("kept path missing: %s: %v", path, err)
				}
			}
			result, err = RecoverEnrollment(t.Context(), runner, in.Root, testBinding, record.Generation)
			if err != nil || result.Recovered {
				t.Fatalf("repeat recovery = %+v, %v", result, err)
			}
		})
	}
}

func TestEnrollmentRecoveryOrderingAndExactSnapshot(t *testing.T) {
	in := fixtureEnrollment(t)
	dir, record := fixtureCodexRecovery(t, in, true)
	if err := os.WriteFile(recordPath(in.Root, testBinding), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	runner := reusedProcess()
	var invalid *EvidenceError
	if _, err := InspectEnrollments(t.Context(), runner, in.Root, testBinding); !errors.As(err, &invalid) || invalid.Path != recordPath(in.Root, testBinding) {
		t.Fatalf("invalid inspect = %v", err)
	}
	if _, err := RecoverEnrollment(t.Context(), runner, in.Root, testBinding, otherBinding); !errors.As(err, &invalid) {
		t.Fatalf("invalid must win over unmatched generation: %v", err)
	}
	for _, tc := range []struct {
		state string
		want  error
	}{
		{"Sat Jan  1 00:00:00 2000 T\n", ErrEnrollmentLive},
		{"invalid output", ErrEnrollmentUnverifiable},
	} {
		observe := testRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			return ports.Bounded{Stdout: []byte(tc.state)}, nil
		})
		var refusal *RecoveryRefusal
		if _, err := RecoverEnrollment(t.Context(), observe, in.Root, testBinding, record.Generation); !errors.Is(err, tc.want) ||
			!errors.As(err, &refusal) || refusal.Report == nil || refusal.Report.Driver != "codex" {
			t.Fatalf("exact refusal = %+v, %v", refusal, err)
		}
	}
	if _, err := dir.root.Lstat(testBinding + ".lock"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("refusal created a lock: %v", err)
	}
	changed := record
	changed.Foreground = codexForeground{State: "known", Process: &processRecord{PID: 9876, Start: testStart}}
	calls := 0
	replacing := testRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		if calls == 1 {
			if err := dir.writeCodex(changed); err != nil {
				t.Fatal(err)
			}
		}
		return runner.Run(ctx, spec)
	})
	var refusal *RecoveryRefusal
	if _, err := RecoverEnrollment(t.Context(), replacing, in.Root, testBinding, record.Generation); !errors.Is(err, ErrEnrollmentChanged) ||
		!errors.As(err, &refusal) || refusal.Report == nil || refusal.Report.ForegroundRecorded || refusal.OtherGeneration {
		t.Fatalf("same-generation record changed: %+v, %v", refusal, err)
	}
	result, err := RecoverEnrollment(t.Context(), runner, in.Root, testBinding, record.Generation)
	if err != nil || !result.Recovered || result.Report == nil || !result.Report.ForegroundRecorded {
		t.Fatalf("exact recovery should win over unrelated invalid: %+v, %v", result, err)
	}
	if data, err := os.ReadFile(recordPath(in.Root, testBinding)); err != nil || string(data) != "invalid" {
		t.Fatalf("other driver's record changed: %q, %v", data, err)
	}
}

func fixtureCodexRecovery(t *testing.T, in ClaudeEnrollment, endpoint bool) (*channelDir, codexRecord) {
	t.Helper()
	dir, err := openCodexDir(in.Root, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dir.close)
	in.Binding.Server.ID = "40000000-0000-4000-8000-000000000001"
	record := newCodexRecord(in.Identity, in.Binding, in.LaunchOwner)
	if endpoint {
		record.Ready = &codexReady{Server: processRecord{PID: 9876, Start: testStart}, Port: 49000, Thread: otherBinding}
	}
	if err := dir.writeCodex(record); err != nil {
		t.Fatal(err)
	}
	if err := dir.root.Mkdir(record.Generation, 0700); err != nil {
		t.Fatal(err)
	}
	return dir, record
}

// A3a (claude-channel :389, :457): native's pane evidence reads the pane's own
// record with read_record (claude/channel.rs :760, :1094-1114), never its file
// mode, so a 0644 record of an ended launch is ended evidence, not
// InvalidRecord, and the resumed plain Claude takes host input.
func TestClaudePasteEvidenceReadsTheOwnRecordWhateverItsFileMode(t *testing.T) {
	in := fixtureEnrollment(t)
	dir, current := fixtureChannelRecord(t, in)
	current.Claude = &processRecord{PID: 9876, Start: testStart}
	if err := dir.writeClaude(current); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(recordPath(in.Root, testBinding), 0644); err != nil {
		t.Fatal(err)
	}
	address := PaneAddress{Server: in.Binding.Server, PaneID: in.Binding.PaneID, PanePID: in.Binding.PanePID}
	if got, err := ClaudePaneEvidence(t.Context(), reusedProcess(), in.Root, address, testBinding); err != nil || got.Enrolled {
		t.Fatalf("0644 ended own record = %+v, %v, want native's ended evidence", got, err)
	}
}
