package cli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type claudeDigestFixture struct {
	ports.DigestStore
	policy  core.DigestPolicyView
	settled []core.DigestSettlement
}

func (f *claudeDigestFixture) ReadPolicies(context.Context, core.DigestIdentityQuery) ([]core.DigestPolicyView, error) {
	return []core.DigestPolicyView{f.policy}, nil
}

func (f *claudeDigestFixture) Settle(_ context.Context, settlement core.DigestSettlement) (bool, error) {
	f.settled = append(f.settled, settlement)
	return true, nil
}

func TestClaudeDigestOnlyCompletePublicationIsDelivered(t *testing.T) {
	batch := core.DigestChecklist{ID: "batch", IdentityID: "identity", AttemptToken: "attempt", State: core.DigestStateClaimed}
	for _, tc := range []struct {
		name          string
		proof, active bool
		size          int
		write         bool
		want          core.DigestState
		learning      core.DigestLearningOutcome
	}{
		{"complete", true, true, -1, true, core.DigestStateDelivered, core.DigestLearningOutcome{Kind: core.DigestLearningDelivered}},
		{"zero bytes", true, true, 0, true, core.DigestStateDefinitelyUnsent, core.DigestLearningOutcome{}},
		{"partial", true, true, 1, true, core.DigestStateUncertain, core.DigestLearningOutcome{}},
		{"launch replaced", false, true, 0, false, core.DigestStateDefinitelyUnsent, core.DigestLearningOutcome{}},
		{"attempt replaced", true, false, 0, false, "", core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: "checklist_changed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &claudeDigestFixture{policy: core.DigestPolicyView{IdentityID: batch.IdentityID}}
			if tc.active {
				store.policy.ActiveChecklist = &batch
			}
			writes := 0
			learning, err := publishStopDigest(t.Context(), store, digest.ClaimedChecklist{Batch: batch, Text: "digest"},
				func(context.Context) bool { return tc.proof }, nil,
				func(_ context.Context, payload []byte) (int, error) {
					writes++
					if string(payload) != `{"decision":"block","reason":"digest"}` {
						t.Fatalf("provider payload = %q", payload)
					}
					if tc.size < 0 {
						return len(payload), nil
					}
					return tc.size, io.ErrShortWrite
				}, func() uint64 { return 10 })
			if err != nil || (writes == 1) != tc.write || writes > 1 || learning != tc.learning {
				t.Fatalf("publication writes = %d, error = %v, learning = %+v, want %+v", writes, err, learning, tc.learning)
			}
			if tc.want == "" {
				if len(store.settled) != 0 {
					t.Fatal("replacement attempt was settled")
				}
			} else if len(store.settled) != 1 || store.settled[0] != (core.DigestSettlement{
				IdentityID: batch.IdentityID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken, Outcome: tc.want, NowMs: 10,
			}) {
				t.Fatalf("settlements = %+v, want exact %s", store.settled, tc.want)
			}
		})
	}
}

type digestLearningRecorder struct {
	hookDigestStore
	deadline time.Time
	launch   core.HookCaptureLaunch
	driver   core.DriverName
	outcome  core.DigestLearningOutcome
	calls    int
}

func (r *digestLearningRecorder) RecordDigestOutcome(ctx context.Context, launch core.HookCaptureLaunch,
	driver core.DriverName, outcome core.DigestLearningOutcome,
) (bool, error) {
	r.deadline, _ = ctx.Deadline()
	r.launch, r.driver, r.outcome = launch, driver, outcome
	r.calls++
	return false, errors.New("advisory write failed")
}

func TestDigestParentLearningRequiresManagedLaunchAndExactScope(t *testing.T) {
	coordinates := hookCoordinates{
		IdentityID:   "11111111-1111-4111-8111-111111111111",
		BindingID:    "22222222-2222-4222-8222-222222222222",
		Owner:        core.ProcessIncarnation{PID: 42, StartIdentity: hookStart},
		StartupInput: true,
	}
	raw, err := json.Marshal(coordinates)
	if err != nil {
		t.Fatal(err)
	}
	exact := core.HookCaptureLaunch{
		IdentityID: coordinates.IdentityID, BindingID: coordinates.BindingID,
		OwnerPID: coordinates.Owner.PID, OwnerStart: coordinates.Owner.StartIdentity, StartupInput: true,
	}
	wrong := exact
	wrong.StartupInput = false
	refusal := core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: "worker_timeout"}
	for _, tc := range []struct {
		name, env    string
		scope        *core.HookCaptureLaunch
		outcome      core.DigestLearningOutcome
		cancel, want bool
	}{
		{name: "explicit exact", env: string(raw), scope: &exact, outcome: refusal, want: true},
		{name: "discovery uses injected launch", env: string(raw), outcome: refusal, want: true},
		{name: "scope differs", env: string(raw), scope: &wrong, outcome: refusal},
		{name: "scope alone", scope: &exact, outcome: refusal},
		{name: "malformed environment", env: "{}", scope: &exact, outcome: refusal},
		{name: "expired", env: string(raw), outcome: refusal, cancel: true},
		{name: "no outcome", env: string(raw)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &digestLearningRecorder{}
			app := application{store: recorder, caller: callerSelector{lookup: func(key string) (string, bool) {
				if key != hookLaunchEnv {
					t.Fatalf("unexpected environment key %q", key)
				}
				return tc.env, tc.env != ""
			}}}
			deadline := time.Now().Add(time.Second)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			if tc.cancel {
				cancel()
			}
			app.recordDigestOutcome(ctx, home.Root{}, core.DriverCodex, tc.scope, tc.outcome)
			if tc.want {
				if recorder.calls != 1 || recorder.launch != exact || recorder.outcome != tc.outcome ||
					recorder.driver != core.DriverCodex || !recorder.deadline.Equal(deadline) {
					t.Fatalf("recorded %+v", recorder)
				}
			} else if recorder.calls != 0 {
				t.Fatalf("unexpected learning write %+v", recorder)
			}
		})
	}
}

func TestDigestWorkerLearningPreservesRefusalPrecedence(t *testing.T) {
	report := hookDigestWorkerResult{empty: digestActiveClaim}
	if got := report.learningOutcome(); got != (core.DigestLearningOutcome{Kind: core.DigestLearningEmpty, Name: "active_claim"}) {
		t.Fatalf("empty report = %+v", got)
	}
	report.refusal = digestWorkerTimeout
	if got := report.learningOutcome(); got != (core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: "worker_timeout"}) {
		t.Fatalf("refusal and empty report = %+v", got)
	}
	if got := (hookDigestWorkerResult{handoff: &hookDigestHandoff{}}).learningOutcome(); got != (core.DigestLearningOutcome{}) {
		t.Fatalf("private handoff alone granted learning evidence: %+v", got)
	}
}

func TestLegacyDigestNoticeHasOneExclusivePrivateWinner(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	root := home.Root{Dir: t.TempDir()}
	type result struct {
		claimed bool
		err     error
	}
	const contenders = 8
	start := make(chan struct{})
	results := make(chan result, contenders)
	for range contenders {
		go func() {
			<-start
			claimed, err := digest.ClaimLegacyNotice(ctx, root, core.DriverClaude, "abc")
			results <- result{claimed, err}
		}()
	}
	close(start)
	winners := 0
	for range contenders {
		r := <-results
		if r.err != nil {
			t.Error(r.err)
		}
		if r.claimed {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("notice had %d claimants", winners)
	}
	dir := filepath.Join(root.Dir, "hook-notices")
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("notice directory = %v, %v", info, err)
	}
	name := "claude-ba7816bf8f01cfea414140de5dae2223"
	info, err = os.Lstat(filepath.Join(dir, name))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != 0 {
		t.Fatalf("notice marker = %v, %v", info, err)
	}
}

func TestLegacyDigestNoticeRespectsProofDeadlineAndNoFollow(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	root := home.Root{Dir: t.TempDir()}
	const session = "abc"
	dir := filepath.Join(root.Dir, "hook-notices")
	prior := core.DigestLearningOutcome{Kind: core.DigestLearningEmpty, Name: "active_claim"}
	if got := finishLegacyDigestNotice(ctx, root, nil, core.DriverCodex, session, false, nil, prior); got != prior {
		t.Fatalf("unproved notice = %+v", got)
	}
	if got := finishLegacyDigestNotice(ctx, root, nil, core.DriverCodex, session, false, hookDigestRefusal("launch:session"), prior); got != (core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: "launch:session"}) {
		t.Fatalf("refused notice = %+v", got)
	}
	expired, end := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer end()
	if claimed, err := digest.ClaimLegacyNotice(expired, root, core.DriverCodex, session); claimed || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired claim = %t, %v", claimed, err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("notice directory was provisioned: %v", err)
	}
	target := t.TempDir()
	if err := os.Symlink(target, dir); err != nil {
		t.Fatal(err)
	}
	if claimed, err := digest.ClaimLegacyNotice(ctx, root, core.DriverCodex, session); claimed || err == nil {
		t.Fatalf("linked directory claim = %t, %v", claimed, err)
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatalf("linked directory was written: %v, %v", entries, err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "codex-ba7816bf8f01cfea414140de5dae2223")
	if err := os.Symlink(filepath.Join(target, "absent"), marker); err != nil {
		t.Fatal(err)
	}
	if claimed, err := digest.ClaimLegacyNotice(ctx, root, core.DriverCodex, session); claimed || err != nil {
		t.Fatalf("occupied marker claim = %t, %v", claimed, err)
	}
	if _, err := os.Lstat(filepath.Join(target, "absent")); !os.IsNotExist(err) {
		t.Fatalf("linked marker target was written: %v", err)
	}
}

func TestAgyLegacyDigestNoticeReportsFailedWriteAsAttempted(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	root := home.Root{Dir: t.TempDir()}
	prior := core.DigestLearningOutcome{Kind: core.DigestLearningEmpty, Name: "claim_nothing"}
	got, attempted := publishLegacyDigestNotice(ctx, root, nil, core.DriverAgy, "agy-session", true, nil, prior)
	if got != (core.DigestLearningOutcome{}) || !attempted {
		t.Fatalf("failed notice output = %+v, attempted %t", got, attempted)
	}
	got, attempted = publishLegacyDigestNotice(ctx, root, nil, core.DriverAgy, "agy-session", true, nil, prior)
	if got != prior || attempted {
		t.Fatalf("repeated notice output = %+v, attempted %t", got, attempted)
	}
}

func TestLegacyDigestNoticeDoesNotRetryLostOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	root := home.Root{Dir: t.TempDir()}
	prior := core.DigestLearningOutcome{Kind: core.DigestLearningEmpty, Name: "claim_nothing"}
	if got := finishLegacyDigestNotice(ctx, root, nil, core.DriverClaude, "abc", true, nil, prior); got != (core.DigestLearningOutcome{}) {
		t.Fatalf("failed output did not spend the notice: %+v", got)
	}
	out, err := os.Create(filepath.Join(t.TempDir(), "provider-stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if got := finishLegacyDigestNotice(ctx, root, out, core.DriverClaude, "abc", true, nil, prior); got != prior {
		t.Fatalf("retry replaced empty evidence: %+v", got)
	}
	info, err := out.Stat()
	if err != nil || info.Size() != 0 {
		t.Fatalf("retry wrote a notice: %v, %v", info, err)
	}
}

func TestLegacyDigestNoticeSettlesAgainstTheChosenPayload(t *testing.T) {
	const plain = `{"decision":"block","reason":"digest"}`
	const merged = `{"decision":"block","reason":"digest","systemMessage":"tmt: This session was started by an older tmt. Restart it to use the current hooks."}`
	for _, tc := range []struct {
		name, before, payload          string
		legacy, proved, active, marker bool
		written                        int
		state                          core.DigestState
	}{
		{name: "current spelling", proved: true, active: true, payload: plain, written: len(plain), state: core.DigestStateDelivered},
		{name: "full merged", legacy: true, proved: true, active: true, marker: true, payload: merged, written: len(merged), state: core.DigestStateDelivered},
		{name: "plain length is partial for merged", legacy: true, proved: true, active: true, marker: true, payload: merged, written: len(plain), state: core.DigestStateUncertain},
		{name: "taken fallback", before: "taken", legacy: true, proved: true, active: true, marker: true, payload: plain, written: len(plain), state: core.DigestStateDelivered},
		{name: "unavailable fallback", before: "obstructed", legacy: true, proved: true, active: true, payload: plain, written: len(plain), state: core.DigestStateDelivered},
		{name: "failed proof", legacy: true, active: true, state: core.DigestStateDefinitelyUnsent},
		{name: "changed attempt", legacy: true, proved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			root := home.Root{Dir: t.TempDir()}
			dir := filepath.Join(root.Dir, "hook-notices")
			const session = "abc"
			switch tc.before {
			case "taken":
				if claimed, err := digest.ClaimLegacyNotice(ctx, root, core.DriverCodex, session); !claimed || err != nil {
					t.Fatalf("seed notice: %t, %v", claimed, err)
				}
			case "obstructed":
				if err := os.WriteFile(dir, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			batch := core.DigestChecklist{ID: "batch", IdentityID: "identity", AttemptToken: "attempt", State: core.DigestStateClaimed}
			store := &claudeDigestFixture{policy: core.DigestPolicyView{IdentityID: batch.IdentityID}}
			if tc.active {
				store.policy.ActiveChecklist = &batch
			}
			marker := filepath.Join(dir, "codex-ba7816bf8f01cfea414140de5dae2223")
			writes := 0
			outcome, err := publishStopDigest(ctx, store, digest.ClaimedChecklist{Batch: batch, Text: "digest"},
				func(context.Context) bool {
					if tc.before == "" {
						if _, err := os.Lstat(dir); !os.IsNotExist(err) {
							t.Fatalf("notice claimed before publication proof: %v", err)
						}
					}
					return tc.proved
				},
				legacyDigestDecoration(tc.legacy, root, core.DriverCodex, session),
				func(_ context.Context, payload []byte) (int, error) {
					writes++
					if string(payload) != tc.payload {
						t.Fatalf("provider bytes = %q, want %q", payload, tc.payload)
					}
					if tc.marker {
						if _, err := os.Lstat(marker); err != nil {
							t.Fatalf("provider write preceded the marker: %v", err)
						}
					}
					if tc.written != len(payload) {
						return tc.written, io.ErrShortWrite
					}
					return tc.written, nil
				}, func() uint64 { return 10 })
			if err != nil || writes > 1 || (writes == 1) != (tc.payload != "") ||
				(outcome.Kind == core.DigestLearningDelivered) != (tc.state == core.DigestStateDelivered) {
				t.Fatalf("writes = %d, learning = %+v, error = %v", writes, outcome, err)
			}
			if tc.state == "" {
				if len(store.settled) != 0 {
					t.Fatalf("changed attempt settled: %+v", store.settled)
				}
			} else if len(store.settled) != 1 || store.settled[0].Outcome != tc.state {
				t.Fatalf("settlement = %+v, want %s", store.settled, tc.state)
			}
			if !tc.marker && tc.before == "" {
				if _, err := os.Lstat(dir); !os.IsNotExist(err) {
					t.Fatalf("notice directory was provisioned: %v", err)
				}
			}
		})
	}
}

func TestLegacyDigestNoticeDoesNotClaimOnAnUnencodablePayload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	root := home.Root{Dir: t.TempDir()}
	decorate := legacyDigestDecoration(true, root, core.DriverClaude, "abc")
	for _, raw := range []string{`null`, `[]`, `{"decision":`, `{"systemMessage":null}`, `{"systemMessage":"already occupied"}`} {
		if got := string(decorate(ctx, []byte(raw))); got != raw {
			t.Fatalf("fallback bytes = %q, want %q", got, raw)
		}
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "hook-notices")); !os.IsNotExist(err) {
		t.Fatalf("invalid payload consumed a notice: %v", err)
	}
}
