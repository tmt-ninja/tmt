package storage

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestDeliveryMergesHeldCountdownAndApprovalAcrossInboxAndX(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	first, _ := seedDigestRequest(t, store, 1, false)
	second, _ := seedDigestRequest(t, store, 2, false)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	if _, err := store.db.ExecContext(ctx, `UPDATE focus_items SET created_at_ms=10600 WHERE request_id=?`, second); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET runtime_state='running',runtime_pid=601,
		runtime_start_identity='runtime',launch_owner_pid=600,launch_owner_start_identity='owner',
		observed_provider_session_id='session' WHERE id=?`, binding.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
		VALUES (?,'claude','claude','default','session',3,
		'{"activity":{"session":"session","pid":601,"start":"runtime","state":"waiting","turn":null,"sinceMs":11000,"lastActivityMs":11000}}')`,
		bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	limit := uint64(8000)
	if _, err := store.WritePolicy(ctx, core.DigestPolicyWrite{IdentityID: bindingOwnerID, OwnerID: bindingOtherID,
		SetterID: bindingOtherID, UntilMs: 30000, MaxHoldMs: &limit, NowMs: 11000}); err != nil {
		t.Fatal(err)
	}
	clock := &requestClock{ms: 12_000}
	service := NewRequestService(store, clock)
	check := func(latest uint64, canSend bool) {
		t.Helper()
		inbox, err := service.Inbox(ctx, core.InboxQuery{Recipient: bindingOwnerID})
		if err != nil || len(inbox.Items) != 2 {
			t.Fatalf("inbox = %+v, %v", inbox, err)
		}
		x, err := service.ListX(ctx, core.XQuery{Identity: bindingOwnerID, Direction: core.XIncoming})
		if err != nil || len(x.Items) != 2 {
			t.Fatalf("X page = %+v, %v", x, err)
		}
		show, err := service.ShowX(ctx, bindingOwnerID, core.XIncoming, second)
		if err != nil {
			t.Fatal(err)
		}
		remaining := latest - min(latest, uint64(clock.ms))
		want := core.DeliveryView{
			State: "batched", Reason: "held_to_save_usage", ReasonText: "batched to save usage, sends when the agent finishes this turn",
			LatestMs: &latest, RemainingMs: &remaining, CanSendNow: canSend,
		}
		for _, got := range []core.DeliveryView{inbox.Items[0].MessageState, inbox.Items[1].MessageState,
			x.Items[0].MessageState, x.Items[1].MessageState, show.Exchange.MessageState} {
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("shared view = %+v, want %+v", got, want)
			}
		}
	}
	check(18_500, false)
	_, err := service.ReleaseSendNow(ctx, core.RequestRef(first), bindingOtherID)
	failure := requireRequestFailure(t, err, "SEND_NOW_NOT_AVAILABLE", 1)
	if failure.Message != "Could not send now: batched to save usage, sends when the agent finishes this turn" {
		t.Fatal(failure.Message)
	}
	if _, err := store.SyncReceiving(ctx, core.DigestReceivingWrite{Enabled: true,
		Default: core.OrchReceiving{Mode: core.OrchReceivingBatch, IntervalMs: 60_000}}); err != nil {
		t.Fatal(err)
	}
	check(70_500, false)
	clock.ms = 30_000
	check(18_500, false)
	clock.ms = 12_000
	if _, err := store.db.ExecContext(ctx, "INSERT INTO identity_metadata VALUES (?,'user','true')", bindingOtherID); err != nil {
		t.Fatal(err)
	}
	check(18_500, false)
	if _, err := store.db.ExecContext(ctx, "UPDATE identity_metadata SET value='false' WHERE identity_id=? AND key='user'", bindingOtherID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE identity_session_preferences
		SET driver_state=json_set(driver_state,'$.activity.pid',777) WHERE identity_id=?`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	check(70_500, true)
	if _, err := service.ReleaseSendNow(ctx, core.RequestRef(first), bindingOtherID); err != nil {
		t.Fatalf("activity for a superseded runtime blocked send now: %v", err)
	}
}

func TestDeliveryUsesRetainedPassthroughWindowAndTurnEnd(t *testing.T) {
	parallelStorageFixture(t)
	store, service, clock := seedRequestService(t)
	ctx := t.Context()
	if _, err := service.Enqueue(ctx, inboxRequest(sendNowID)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE request_attempts SET wake_state='sent' WHERE request_id=?", sendNowID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO request_turns VALUES (?,10000,11000)", sendNowID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Enqueue(ctx, inboxRequest("zzz-lookahead")); err != nil {
		t.Fatal(err)
	}
	show := func(reason string) {
		t.Helper()
		x, err := service.ShowX(ctx, "receiver", core.XIncoming, sendNowID)
		if err != nil || x.Exchange.MessageState.State != "unconfirmed" || x.Exchange.MessageState.Reason != reason {
			t.Fatalf("delivery = %+v, %v, want %s", x.Exchange.MessageState, err, reason)
		}
		page, err := service.Inbox(ctx, core.InboxQuery{Recipient: "receiver", Limit: 1})
		if err != nil || !page.More || len(page.Items) != 1 || page.Items[0].RequestID != sendNowID || !reflect.DeepEqual(page.Items[0].MessageState, x.Exchange.MessageState) {
			t.Fatalf("inbox = %+v, %v, want first delivery %+v with more", page, err, x.Exchange.MessageState)
		}
	}
	show("turn_ended_without_reply")
	if _, err := store.db.ExecContext(ctx, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state)
		VALUES (?,10000,'pending')`, sendNowID); err != nil {
		t.Fatal(err)
	}
	clock.ms = 10_000 + int64(core.DeliveryBindWindowMs)
	show("turn_ended_without_reply")
	clock.ms++
	show("no_turn_started")
}

func TestQueuedAgyReplyWaitsForExactInputThroughTenMinutes(t *testing.T) {
	for _, delta := range []uint64{0, 1} {
		name := "matched at deadline"
		if delta != 0 {
			name = "unmatched after deadline"
		}
		t.Run(name, func(t *testing.T) {
			store, service, _ := seedRequestService(t)
			ctx := t.Context()
			input := inboxRequest(sendNowID)
			if _, err := service.Enqueue(ctx, input); err != nil {
				t.Fatal(err)
			}
			const prompt = "Queued request route"
			const delivered = uint64(10000)
			if ok, err := store.StartDigestReplyCapture(ctx, input.RequestID, prompt, delivered); err != nil || !ok {
				t.Fatalf("pending: %v %v", ok, err)
			}
			if err := store.transact(ctx, false, func(r records) error {
				attempt, err := r.Requests().FindByID(input.RequestID)
				if err != nil || attempt == nil {
					t.Fatalf("missing attempt: %v", err)
				}
				const stop = delivered + 209000
				if err := settleHookPassthrough(r, &core.HookPendingCapture{Identity: "receiver", Session: "session", Provider: "agy", NowMs: stop}, 0, stop); err != nil {
					return err
				}
				if ok, err := bindPassthroughPrompt(r, core.DriverAgy, "receiver", "session", nil, "other input", stop+9000); err != nil || ok {
					t.Fatalf("unrelated input bound: %v %v", ok, err)
				}
				const deadline = delivered + 600000
				for _, now := range []uint64{stop, deadline} {
					if answer, err := (&deliveryProjector{r: r, now: now}).readAnswer(*attempt); err != nil || answer != core.DeliveryNoAnswer {
						t.Fatalf("early settlement at %d: %v %v", now, answer, err)
					}
				}
				if ok, err := bindPassthroughPrompt(r, core.DriverAgy, "receiver", "session", nil, prompt, deadline+delta); err != nil || ok != (delta == 0) {
					t.Fatalf("deadline bind: %v %v", ok, err)
				}
				want := core.DeliveryNoAnswer
				if delta != 0 {
					want = core.DeliveryNoTurnStarted
				}
				if answer, err := (&deliveryProjector{r: r, now: deadline + 1}).readAnswer(*attempt); err != nil || answer != want {
					t.Fatalf("deadline settlement: %v %v want %v", answer, err, want)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCaptureOnlyReplyBindsTypedPromptAndSettlesFirstFinal(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, wantRefusal string
	}{
		{name: "records full final"},
		{name: "keeps the first final"},
		{name: "closed request", wantRefusal: "closed"},
		{name: "oversize final", wantRefusal: "too_large"},
		{name: "rolls back a partial final", wantRefusal: "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, service, clock := seedRequestService(t)
			ctx := t.Context()
			input := inboxRequest(sendNowID)
			prepared, err := service.Enqueue(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			const prompt = "exact rendered prompt, with a context prefix"
			if started, err := service.StartReplyCapture(ctx, input.RequestID, prompt); err != nil || started {
				t.Fatalf("unclaimed wake started capture: %t, %v", started, err)
			}
			editResumeFixture(t, store, "UPDATE request_attempts SET wake_state='claimed' WHERE request_id=?", input.RequestID)
			if started, err := service.StartReplyCapture(ctx, input.RequestID, prompt); err != nil || !started {
				t.Fatalf("claimed wake start = %t, %v", started, err)
			}
			if started, err := service.StartChecklistReplyCapture(ctx, input.RequestID, "retry must not replace prompt"); err != nil || !started {
				t.Fatalf("checklist replay = %t, %v", started, err)
			}
			turn := "turn"
			if err := store.transact(ctx, false, func(r records) error {
				bound, err := bindPassthroughPrompt(r, core.DriverCodex, "receiver", "session", nil, input.Message, 10100)
				if err != nil || bound {
					t.Fatalf("bare request text bound the capture: %t, %v", bound, err)
				}
				bound, err = bindPassthroughPrompt(r, core.DriverCodex, "receiver", "session", nil, prompt, 10100)
				if err != nil || !bound {
					t.Fatalf("exact rendered prompt bind = %t, %v", bound, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			clock.ms = 10200
			body := strings.Repeat("é", 5000)
			want := body
			switch tc.name {
			case "keeps the first final":
				want = "original response"
				if _, err := service.SubmitResponse(ctx, core.SubmitResponse{
					RequestID: input.RequestID, Body: want, Receipt: prepared.Receipt,
				}); err != nil {
					t.Fatal(err)
				}
			case "closed request":
				if _, err := service.Withdraw(ctx, "sender", input.RequestID, "withdraw test"); err != nil {
					t.Fatal(err)
				}
			case "oversize final":
				body = strings.Repeat("a", core.MaxExchangeTextBytes+1)
			case "rolls back a partial final":
				editResumeFixture(t, store, `CREATE TRIGGER refuse_captured_reply_stamp
					BEFORE UPDATE OF response_submitted_at_ms ON request_attempts
					BEGIN SELECT RAISE(ABORT,'fixture stamp failure'); END`)
			}
			if err := store.transact(ctx, false, func(r records) error {
				return settleHookPassthrough(r, &core.HookPendingCapture{
					Identity: "receiver", Session: "session", Turn: &turn, Provider: "agy", NowMs: 10300,
					Response: &core.HookFinalText{Text: body, OriginalBytes: uint64(len(body))},
				}, 1, 10300)
			}); err != nil {
				t.Fatal(err)
			}
			var state, stamp, captured string
			var truncated bool
			if err := store.db.QueryRowContext(ctx, `SELECT state,COALESCE(reply_refusal,''),answer_text,answer_truncated
				FROM request_passthrough WHERE request_id=?`, input.RequestID).Scan(&state, &stamp, &captured, &truncated); err != nil ||
				state != "answered" || stamp != tc.wantRefusal || !truncated || captured != body[:8192] {
				t.Fatalf("capture state=%q refusal=%q bytes=%d truncated=%t err=%v", state, stamp, len(captured), truncated, err)
			}
			if err := store.transact(ctx, true, func(r records) error {
				final, err := r.Responses().FindByRequest(input.RequestID)
				if err != nil {
					return err
				}
				if tc.wantRefusal == "" {
					if final == nil || final.Body != want {
						t.Fatalf("final missing or changed: present=%t", final != nil)
					}
					return nil
				}
				attempt, err := r.Requests().FindByID(input.RequestID)
				if err != nil {
					return err
				}
				if final != nil || attempt.ResponseSubmittedAtMs != nil {
					t.Fatal("refused reply left a partial final")
				}
				answer, err := (&deliveryProjector{r: r, now: 10300}).readAnswer(*attempt)
				if err != nil || answer != core.DeliveryReplyNotRecorded {
					t.Fatalf("answer = %v, %v", answer, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCombinedAgyPromptRequiresCompleteOrderedDeliveries(t *testing.T) {
	const second core.RequestID = "req_22222222-2222-4222-8222-222222222222"
	const whole core.RequestID = "req_33333333-3333-4333-8333-333333333333"
	pair := []core.RequestID{sendNowID, second}
	for _, tc := range []struct {
		name   string
		driver core.DriverName
		prompt string
		want   []core.RequestID
	}{
		{"complete", core.DriverAgy, " first!\r\nsecond ", pair},
		{"reordered", core.DriverAgy, "second\nfirst!", nil},
		{"truncated", core.DriverAgy, "first!\nsecon", nil},
		{"extra text", core.DriverAgy, "first!\nsecond\nextra", nil},
		{"missing newline", core.DriverAgy, "first!second", nil},
		{"unknown sender", core.DriverAgy, "first!\nsecond", nil},
		{"three", core.DriverAgy, "first!\nsecond\nthird", []core.RequestID{sendNowID, second, whole}},
		{"different sender", core.DriverAgy, "first!\nsecond", nil},
		{"expired first", core.DriverAgy, "first!\nsecond", nil},
		{"unrecorded", core.DriverAgy, "first!\nsecond", nil},
		{"duplicate", core.DriverAgy, "first!\nfirst!", pair},
		{"single wins", core.DriverAgy, "first!\nsecond", []core.RequestID{whole}},
		{"Codex", core.DriverCodex, "first!\nsecond", nil},
		{"Claude", core.DriverClaude, "first!\nsecond", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, service, _ := seedRequestService(t)
			ctx := t.Context()
			enqueue := func(id core.RequestID, text string, at uint64) {
				t.Helper()
				input := inboxRequest(id)
				if tc.name == "unknown sender" {
					input.Originator = core.Originator{Kind: core.OriginatorUnknown}
				}
				if id == second && tc.name == "different sender" {
					input.Originator.IdentityID = new(core.IdentityID("other"))
				}
				if _, err := service.Enqueue(ctx, input); err != nil {
					t.Fatal(err)
				}
				if ok, err := store.StartDigestReplyCapture(ctx, id, text, at); err != nil || !ok {
					t.Fatalf("capture %s: %t %v", id, ok, err)
				}
			}
			enqueue(sendNowID, "first！", 10000)
			next := "second"
			if tc.name == "duplicate" {
				next = "first!"
			}
			enqueue(second, next, 10001)
			now := uint64(10002)
			switch tc.name {
			case "three":
				enqueue(whole, "third", now)
			case "single wins":
				enqueue(whole, tc.prompt, now)
			case "expired first":
				now = 10001 + core.DeliveryBindWindowMs
			case "unrecorded":
				editResumeFixture(t, store, "UPDATE request_passthrough SET records_reply=0 WHERE request_id=?", second)
			}
			if err := store.transact(ctx, true, func(r records) error {
				got, err := matchingPassthroughPrompts(r, tc.driver, "receiver", tc.prompt, now)
				if err == nil && !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("matched %v, want %v", got, tc.want)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
