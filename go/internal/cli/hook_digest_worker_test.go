package cli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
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
