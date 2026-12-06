package storage

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	testTerminal                  = "term_0123456789abcdef0123456789abcdef"
	otherTerminal                 = "term_fedcba9876543210fedcba9876543210"
	sendStartMs                   = 10_000
	sendMember    core.IdentityID = "e7619719-ecb0-4f28-975a-9cdabea68ace"
)

type terminalSendFixture struct {
	t         *testing.T
	store     *Storage
	service   *RequestService
	clock     *requestClock
	operation int
}

func newTerminalSendFixture(t *testing.T) *terminalSendFixture {
	t.Helper()
	store := bindingFixture(t)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{
			ID: sendMember, Name: "gui-4", CanonicalName: "gui-4", Lifetime: core.LifetimeSaved,
		}, 1000)
	})
	editResumeFixture(t, store, "INSERT INTO identity_metadata(identity_id,key,value) VALUES (?,'user','true')", bindingOtherID)
	clock := &requestClock{ms: sendStartMs}
	return &terminalSendFixture{t: t, store: store, service: NewRequestService(store, clock), clock: clock}
}

func (f *terminalSendFixture) create(terminal, line string, now int64) (core.TerminalSend, error) {
	f.t.Helper()
	f.clock.ms = now
	f.operation++
	agent := bindingOwnerID
	in := core.DispatchInput{
		OperationID:  core.DispatchOperationID(fmt.Sprintf("d0000000-0000-4000-8000-%012d", f.operation)),
		RecipientIDs: []core.IdentityID{bindingOtherID}, Kind: core.RequestKindRequest,
		Origin: core.RequestOriginAutomation, Originator: core.Originator{Kind: core.OriginatorVerified, IdentityID: &agent},
		Message: "Type one line into gui-4 › Terminal 1, then Enter:\n" + line, Mode: core.RequestDeliveryRequest,
	}
	send := core.NewTerminalSend{TerminalID: terminal, MemberIdentityID: sendMember, SenderIdentityID: agent, Line: line}
	receipt, stored, err := f.service.CreateTerminalSend(f.t.Context(), in, send, 7)
	if err == nil && (!receipt.Valid() || len(receipt.Items) != 1 ||
		receipt.Items[0].RequestID != stored.RequestID || receipt.Items[0].Acceptance != core.DispatchQueued) {
		f.t.Fatalf("mismatched send and receipt: %+v, %+v", stored, receipt)
	}
	return stored, err
}

func (f *terminalSendFixture) send(terminal, line string, now int64) core.TerminalSend {
	f.t.Helper()
	send, err := f.create(terminal, line, now)
	if err != nil {
		f.t.Fatal(err)
	}
	return send
}

func (f *terminalSendFixture) assertFinal(id core.RequestID, want string) {
	f.t.Helper()
	result, err := f.service.Result(f.t.Context(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	if want == "" {
		if result.Final != nil {
			f.t.Fatalf("unexpected final: %+v", result.Final)
		}
		return
	}
	if result.Final == nil || result.Final.Body != want {
		f.t.Fatalf("final = %+v, want %q", result.Final, want)
	}
}

func TestTerminalSendRateAndQueue(t *testing.T) {
	f := newTerminalSendFixture(t)
	first := f.send(testTerminal, "make a", sendStartMs)
	_, err := f.create(testTerminal, "make b", sendStartMs+999)
	requireRequestFailure(t, err, "TERMINAL_SEND_RATE", 1)
	f.send(otherTerminal, "make x", sendStartMs+999)
	f.send(testTerminal, "make b", sendStartMs+1000)
	f.send(testTerminal, "make c", sendStartMs+2000)
	_, err = f.create(testTerminal, "make d", sendStartMs+3000)
	requireRequestFailure(t, err, "TERMINAL_SEND_QUEUE_FULL", 1)
	assertDispatchRows(t, f.store, 4, 4)
	listed, err := f.service.ListTerminalSends(t.Context())
	if err != nil || len(listed) != 4 || !reflect.DeepEqual(listed[0], first) {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
	denied, err := f.service.AnswerTerminalSend(t.Context(), first.RequestID, false, nil)
	if err != nil || denied.State != core.TerminalSendDenied {
		t.Fatalf("deny = %+v, %v", denied, err)
	}
	f.assertFinal(first.RequestID, "Denied: nothing was typed.")
	f.send(testTerminal, "make d", sendStartMs+4000)
}

func TestTerminalSendRequiresAllowOrDeny(t *testing.T) {
	f := newTerminalSendFixture(t)
	send := f.send(testTerminal, "cargo test", sendStartMs)
	ctx := t.Context()
	got, err := f.service.TerminalSend(ctx, send.RequestID)
	if err != nil || got == nil || !reflect.DeepEqual(*got, send) || got.Line != "cargo test" ||
		got.TerminalID != testTerminal || got.MemberIdentityID != sendMember || got.State != core.TerminalSendPending {
		t.Fatalf("stored send = %+v, %v", got, err)
	}
	detail, err := f.service.ShowX(ctx, bindingOtherID, core.XIncoming, send.RequestID)
	if err != nil || detail.Prompt == nil || *detail.Prompt != "Type one line into gui-4 › Terminal 1, then Enter:\ncargo test" {
		t.Fatalf("request detail = %+v, %v", detail, err)
	}
	page, err := f.service.Inbox(ctx, core.InboxQuery{Recipient: bindingOtherID})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("ordinary answer inbox = %+v, %v", page, err)
	}
	_, err = f.service.Answer(ctx, core.AnswerRequest{Recipient: bindingOtherID, RequestID: &send.RequestID, Body: "sure"})
	requireRequestFailure(t, err, "TERMINAL_SEND_ANSWER_REQUIRED", 1)
	if err := f.store.transact(ctx, false, func(r records) error {
		outcome, err := recordCapturedFinal(r, send.RequestID, "sure", sendStartMs+1)
		if err == nil && outcome != "closed" {
			return fmt.Errorf("captured answer outcome = %q", outcome)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.assertFinal(send.RequestID, "")
}

func TestTerminalSendExpiryAndFinish(t *testing.T) {
	f := newTerminalSendFixture(t)
	ctx := t.Context()
	allowedSend := f.send(testTerminal, "make", sendStartMs)
	via := "board"
	f.clock.ms++
	allowed, err := f.service.AnswerTerminalSend(ctx, allowedSend.RequestID, true, &via)
	if err != nil || allowed.State != core.TerminalSendAllowed || allowed.AnsweredVia == nil ||
		*allowed.AnsweredVia != via || allowed.SettledAtMs != nil {
		t.Fatalf("allow = %+v, %v", allowed, err)
	}
	_, err = f.service.AnswerTerminalSend(ctx, allowedSend.RequestID, false, nil)
	requireRequestFailure(t, err, "TERMINAL_SEND_NOT_OPEN", 1)
	f.assertFinal(allowedSend.RequestID, "")
	late := f.send(testTerminal, "make late", sendStartMs+1000)
	f.clock.ms = int64(late.ExpiresAtMs)
	before, err := f.service.TerminalSend(ctx, late.RequestID)
	if err != nil || before == nil || before.State != core.TerminalSendPending {
		t.Fatalf("get must not sweep: %+v, %v", before, err)
	}
	_, err = f.service.AnswerTerminalSend(ctx, late.RequestID, true, nil)
	requireRequestFailure(t, err, "TERMINAL_SEND_NOT_OPEN", 1)
	f.assertFinal(late.RequestID, "Expired: nobody answered within 10 minutes; nothing was typed.")
	listed, err := f.service.ListTerminalSends(ctx)
	if err != nil || len(listed) != 2 || listed[0].State != core.TerminalSendAllowed || listed[1].State != core.TerminalSendExpired {
		t.Fatalf("listed after expiry = %+v, %v", listed, err)
	}
	names := core.TerminalSendTyping{Member: "gui-4", Terminal: "Terminal 1"}
	if err := f.service.FinishTerminalSend(ctx, allowedSend.RequestID, names); err != nil {
		t.Fatal(err)
	}
	f.assertFinal(allowedSend.RequestID, "Allowed: the line was typed into gui-4 › Terminal 1.")
	f.clock.ms += terminalSendListedMs
	listed, err = f.service.ListTerminalSends(ctx)
	if err != nil || len(listed) != 2 {
		t.Fatalf("inclusive listed floor = %+v, %v", listed, err)
	}
	f.clock.ms++
	listed, err = f.service.ListTerminalSends(ctx)
	if err != nil || len(listed) != 0 {
		t.Fatalf("past listed floor = %+v, %v", listed, err)
	}

	failed := f.send(testTerminal, "make again", f.clock.ms)
	if _, err := f.service.AnswerTerminalSend(ctx, failed.RequestID, true, nil); err != nil {
		t.Fatal(err)
	}
	failure := "TERMINAL_UNAVAILABLE"
	failedTyping := names
	failedTyping.Failure = &failure
	if err := f.service.FinishTerminalSend(ctx, failed.RequestID, failedTyping); err != nil {
		t.Fatal(err)
	}
	if err := f.service.FinishTerminalSend(ctx, failed.RequestID, names); err != nil {
		t.Fatal(err)
	}
	got, err := f.service.TerminalSend(ctx, failed.RequestID)
	if err != nil || got == nil || got.State != core.TerminalSendFailed || got.Failure == nil || *got.Failure != failure {
		t.Fatalf("failed send = %+v, %v", got, err)
	}
	f.assertFinal(failed.RequestID, "Allowed, but nothing was typed into gui-4 › Terminal 1: TERMINAL_UNAVAILABLE.")
}

func TestTerminalSendRollsBackPartialWrites(t *testing.T) {
	f := newTerminalSendFixture(t)
	editResumeFixture(t, f.store, `CREATE TRIGGER refuse_send BEFORE INSERT ON terminal_sends
		BEGIN SELECT RAISE(ABORT, 'fixture: send refused'); END`)
	if _, err := f.create(testTerminal, "make", sendStartMs); err == nil {
		t.Fatal("terminal insert unexpectedly succeeded")
	}
	assertDispatchRows(t, f.store, 0, 0)
	editResumeFixture(t, f.store, "DROP TRIGGER refuse_send")
	send := f.send(testTerminal, "make", sendStartMs)
	editResumeFixture(t, f.store, `CREATE TRIGGER refuse_final BEFORE INSERT ON request_responses
		BEGIN SELECT RAISE(ABORT, 'fixture: final refused'); END`)
	via := "board"
	if _, err := f.service.AnswerTerminalSend(t.Context(), send.RequestID, false, &via); err == nil {
		t.Fatal("final insert unexpectedly succeeded")
	}
	got, err := f.service.TerminalSend(t.Context(), send.RequestID)
	if err != nil || got == nil || !reflect.DeepEqual(*got, send) {
		t.Fatalf("failed final changed send = %+v, %v", got, err)
	}
	f.assertFinal(send.RequestID, "")
}
