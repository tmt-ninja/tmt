package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A provider without turn IDs reports text typed during its turn as one more
// prompt. The turn's final answers all of it.
func TestPromptDuringARunningTurnKeepsEveryMessageOpen(t *testing.T) {
	for _, test := range []struct {
		name      string
		hookFirst bool // the prompt event beats the sender's settlement
	}{{"settled first", false}, {"prompt event first", true}} {
		t.Run(test.name, func(t *testing.T) {
			w := newTurnWorld(t)
			w.send("asked", "please check", false)
			w.send("more-1", "also this", test.hookFirst)
			w.send("more-2", "and that", test.hookFirst)
			for _, id := range []core.RequestID{"asked", "more-1", "more-2"} {
				w.want(id, core.RequestHistoryPassthroughBound, "")
			}
			var released int
			if err := w.store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM request_passthrough WHERE state<>'bound'").Scan(&released); err != nil || released != 0 {
				t.Fatalf("%d messages left the running turn, %v", released, err)
			}
			w.final("all done")
			w.want("asked", core.RequestHistoryPassthroughAnswered, "answered_by_turn")
			w.want("more-1", core.RequestHistoryPassthroughAnswered, "answered_by_folded_turn")
			w.want("more-2", core.RequestHistoryPassthroughAnswered, "answered_by_folded_turn")
			w.send("next", "a new question", false)
			w.want("next", core.RequestHistoryPassthroughBound, "")
			w.want("asked", core.RequestHistoryPassthroughAnswered, "answered_by_turn")
		})
	}
}

// Text that nobody sent through TMT still starts a turn of its own.
func TestUnknownPromptReleasesTheTurnBefore(t *testing.T) {
	w := newTurnWorld(t)
	w.send("asked", "please check", false)
	w.clock.ms += 10000
	w.prompt("typed by hand")
	w.want("asked", core.RequestHistoryPassthroughNoAnswer, "turn_ended_without_answer")
}

// An older hook settled these rows while the turn still ran.
func TestReleasedTurnReadsAsRunningAndThenAnswered(t *testing.T) {
	w := newTurnWorld(t)
	w.send("asked", "please check", false)
	w.send("more", "also this", false)
	w.clock.ms += 100
	editResumeFixture(t, w.store, "UPDATE request_passthrough SET state='no_answer',settled_at_ms=?", w.clock.ms)
	w.want("asked", core.RequestHistoryPassthroughBound, "")
	w.want("more", core.RequestHistoryPassthroughBound, "")
	w.final("all done")
	w.want("asked", core.RequestHistoryPassthroughAnswered, "answered_by_turn")
	w.want("more", core.RequestHistoryPassthroughAnswered, "answered_by_folded_turn")
}

type turnWorld struct {
	*testing.T
	store   *Storage
	clock   *requestClock
	service *RequestService
}

func newTurnWorld(t *testing.T) *turnWorld {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "idle")
	clock := &requestClock{ms: 10000}
	editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", *passthroughFixtureInput().Originator.IdentityID)
	return &turnWorld{t, store, clock, NewRequestService(store, clock)}
}

func (w *turnWorld) send(id core.RequestID, text string, hookFirst bool) {
	w.Helper()
	in := passthroughFixtureInput()
	in.RequestID, in.AttemptID, in.Message = id, core.AttemptID("attempt-"+id), text
	w.clock.ms += 1000
	proof := claimPassthroughFixture(w.T, w.service, in)
	w.clock.ms += 50
	if hookFirst {
		w.prompt(text)
	}
	if err := w.service.SettleReleasedWake(w.Context(), core.ReleasedWakeSettlement{Proof: proof, Outcome: core.WakeSent}); err != nil {
		w.Fatal(err)
	}
	if !hookFirst {
		w.clock.ms += 50
		w.prompt(text)
	}
}

func (w *turnWorld) prompt(text string) {
	w.Helper()
	b := currentDigestBinding(w.T, w.store)
	writeBindingTest(w.T, w.store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().ObserveDigestPrompt(ports.DigestPromptObservation{Expected: b, Owner: *b.Session.LaunchOwner,
			Runtime: *b.Session.Runtime, ProviderSession: "captured-session", ObservedAtMs: uint64(w.clock.ms), Prompt: &text})
		requireBindingChange(w.T, ok, err, true)
		return nil
	})
}

func (w *turnWorld) final(text string) {
	w.Helper()
	w.clock.ms += 1000
	b := currentDigestBinding(w.T, w.store)
	event, err := w.store.PrepareHookCapture(w.Context(), ports.HookCapturePreparation{Expected: b, Owner: *b.Session.LaunchOwner,
		Runtime: *b.Session.Runtime, Driver: core.DriverClaude, ProviderSession: "captured-session", ObservedAtMs: uint64(w.clock.ms),
		Final: &core.HookFinalText{Text: text, OriginalBytes: uint64(len(text))}})
	if err != nil || event == nil {
		w.Fatalf("final: %+v %v", event, err)
	}
	if receipt, err := w.store.CommitCapture(w.Context(), *event); err != nil || receipt.Outcome != core.HookCaptureCommitted {
		w.Fatalf("final receipt: %+v %v", receipt, err)
	}
}

func (w *turnWorld) want(id core.RequestID, state core.RequestHistoryPassthroughState, reason string) {
	w.Helper()
	detail, err := w.store.ReadRequestHistoryDetail(w.Context(), id, uint64(w.clock.ms))
	if err != nil || detail == nil || detail.Passthrough == nil {
		w.Fatalf("%s: %+v %v", id, detail, err)
	}
	got := detail.DeliveryView
	if detail.Passthrough.State != state || reason != "" && got.Reason != reason || reason == "" && got.State == "unconfirmed" {
		w.Errorf("%s: %s, %+v, want %s %s", id, detail.Passthrough.State, got, state, reason)
	}
	if answered := state == core.RequestHistoryPassthroughAnswered; answered != (detail.Passthrough.Answer != nil) || answered && detail.Passthrough.Answer.Text != "all done" {
		w.Errorf("%s answer: %+v", id, detail.Passthrough.Answer)
	}
}
