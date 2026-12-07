package cli

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type digestWorkerRun func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (run digestWorkerRun) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return run(ctx, spec)
}

func TestClaudeDigestWorkerUsesReservedBudgetAndExactScope(t *testing.T) {
	launch := core.HookCaptureLaunch{
		IdentityID: "11111111-1111-4111-8111-111111111111",
		BindingID:  "22222222-2222-4222-8222-222222222222",
		OwnerPID:   42, OwnerStart: hookStart,
	}
	result := hookDigestHandoff{Launch: launch, ChecklistID: "33333333-3333-4333-8333-333333333333",
		AttemptToken: "44444444-4444-4444-8444-444444444444", Digest: "private checklist"}
	input := `{"hook_event_name":"Stop","stop_hook_active":false}`
	ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	run := digestWorkerRun(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		t.Helper()
		childDeadline, _ := ctx.Deadline()
		if !childDeadline.Equal(deadline.Add(-hookPublicationReserve)) || spec.MaxOut != hookDigestHandoffLimit ||
			len(spec.Args) != 7 || spec.Args[0] != "__digest-hook" || spec.Args[1] != "claude" ||
			spec.Args[2] != "--worker" || spec.Args[3] != "--work-budget-ms" || spec.Args[5] != "--launch" ||
			string(spec.Stdin) != input {
			t.Fatalf("worker command = %+v, deadline = %v", spec, childDeadline)
		}
		budget, err := strconv.ParseInt(spec.Args[4], 10, 64)
		if err != nil || budget <= 0 || time.Duration(budget)*time.Millisecond != spec.Timeout ||
			spec.Timeout > hookBudget-hookPublicationReserve {
			t.Fatalf("worker timeout = %s, budget = %d, err = %v", spec.Timeout, budget, err)
		}
		wire, ok := decodeDigestHookLaunch(invocation{options: map[string]string{"launch": spec.Args[6]}})
		if !ok || *wire != launch {
			t.Fatalf("worker launch = %+v", wire)
		}
		data, err := json.Marshal(result)
		return ports.Bounded{Stdout: data}, err
	})
	got := runProviderDigestWorker(ctx, run, "/private/tmt", "claude", nil, []byte(input), &launch)
	if got.handoff == nil || *got.handoff != result || got.empty != "" || got.refusal != "" {
		t.Fatalf("handoff = %+v", got)
	}
	result.Launch.OwnerPID++
	got = runProviderDigestWorker(ctx, run, "/private/tmt", "claude", nil, []byte(input), &launch)
	if got != (hookDigestWorkerResult{refusal: digestHandoffInvalid}) {
		t.Fatalf("mismatched handoff = %+v", got)
	}
}

func TestClaudeDigestWorkerDoesNotRunAfterReserve(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hookPublicationReserve)
	defer cancel()
	run := digestWorkerRun(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("worker started without a publication reserve")
		return ports.Bounded{}, nil
	})
	if got := runProviderDigestWorker(ctx, run, "/private/tmt", "claude", nil, nil, nil); got != (hookDigestWorkerResult{refusal: digestWorkerTimeout}) {
		t.Fatalf("expired handoff = %+v", got)
	}
}

// Matches native digest_hook_command.rs::empty_report, worker_refusal and
// SessionLearningDigestStop::from_worker. Only a verified handoff can publish.
func TestDigestWorkerClassifiesPrivateReportsWithoutReplay(t *testing.T) {
	for _, tc := range []struct {
		name, stdout, stderr string
		exit                 int
		truncated            bool
		runErr               error
		want                 hookDigestWorkerResult
	}{
		{name: "nothing due"},
		{name: "active claim", stdout: `{"digest_empty":"active_claim"}`, want: hookDigestWorkerResult{empty: digestActiveClaim}},
		{name: "due unclaimable", stdout: `{"digest_empty":"due_unclaimable"}`, want: hookDigestWorkerResult{empty: digestDueUnclaimable}},
		{name: "claim sealed nothing", stdout: `{"digest_empty":"claim_nothing"}`, want: hookDigestWorkerResult{empty: digestClaimNothing}},
		{name: "unknown empty token", stdout: `{"digest_empty":"private note"}`, want: hookDigestWorkerResult{refusal: digestHandoffInvalid}},
		{name: "foreign empty field", stdout: `{"digest_empty":"active_claim","extra":0}`, want: hookDigestWorkerResult{refusal: digestHandoffInvalid}},
		{name: "duplicate empty field", stdout: `{"digest_empty":"active_claim","digest_empty":"claim_nothing"}`, want: hookDigestWorkerResult{refusal: digestHandoffInvalid}},
		{name: "mixed empty and handoff", stdout: `{"digest_empty":"active_claim","digest":"private text"}`, want: hookDigestWorkerResult{refusal: digestHandoffInvalid}},
		{name: "arbitrary JSON", stdout: `{"ok":true}`, want: hookDigestWorkerResult{refusal: digestHandoffInvalid}},
		{name: "clean exit with stderr", stdout: `{"digest_empty":"active_claim"}`, stderr: "launch:binding", want: hookDigestWorkerResult{refusal: digestWorkerStderr}},
		{name: "named capture refusal", stderr: "capture_failed", exit: 1, want: hookDigestWorkerResult{refusal: "capture_failed"}},
		{name: "named storage refusal", stderr: "worker:open:busy", exit: 1, want: hookDigestWorkerResult{refusal: "worker:open:busy"}},
		{name: "named launch refusal", stderr: "launch:continuation:read:busy", exit: 1, want: hookDigestWorkerResult{refusal: "launch:continuation:read:busy"}},
		{name: "named before signal", stderr: "launch:binding", exit: -1, want: hookDigestWorkerResult{refusal: "launch:binding"}},
		{name: "unknown lookalike name", stderr: "worker:open:unknown", exit: 1, want: hookDigestWorkerResult{refusal: digestWorkerExit}},
		{name: "supervisor only name", stderr: "worker_timeout", exit: 1, want: hookDigestWorkerResult{refusal: digestWorkerExit}},
		{name: "name with newline", stderr: "launch:binding\n", exit: 1, want: hookDigestWorkerResult{refusal: digestWorkerExit}},
		{name: "invalid stderr bytes", stderr: "\xff", exit: -1, want: hookDigestWorkerResult{refusal: digestWorkerSignal}},
		{name: "numeric exit is not a signal", exit: 137, want: hookDigestWorkerResult{refusal: digestWorkerExit}},
		{name: "reported spawn failure", runErr: process.ErrChildNotStarted, want: hookDigestWorkerResult{refusal: digestWorkerSpawn}},
		{name: "reported deadline", runErr: context.DeadlineExceeded, want: hookDigestWorkerResult{refusal: digestWorkerTimeout}},
		{name: "reported I/O failure", runErr: errors.New("private failure detail"), want: hookDigestWorkerResult{refusal: digestWorkerIO}},
		{name: "reported output overflow", runErr: process.ErrOutputLimit, want: hookDigestWorkerResult{refusal: digestWorkerOutputLimit}},
		{name: "truncated stdout", truncated: true, want: hookDigestWorkerResult{refusal: digestWorkerOutputLimit}},
		{name: "oversized result", stdout: strings.Repeat("x", hookDigestHandoffLimit+1), want: hookDigestWorkerResult{refusal: digestWorkerOutputLimit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
			defer cancel()
			calls := 0
			runner := digestWorkerRun(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				return ports.Bounded{Stdout: []byte(tc.stdout), Stderr: []byte(tc.stderr), ExitCode: tc.exit, Truncated: tc.truncated}, tc.runErr
			})
			if got := runProviderDigestWorker(ctx, runner, "/private/tmt", "codex", nil, nil, nil); got != tc.want || calls != 1 {
				t.Fatalf("worker report = %+v, calls = %d; want %+v and one call", got, calls, tc.want)
			}
		})
	}
}

type digestWorkerBoundaryStore struct {
	ports.DigestStore
	items           []core.DigestItem
	policy          core.DigestPolicyView
	stats           core.DigestStats
	statisticsError error
	claimError      error
	claims          int
	statsReads      int
}

func (s *digestWorkerBoundaryStore) ClaimableItems(context.Context, core.DigestClaimableQuery) (core.DigestChecklistPage, error) {
	return core.DigestChecklistPage{Items: s.items}, nil
}

func (s *digestWorkerBoundaryStore) Claim(_ context.Context, q core.DigestClaim) (*core.DigestChecklist, error) {
	s.claims++
	if q.ThroughLimit == nil || *q.ThroughLimit != 7 {
		return nil, errors.New("unexpected measured frontier")
	}
	return nil, s.claimError
}

func (s *digestWorkerBoundaryStore) ReadPolicies(context.Context, core.DigestIdentityQuery) ([]core.DigestPolicyView, error) {
	return []core.DigestPolicyView{s.policy}, nil
}

func (s *digestWorkerBoundaryStore) ReadStats(context.Context, core.DigestIdentityQuery) ([]core.DigestStats, error) {
	s.statsReads++
	return []core.DigestStats{s.stats}, s.statisticsError
}

// Mirrors native digest.rs::empty_boundary and digest_hook_command.rs::report_empty.
func TestDigestWorkerReportsProvedEmptyBoundary(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		fitted, held, active, due bool
		statsErr, closeErr        error
		wantRefusal               hookDigestRefusal
		empty                     hookDigestEmpty
		wantReads                 int
	}{
		{name: "nothing held"},
		{name: "close fails with nothing held", closeErr: errors.New("private close detail"), wantRefusal: "worker:close:error"},
		{name: "busy close suppresses active claim report", held: true, active: true, closeErr: &storage.BusyError{}, wantRefusal: "worker:close:busy"},
		{name: "close fails after fitted claim", fitted: true, held: true, due: true, closeErr: errors.New("private close detail"), wantRefusal: "worker:close:error", wantReads: 1},
		{name: "not due", held: true, wantReads: 1},
		{name: "active before due", held: true, active: true, empty: digestActiveClaim},
		{name: "unfitted due", held: true, due: true, empty: digestDueUnclaimable, wantReads: 1},
		{name: "fitted claim found nothing", fitted: true, held: true, due: true, empty: digestClaimNothing, wantReads: 1},
		{name: "read failure", held: true, due: true, statsErr: errors.New("private backend detail"), wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
			defer cancel()
			const id core.IdentityID = "11111111-1111-4111-8111-111111111111"
			store := &digestWorkerBoundaryStore{
				policy:          core.DigestPolicyView{IdentityID: id},
				stats:           core.DigestStats{IdentityID: id},
				statisticsError: tc.statsErr,
			}
			wantClaims := 0
			if tc.fitted {
				store.items = []core.DigestItem{{DigestItemEvidence: core.DigestItemEvidence{Sequence: 7}}}
				wantClaims = 1
			}
			if tc.held {
				store.policy.HeldCount = 1
			}
			if tc.active {
				store.policy.ActiveChecklist = &core.DigestChecklist{}
			}
			if tc.due {
				store.stats.DueCount = 1
			}
			path := filepath.Join(t.TempDir(), "worker-stdout")
			out, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			closes := 0
			closeStore := func() error {
				closes++
				info, err := out.Stat()
				if err != nil || info.Size() != 0 || store.statsReads != tc.wantReads {
					t.Fatalf("empty worker must finish diagnostic reads and close storage before writing stdout")
				}
				return tc.closeErr
			}
			claim, err := claimDigestWorkerChecklist(ctx, out, store, closeStore, digest.ClaimInput{IdentityID: id, RequireFirstFit: true})
			if claim != nil || store.claims != wantClaims || closes != 1 {
				t.Fatalf("claim = %v, error = %v, claims = %d, closes = %d", claim, err, store.claims, closes)
			}
			if tc.wantRefusal != "" {
				var stderr bytes.Buffer
				if status := reportDigestWorkerFailure(&stderr, err); status != 1 || stderr.String() != string(tc.wantRefusal) {
					t.Fatalf("close failure = %v, status = %d, stderr = %q", err, status, stderr.String())
				}
			} else if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			want := ""
			if tc.empty != "" {
				want = `{"digest_empty":"` + string(tc.empty) + `"}`
			}
			if err != nil || string(got) != want || decodeDigestWorkerOutput(got, nil) != (hookDigestWorkerResult{empty: tc.empty}) {
				t.Fatalf("worker stdout = %q, error = %v, want %q", got, err, want)
			}
		})
	}
}

func TestDigestWorkerNamesOnlyExactLaunchFenceRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		stderr string
	}{
		{name: "plain attempt conflict", err: &core.RequestFailure{Code: "DIGEST_ATTEMPT_MISMATCH", Status: 5}},
		{name: "binding fence", err: storage.DigestLaunchBindingChanged, stderr: "launch:binding"},
		{name: "remembered fence", err: storage.DigestLaunchRememberedChanged, stderr: "launch:remembered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &digestWorkerBoundaryStore{
				items:      []core.DigestItem{{DigestItemEvidence: core.DigestItemEvidence{Sequence: 7}}},
				claimError: tc.err,
			}
			claim, err := claimDigestWorkerChecklist(t.Context(), nil, store, func() error {
				t.Fatal("claim refusal reached the empty boundary close")
				return nil
			}, digest.ClaimInput{RequireFirstFit: true})
			var stderr bytes.Buffer
			if claim != nil || reportDigestWorkerFailure(&stderr, err) != 1 ||
				stderr.String() != tc.stderr || store.claims != 1 || store.statsReads != 0 {
				t.Fatalf("conflict output = %q, claim = %v, error = %v, claims = %d, stats reads = %d",
					stderr.String(), claim, err, store.claims, store.statsReads)
			}
			if tc.stderr == "" && err != tc.err {
				t.Fatalf("plain mismatch lost its original error: %v", err)
			}
		})
	}
}

func TestDigestWorkerClosesBeforeEncodingFreshHandoff(t *testing.T) {
	handoff := hookDigestHandoff{
		Launch: core.HookCaptureLaunch{IdentityID: "11111111-1111-4111-8111-111111111111",
			BindingID: "22222222-2222-4222-8222-222222222222", OwnerPID: 7, OwnerStart: "owner"},
		ChecklistID: "33333333-3333-4333-8333-333333333333", AttemptToken: "44444444-4444-4444-8444-444444444444",
		Digest: "private checklist",
	}
	const wire = `{"launch":{"identity_id":"11111111-1111-4111-8111-111111111111","binding_id":"22222222-2222-4222-8222-222222222222","owner_pid":7,"owner_start":"owner"},"checklist_id":"33333333-3333-4333-8333-333333333333","attempt_token":"44444444-4444-4444-8444-444444444444","digest":"private checklist"}`
	for _, tc := range []struct {
		name, wantStdout, wantStderr string
		closeErr                     error
		badUTF8                      bool
	}{
		{name: "success", wantStdout: wire},
		{name: "failed close", closeErr: errors.New("private close detail"), wantStderr: "worker:close:error"},
		{name: "busy close takes precedence over serialization", closeErr: &storage.BusyError{}, badUTF8: true, wantStderr: "worker:close:busy"},
		{name: "successful close with serialization failure", badUTF8: true, wantStderr: "worker:serialize"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
			defer cancel()
			out, err := os.Create(filepath.Join(t.TempDir(), "worker-stdout"))
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			value := handoff
			if tc.badUTF8 {
				value.Digest = string([]byte{0xff})
			}
			closes := 0
			err = writeDigestWorkerHandoff(ctx, out, func() error {
				closes++
				info, err := out.Stat()
				if err != nil || info.Size() != 0 {
					t.Fatalf("stdout was written before storage closed: %v", err)
				}
				return tc.closeErr
			}, value)
			var stderr bytes.Buffer
			if err != nil {
				reportDigestWorkerFailure(&stderr, err)
			}
			got, readErr := os.ReadFile(out.Name())
			if closes != 1 || (err != nil) != (tc.wantStderr != "") || readErr != nil ||
				stderr.String() != tc.wantStderr || string(got) != tc.wantStdout {
				t.Fatalf("closes = %d, stdout = %q, stderr = %q, errors = %v, %v", closes, got, stderr.String(), err, readErr)
			}
		})
	}
}

func TestCodexDigestWorkerPhaseOrder(t *testing.T) {
	openFailure := errors.New("private open failure")
	hostFailure := hookDigestRefusal("launch:host")
	captureFailure := hookDigestRefusal("capture_failed")
	for _, tc := range []struct {
		name, phases, refusal        string
		captureErr, openErr, hostErr error
		missingStore, noCapture      bool
	}{
		{name: "capture failure wins", captureErr: captureFailure, openErr: openFailure, hostErr: hostFailure,
			phases: "capture", refusal: "capture_failed"},
		{name: "open error wins", openErr: openFailure, hostErr: hostFailure,
			phases: "capture,open", refusal: "worker:open:error"},
		{name: "open busy wins", openErr: &storage.BusyError{}, hostErr: hostFailure,
			phases: "capture,open", refusal: "worker:open:busy"},
		{name: "nil store skips host", missingStore: true, hostErr: hostFailure, phases: "capture,open"},
		{name: "host failure after open closes store", hostErr: hostFailure,
			phases: "capture,open,host,close", refusal: "launch:host"},
		{name: "successful claim receives opened store and observed host", phases: "capture,open,host,claim,close"},
		{name: "no setup observer", noCapture: true, phases: "open,host,claim,close"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var phases []string
			store := &struct{ hookDigestStore }{}
			host := runtime.CodexDigestHostEvidence{Kind: runtime.CodexDigestHostIndependent, PID: 42}
			var capture func() error
			if !tc.noCapture {
				capture = func() error {
					phases = append(phases, "capture")
					return tc.captureErr
				}
			}
			err := prepareCodexDigestWorker(capture,
				func() (hookDigestStore, func() error, error) {
					phases = append(phases, "open")
					if tc.openErr != nil || tc.missingStore {
						return nil, nil, tc.openErr
					}
					return store, func() error {
						phases = append(phases, "close")
						return nil
					}, nil
				},
				func() (runtime.CodexDigestHostEvidence, error) {
					phases = append(phases, "host")
					return host, tc.hostErr
				},
				func(gotStore hookDigestStore, closeStore func() error, gotHost runtime.CodexDigestHostEvidence) error {
					phases = append(phases, "claim")
					if gotStore != store || closeStore == nil || gotHost != host {
						t.Fatal("claim did not receive the opened store, closer and observed host")
					}
					return nil
				},
			)
			var stderr bytes.Buffer
			if err != nil {
				reportDigestWorkerFailure(&stderr, err)
			}
			if strings.Join(phases, ",") != tc.phases || (err != nil) != (tc.refusal != "") || stderr.String() != tc.refusal {
				t.Fatalf("phases = %v, refusal = %q, error = %v; want %s and %q", phases, stderr.String(), err, tc.phases, tc.refusal)
			}
		})
	}
}

func TestDigestWorkerEmitsOnlyFixedRefusalTokens(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{err: digestWorkerStageFailure("ingest", errors.New("private backend detail")), want: "worker:ingest:error"},
		{err: digestWorkerStageFailure("open", &storage.BusyError{}), want: "worker:open:busy"},
		{err: hookDigestRefusal("capture_failed"), want: "capture_failed"},
		{err: writeDigestWorkerHandoff(t.Context(), nil, func() error { return nil }, hookDigestHandoff{}), want: "worker:output"},
		{err: errors.New("worker:claim:error")},
		{err: hookDigestRefusal("worker:claim:error\n")},
		{err: digestWorkerTimeout},
	} {
		var stderr bytes.Buffer
		if status := reportDigestWorkerFailure(&stderr, tc.err); status != 1 || stderr.String() != tc.want {
			t.Fatalf("worker failure %q: status = %d, stderr = %q, want %q", tc.err, status, stderr.String(), tc.want)
		}
	}
}
