package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// codexHandoffFixture is a managed Codex seat at idle with one held request.
type codexHandoffFixture struct {
	store   *Storage
	event   ports.CodexHookObservation
	request core.RequestID
}

func newCodexHandoffFixture(t *testing.T) *codexHandoffFixture {
	t.Helper()
	store, intent, event := codexHookFixture(t)
	createCodexHookIntent(t, store, intent)
	observeCodexFixture(t, store, event, true)
	admitted := admitCodexFixture(t, store, intent, event.Runtime)
	if admitted == nil {
		t.Fatal("launch not admitted")
	}
	event.Expected, event.Kind = *admitted, core.CodexHookTurnStarted
	request, _ := seedDigestRequest(t, store, 1, false)
	return &codexHandoffFixture{store: store, event: event, request: request}
}

func (f *codexHandoffFixture) wake(t *testing.T, id core.DigestChecklistID, token core.DigestAttemptToken, now uint64) {
	t.Helper()
	batch, err := f.store.Claim(t.Context(), core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: id, AttemptToken: token,
		Kind: core.DigestProjectionFull, Opportunity: core.DigestOpportunityIdle, NowMs: now})
	if err != nil || batch == nil {
		t.Fatalf("idle claim = %+v, %v", batch, err)
	}
	if ok, err := f.store.SettleDigestWakeLine(t.Context(), core.DigestSettlement{IdentityID: bindingOwnerID, ChecklistID: id,
		AttemptToken: token, Outcome: core.DigestStateDelivered, NowMs: now + 1}); err != nil || !ok {
		t.Fatalf("wake settlement = %t, %v", ok, err)
	}
}

func (f *codexHandoffFixture) prompt(t *testing.T, turn, text string, now uint64) {
	t.Helper()
	f.event.Turn, f.event.Prompt, f.event.ObservedAtMs = turn, &text, now
	observeCodexFixture(t, f.store, f.event, true)
}

func (f *codexHandoffFixture) read(t *testing.T, id core.DigestChecklistID, now uint64) core.DigestPromptHandoffPage {
	t.Helper()
	page, err := f.store.ReadDigestPromptHandoff(t.Context(), core.DigestChecklistQuery{IdentityID: bindingOwnerID, ChecklistID: &id, Limit: 10, NowMs: now})
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func (f *codexHandoffFixture) stop(t *testing.T, turn, final string, now uint64) {
	t.Helper()
	capture, err := f.store.PrepareHookCapture(t.Context(), ports.HookCapturePreparation{Expected: f.event.Expected, Owner: f.event.Owner,
		Runtime: f.event.Runtime, Driver: core.DriverCodex, ProviderSession: f.event.Session, Turn: &turn, ObservedAtMs: now,
		Final: &core.HookFinalText{Text: final, OriginalBytes: uint64(len(final))}})
	if err != nil || capture == nil {
		t.Fatalf("Stop capture = %+v, %v", capture, err)
	}
	if receipt, err := f.store.CommitCapture(t.Context(), *capture); err != nil || receipt.Outcome != core.HookCaptureCommitted {
		t.Fatalf("Stop commit = %+v, %v", receipt, err)
	}
}

func (f *codexHandoffFixture) count(t *testing.T, query string, args ...any) (n int) {
	t.Helper()
	if err := f.store.db.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const codexWakeLine = "▚ TMT · 1 item waiting"

func TestCodexHandoffBindsTheReplyCaptureToItsTurn(t *testing.T) {
	f := newCodexHandoffFixture(t)
	f.wake(t, digestTestChecklist, digestTestToken, 11000)
	page := f.read(t, digestTestChecklist, 11050)
	if page.CaptureRequest != f.request || len(page.Items) != 1 {
		t.Fatalf("handoff page = %+v", page)
	}
	if f.count(t, "SELECT COUNT(*) FROM request_passthrough") != 0 {
		t.Fatal("typing or reading the wake line started a capture")
	}
	f.prompt(t, "wake-turn", codexWakeLine, 11100)
	confirmed, err := f.store.ConfirmDigestPromptHandoff(t.Context(), core.DigestPromptHandoff{IdentityID: bindingOwnerID,
		ChecklistID: digestTestChecklist, CaptureRequest: page.CaptureRequest, Prompt: codexWakeLine, NowMs: 11110})
	if err != nil || !confirmed {
		t.Fatalf("confirmation = %t, %v", confirmed, err)
	}
	if f.count(t, `SELECT COUNT(*) FROM request_passthrough WHERE request_id=? AND state='bound' AND bound_turn='wake-turn' AND records_reply=1`, f.request) != 1 {
		t.Fatal("handoff did not bind the capture to its turn")
	}
	f.stop(t, "wake-turn", "the answer", 11200)
	var body string
	if err := f.store.db.QueryRowContext(t.Context(), "SELECT body FROM request_responses WHERE request_id=?", f.request).Scan(&body); err != nil || body != "the answer" {
		t.Fatalf("captured reply = %q, %v", body, err)
	}
}

func TestCodexWithoutHandoffRecordsNoReplyAndOffersTheRequestAgain(t *testing.T) {
	f := newCodexHandoffFixture(t)
	f.wake(t, digestTestChecklist, digestTestToken, 11000)
	f.prompt(t, "wake-turn", codexWakeLine, 11100)
	f.stop(t, "wake-turn", "I only saw a wake line", 11200)
	if n := f.count(t, "SELECT (SELECT COUNT(*) FROM request_responses)+(SELECT COUNT(*) FROM request_passthrough)"); n != 0 {
		t.Fatalf("a missed handoff left %d captures or replies", n)
	}
	missed := func(want bool) {
		t.Helper()
		if got, err := f.store.DigestHandoffMissed(t.Context(), bindingOwnerID); err != nil || got != want {
			t.Fatalf("missed = %t, %v, want %t", got, err, want)
		}
	}
	missed(true)
	if err := f.store.ReleaseMissedDigest(t.Context(), bindingOwnerID, 11300); err != nil {
		t.Fatal(err)
	}
	missed(true) // Releasing the items is not a handoff.
	if page := f.read(t, digestTestChecklist, 11310); len(page.Items) != 0 {
		t.Fatalf("a late wake line still expands: %+v", page)
	}
	// The next delivery types the text. Its confirmed prompt restores wake lines.
	const typed = core.DigestChecklistID("9e0dfb2b-5f0c-4b5c-b5c8-1a0f5f4c3b21")
	if batch, err := f.store.Claim(t.Context(), core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: typed, AttemptToken: digestTestNextToken,
		Kind: core.DigestProjectionFull, Opportunity: core.DigestOpportunityIdle, NowMs: 11400}); err != nil || batch == nil {
		t.Fatalf("the missed request was not offered again: %+v, %v", batch, err)
	}
	if ok, err := f.store.Settle(t.Context(), core.DigestSettlement{IdentityID: bindingOwnerID, ChecklistID: typed,
		AttemptToken: digestTestNextToken, Outcome: core.DigestStateDelivered, NowMs: 11410}); err != nil || !ok {
		t.Fatalf("typed settlement = %t, %v", ok, err)
	}
	// A captured request's text names no request ID. Its bound capture is the evidence.
	if ok, err := f.store.StartDigestReplyCapture(t.Context(), f.request, "typed checklist", 11405); err != nil || !ok {
		t.Fatalf("typed capture = %t, %v", ok, err)
	}
	f.prompt(t, "typed-turn", "typed checklist", 11500)
	missed(false)
}

func TestCodexHandoffRefusesATurnThatAlreadyOwesAReply(t *testing.T) {
	f := newCodexHandoffFixture(t)
	f.wake(t, digestTestChecklist, digestTestToken, 11000)
	page := f.read(t, digestTestChecklist, 11050)
	seedPiPromptRequest(t, f.store, "direct", "direct request", 11060)
	editResumeFixture(t, f.store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state,prompt_text,records_reply) VALUES ('direct',11060,'pending','direct request',1)`)
	f.prompt(t, "shared-turn", "direct request", 11100)
	confirmed, err := f.store.ConfirmDigestPromptHandoff(t.Context(), core.DigestPromptHandoff{IdentityID: bindingOwnerID,
		ChecklistID: digestTestChecklist, CaptureRequest: page.CaptureRequest, Prompt: codexWakeLine, NowMs: 11110})
	if err == nil || confirmed {
		t.Fatalf("two requests share one final: %t, %v", confirmed, err)
	}
	if f.count(t, "SELECT COUNT(*) FROM focus_checklists WHERE confirmed_at_ms IS NOT NULL") != 0 ||
		f.count(t, "SELECT COUNT(*) FROM request_passthrough WHERE request_id=?", f.request) != 0 {
		t.Fatal("a refused capture left the checklist confirmed or captured")
	}
}

func TestReleaseKeepsTypedTextWhoseCaptureIsStillQueued(t *testing.T) {
	f := newCodexHandoffFixture(t)
	f.wake(t, digestTestChecklist, digestTestToken, 11000)
	if ok, err := f.store.StartDigestReplyCapture(t.Context(), f.request, "typed checklist", 11010); err != nil || !ok {
		t.Fatalf("typed capture = %t, %v", ok, err)
	}
	if err := f.store.ReleaseMissedDigest(t.Context(), bindingOwnerID, 11300); err != nil {
		t.Fatal(err)
	}
	if f.count(t, "SELECT COUNT(*) FROM focus_items WHERE request_id=? AND checklist_id=?", f.request, digestTestChecklist) != 1 {
		t.Fatal("a queued prompt would be delivered twice")
	}
}
