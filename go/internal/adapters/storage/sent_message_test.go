package storage

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// enqueue stores the person's message; nothing is typed yet.
func (w *turnWorld) enqueue(id core.RequestID, text string) {
	w.Helper()
	in := passthroughFixtureInput()
	in.RequestID, in.AttemptID, in.Message = id, core.AttemptID("attempt-"+id), text
	w.clock.ms += 1000
	if _, err := w.service.Enqueue(w.Context(), in); err != nil {
		w.Fatal(err)
	}
}

// wake types a stored message and settles with the outcome.
func (w *turnWorld) wake(id core.RequestID, outcome core.WakeState) {
	w.Helper()
	w.clock.ms += 100
	claim, err := w.service.ClaimPassthroughWake(w.Context(), id, bindingOwnerID)
	if err != nil || claim.Generation == nil {
		w.Fatalf("claim %+v, %v", claim, err)
	}
	w.clock.ms += 50
	if err := w.service.SettleReleasedWake(w.Context(), core.ReleasedWakeSettlement{Proof: core.ReleasedWakeProof{RequestID: id, RecipientID: bindingOwnerID, Generation: *claim.Generation}, Outcome: outcome}); err != nil {
		w.Fatal(err)
	}
}

// chat is the timeline as a line: each entry with its delivery, and "+" when a
// turn has it.
func (w *turnWorld) chat(waiting bool) string {
	w.Helper()
	page, err := w.store.ReadResponseTimeline(w.Context(), ResponseTimelineQuery{IdentityID: bindingOwnerID, Limit: 50, NowMs: uint64(w.clock.ms), IncludeWaiting: waiting})
	if err != nil {
		w.Fatal(err)
	}
	var line []string
	for _, entry := range page.Entries {
		text := entry.Kind
		if entry.Kind == "input" {
			text = string(*entry.RequestID) + ":" + entry.Delivery
			if (entry.Message != nil) != waiting {
				w.Fatalf("%s: message facts %+v, asked %t", text, entry.Message, waiting)
			}
		}
		if entry.InputBatchID != nil {
			text += "+"
		}
		line = append(line, text)
	}
	return strings.Join(line, " ")
}

func (w *turnWorld) wantChat(waiting bool, want string) {
	w.Helper()
	if got := w.chat(waiting); got != want {
		w.Fatalf("the chat is\n %s, want\n %s", got, want)
	}
}

func TestMessageKeepsThePlaceWhereItWasSent(t *testing.T) {
	w := newTurnWorld(t)
	w.enqueue("early", "sent first")
	w.wantChat(true, "early:pending")
	w.wantChat(false, "")
	w.send("later", "sent second", false)
	w.final("answer to the second")
	w.wantChat(true, "early:pending later:delivered+ final+")
	w.wantChat(false, "later:delivered+ final+")

	w.wake("early", core.WakeSent)
	w.wantChat(true, "early:delivered later:delivered+ final+")
	w.prompt("sent first")
	w.wantChat(true, "early:delivered+ later:delivered+ final+")
	w.final("answer to the first")
	w.wantChat(true, "early:delivered+ later:delivered+ final+ final+")
	w.wantChat(false, "early:delivered+ later:delivered+ final+ final+")

	page, err := w.store.ReadResponseTimeline(t.Context(), ResponseTimelineQuery{IdentityID: bindingOwnerID, Limit: 50, NowMs: uint64(w.clock.ms), IncludeWaiting: true})
	if err != nil {
		t.Fatal(err)
	}
	first, last := page.Entries[0], page.Entries[3]
	if *first.InputBatchID != *last.InputBatchID || *first.InputBatchID == *page.Entries[1].InputBatchID {
		t.Fatal("the late answer is not joined to the early message")
	}
	if len(last.Acknowledgements) != 1 || last.Acknowledgements[0].RequestID != "early" {
		t.Fatalf("acknowledgement %+v", last.Acknowledgements)
	}
	if first.Message.State.State != "answered" || first.Message.SentAtMs >= page.Entries[1].Message.SentAtMs {
		t.Fatalf("message facts %+v", first.Message)
	}
}

func TestMessageThatWasNotTypedKeepsItsPlace(t *testing.T) {
	for _, outcome := range []core.WakeState{core.WakeUnavailable, core.WakeUncertain} {
		t.Run(string(outcome), func(t *testing.T) {
			w := newTurnWorld(t)
			w.prompt("work of its own") // The claim then links the message to this turn.
			w.enqueue("asked", "please check")
			w.enqueue("next", "and this")
			w.wake("asked", outcome)
			want := map[core.WakeState]string{core.WakeUnavailable: "asked:pending next:pending", core.WakeUncertain: "asked:uncertain+ next:pending"}[outcome]
			w.wantChat(true, want)
		})
	}
}

// A turn that takes a message proves that it arrived.
func TestUncertainMessageIsDeliveredOnceATurnTakesIt(t *testing.T) {
	w := newTurnWorld(t)
	w.enqueue("asked", "please check")
	w.wake("asked", core.WakeUncertain)
	w.wantChat(false, "asked:uncertain")
	w.prompt("please check")
	w.wantChat(false, "asked:delivered+")
}

func TestWaitingMessageLeavesWithItsRequest(t *testing.T) {
	w := newTurnWorld(t)
	w.enqueue("asked", "please check")
	w.clock.ms += 8 * core.RetentionDayMs
	w.wantChat(true, "")
}

// enqueueLong stores a message that is retained for 90 days and can be answered all the time.
func (w *turnWorld) enqueueLong(id core.RequestID, text string, mode core.RequestDeliveryMode) core.PreparedRequest {
	w.Helper()
	in := passthroughFixtureInput()
	in.RequestID, in.AttemptID, in.Message, in.RetentionDays = id, core.AttemptID("attempt-"+id), text, 90
	in.DeliveryPolicy.Mode = mode
	w.clock.ms += 1000
	in.ExpiresAtMs = 1 << 50 // a capture is committed at the time of the host
	prepared, err := w.service.Enqueue(w.Context(), in)
	if err != nil {
		w.Fatal(err)
	}
	editResumeFixture(w.T, w.store, "UPDATE request_attempts SET keep_reply=1 WHERE request_id=?", id)
	return prepared
}

func (w *turnWorld) wantKept(id core.RequestID) {
	w.Helper()
	page, err := w.store.ReadResponseTimeline(w.Context(), ResponseTimelineQuery{IdentityID: bindingOwnerID, Limit: 50, NowMs: uint64(w.clock.ms), IncludeWaiting: true})
	if err != nil {
		w.Fatal(err)
	}
	for _, entry := range page.Entries {
		if entry.Kind == "input" && *entry.RequestID == id {
			if entry.Message.KeepReply != "kept" {
				w.Fatalf("the reply to %s is %q", id, entry.Message.KeepReply)
			}
			return
		}
	}
	w.Fatalf("%s is not in the chat", id)
}

// The seven days of an entry count from when the message was taken. Another
// turn after eight days clears old entries, and the message stays.
func TestMessageThatWaitedLongerThanAWeek(t *testing.T) {
	type world struct {
		*turnWorld
		prepared core.PreparedRequest
	}
	for _, c := range []struct {
		name string
		mode core.RequestDeliveryMode
		take func(world)
		want string
	}{
		{"typed", core.RequestDeliveryPassthrough, func(w world) {
			w.wake("asked", core.WakeSent)
			w.prompt("please check")
			w.final("checked")
		}, "asked:delivered+ final+ final+"},
		{"typed, and the turn starts before that is settled", core.RequestDeliveryPassthrough, func(w world) {
			claim, err := w.service.ClaimPassthroughWake(w.Context(), "asked", bindingOwnerID)
			if err != nil || claim.Generation == nil {
				w.Fatalf("claim %+v, %v", claim, err)
			}
			w.prompt("please check")
			w.final("checked")
			if err := w.service.SettleReleasedWake(w.Context(), core.ReleasedWakeSettlement{Proof: core.ReleasedWakeProof{RequestID: "asked", RecipientID: bindingOwnerID, Generation: *claim.Generation}, Outcome: core.WakeSent}); err != nil {
				w.Fatal(err)
			}
		}, "asked:delivered+ final+ final+"},
		{"digest", core.RequestDeliveryRequest, func(w world) {
			editResumeFixture(w.T, w.store, "INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms) VALUES(?,'asked','fyi','incoming',11000)", bindingOwnerID)
			batch, err := w.store.Claim(w.Context(), core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
				Kind: core.DigestProjectionFull, Opportunity: core.DigestOpportunityIdle, NowMs: uint64(w.clock.ms)})
			if err != nil || batch == nil {
				w.Fatalf("claim %+v, %v", batch, err)
			}
			w.clock.ms += 100
			if ok, err := w.store.SettleDigestWakeLine(w.Context(), core.DigestSettlement{IdentityID: bindingOwnerID, ChecklistID: batch.ID,
				AttemptToken: batch.AttemptToken, Outcome: core.DigestStateDelivered, NowMs: uint64(w.clock.ms)}); err != nil || !ok {
				w.Fatal(ok, err)
			}
			w.clock.ms += 100
			w.prompt("1 item waits: asked")
			w.clock.ms += 100
			if _, err := w.service.SubmitResponse(w.Context(), core.SubmitResponse{RequestID: "asked", Receipt: w.prepared.Receipt, Body: "checked"}); err != nil {
				w.Fatal(err)
			}
		}, "asked:delivered+ final+ reply+"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newTurnWorld(t)
			prepared := w.enqueueLong("asked", "please check", c.mode)
			w.clock.ms += 8 * core.RetentionDayMs
			w.wantChat(true, "asked:pending")
			w.prompt("something else")
			w.final("done")
			w.wantChat(true, "asked:pending final+")
			c.take(world{w, prepared})
			w.wantChat(true, c.want)
			w.wantKept("asked")
			w.clock.ms += 6 * core.RetentionDayMs
			w.prompt("a later turn")
			w.wantChat(true, c.want)
			w.clock.ms += 2 * core.RetentionDayMs
			w.prompt("a turn after a week")
			w.wantChat(true, "")
		})
	}
}

// To acknowledge a request in the inbox neither hands it over nor answers it.
func TestAcknowledgedMessageStillWaits(t *testing.T) {
	w := newTurnWorld(t)
	w.enqueueLong("asked", "please check", core.RequestDeliveryRequest)
	if count, err := w.service.AckAllX(t.Context(), bindingOwnerID, core.XIncoming); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	w.wantChat(true, "asked:pending")
}

// What a page calls sendable is what Core then sends. A withdrawn message
// stays in the chat and does not stop those after it.
func TestOnlyWhatCoreSendsIsCalledSendable(t *testing.T) {
	w := newTurnWorld(t)
	sender := *passthroughFixtureInput().Originator.IdentityID
	w.enqueueLong("withdrawn", "one", core.RequestDeliveryRequest)
	w.enqueueLong("first", "two", core.RequestDeliveryRequest)
	w.enqueueLong("typed", "three", core.RequestDeliveryPassthrough)
	w.enqueueLong("expired", "four", core.RequestDeliveryRequest)
	w.enqueueLong("second", "five", core.RequestDeliveryRequest)
	editResumeFixture(t, w.store, "UPDATE request_attempts SET expires_at_ms=? WHERE request_id='expired'", w.clock.ms)
	w.clock.ms += core.ResponseAcceptanceWindowMs
	if _, err := w.service.Withdraw(t.Context(), sender, "withdrawn", "no longer needed"); err != nil {
		t.Fatal(err)
	}
	page, err := w.store.ReadResponseTimeline(t.Context(), ResponseTimelineQuery{IdentityID: bindingOwnerID, Limit: 50, NowMs: uint64(w.clock.ms), IncludeWaiting: true})
	if err != nil || len(page.Entries) != 5 {
		t.Fatal(len(page.Entries), err)
	}
	if state := page.Entries[0].Message.State; state.State != "not_sent" || state.Reason != "withdrawn" {
		t.Fatalf("withdrawn message: %+v", state)
	}
	var sent []string
	for _, entry := range page.Entries {
		_, refusal := w.service.ReleaseSendNow(t.Context(), core.RequestRef(*entry.RequestID), sender)
		if can := entry.Message.State.CanSendNow; can != (refusal == nil) {
			t.Errorf("%s: sendable %t, but Core says %v", *entry.RequestID, can, refusal)
		} else if can {
			sent = append(sent, string(*entry.RequestID))
		}
	}
	if got := strings.Join(sent, " "); got != "first second" {
		t.Fatal(got)
	}
}

// The limit counts a waiting message like every other entry, and the cursor
// leaves none out and repeats none.
func TestWaitingMessagesArePagedLikeTheRest(t *testing.T) {
	w := newTurnWorld(t)
	for n := range 7 {
		w.enqueue(core.RequestID(fmt.Sprintf("m%d", n)), "text")
	}
	var seen []string
	query := ResponseTimelineQuery{IdentityID: bindingOwnerID, Limit: 3, NowMs: uint64(w.clock.ms), IncludeWaiting: true}
	for {
		page, err := w.store.ReadResponseTimeline(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, entry := range page.Entries {
			ids = append(ids, string(*entry.RequestID))
		}
		seen = append(ids, seen...)
		if page.NextBefore == nil {
			break
		}
		query.BeforeSequence = page.NextBefore
	}
	if got := strings.Join(seen, " "); got != "m0 m1 m2 m3 m4 m5 m6" {
		t.Fatal(got)
	}
}

func TestAnsweredWithoutATurnIsDelivered(t *testing.T) {
	w := newTurnWorld(t)
	in := holdRequest()
	in.RequestID = "asked"
	prepared, err := w.service.Enqueue(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	w.wantChat(true, "asked:pending")
	if _, err := w.service.SubmitResponse(t.Context(), core.SubmitResponse{RequestID: in.RequestID, Receipt: prepared.Receipt, Body: "done"}); err != nil {
		t.Fatal(err)
	}
	w.wantChat(true, "asked:delivered reply")
}

// A normal send expires after an hour. Send now takes it until its answer is
// no longer accepted, and what the page says is what Core does.
func TestSendNowIsOpenAsLongAsAnAnswerIsAccepted(t *testing.T) {
	sender := *passthroughFixtureInput().Originator.IdentityID
	for _, c := range []struct {
		name           string
		days           uint64
		after          int64
		reason         string
		open, digested bool
	}{
		{"after two hours", 90, 2 * core.RequestMinExpiryMs, "waiting_for_delivery", true, true},
		{"just before the end", 90, core.ResponseAcceptanceWindowMs - 1, "waiting_for_delivery", true, true},
		{"at the end", 90, core.ResponseAcceptanceWindowMs, "expired", false, false},
		{"its text is gone", 1, core.RetentionDayMs, "waiting_for_delivery", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newTurnWorld(t)
			in := passthroughFixtureInput()
			in.RequestID, in.RetentionDays, in.DeliveryPolicy.Mode = sendNowID, c.days, core.RequestDeliveryRequest
			w.clock.ms += 1000
			if _, err := w.service.Enqueue(t.Context(), in); err != nil {
				t.Fatal(err)
			}
			editResumeFixture(t, w.store, "INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms) VALUES(?,?,'fyi','incoming',11000)", bindingOwnerID, in.RequestID)
			w.clock.ms += c.after
			page, err := w.store.ReadResponseTimeline(t.Context(), ResponseTimelineQuery{IdentityID: bindingOwnerID, Limit: 5, NowMs: uint64(w.clock.ms), IncludeWaiting: true})
			if err != nil || len(page.Entries) != 1 {
				t.Fatal(len(page.Entries), err)
			}
			state := page.Entries[0].Message.State
			if held := state.Reason == "held_to_save_usage"; !held && state.Reason != c.reason || held && c.reason == "expired" || state.CanSendNow != c.open {
				t.Errorf("the page says %+v", state)
			}
			due, err := w.store.MarkDue(t.Context(), core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: uint64(w.clock.ms)})
			if err != nil || (due.HeldCount == 1) != c.digested {
				t.Errorf("the Digest holds %+v, %v", due, err)
			}
			_, err = w.service.ReleaseSendNow(t.Context(), core.RequestRef(in.RequestID), sender)
			if !c.open {
				requireRequestFailure(t, err, "SEND_NOW_CLOSED", 1)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// The release is worth nothing without the text that it types.
			query := core.ReleasedWakeQuery{RequestID: in.RequestID, RecipientID: bindingOwnerID, SendNow: true}
			payload, err := w.service.ReadClaimedWake(t.Context(), requireClaim(t, w.service, query))
			if err != nil || payload == nil || payload.Message != in.Message {
				t.Fatalf("payload %+v, %v", payload, err)
			}
		})
	}
}

// Only Send now has the longer time: another wake ends with the expiry.
func TestOrdinaryWakeKeepsItsExpiry(t *testing.T) {
	w := newTurnWorld(t)
	in := passthroughFixtureInput()
	in.RequestID, in.RetentionDays, in.DeliveryPolicy.Mode = sendNowID, 90, core.RequestDeliveryRequest
	if _, err := w.service.Enqueue(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	w.clock.ms += core.RequestMinExpiryMs
	proof := requireClaim(t, w.service, core.ReleasedWakeQuery{RequestID: in.RequestID, RecipientID: bindingOwnerID})
	if payload, err := w.service.ReadClaimedWake(t.Context(), proof); err != nil || payload != nil {
		t.Fatalf("payload %+v, %v", payload, err)
	}
}

func TestMessageToAPersonHasNoTimeline(t *testing.T) {
	w := newTurnWorld(t)
	in := inboxRequest("to-person")
	person := *passthroughFixtureInput().Originator.IdentityID
	in.Originator = core.Originator{Kind: core.OriginatorUnknown}
	in.Recipient, in.Route = &person, core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &person}
	if _, err := w.service.Enqueue(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := w.store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM capture_entries").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

// seedWaitingMessages stores messages m-0… to one agent, as a store without
// the entry at the time of sending has them.
func seedWaitingMessages(t *testing.T, conn *sql.Conn, count int) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO identities(id,name,canonical_name,created_at,updated_at)
		VALUES('agent','Agent','agent','now','now'),('person','Person','person','now','now');
		INSERT INTO identity_metadata VALUES('person','user','true')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM n WHERE i+1<?)
		INSERT INTO request_attempts(attempt_id,request_id,originator_kind,originator_identity_id,recipient_identity_id,route_kind,
			wait_active,status,inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,
			message_text,message_bytes,message_expires_at_ms,recipient_attention_revision)
		SELECT 'a-'||i,'m-'||i,'explicit','person','agent','inbox',0,'queued',0,0,1000+i,9000000,9000000,'text',4,9000000,i+1 FROM n`, count); err != nil {
		t.Fatal(err)
	}
}

func TestWaitingMessageMigration(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 118)
	seedWaitingMessages(t, conn, 10)
	execMigrationTest(t, conn, `UPDATE request_attempts SET wake_state='sent' WHERE request_id='m-2';
		UPDATE request_attempts SET response_submitted_at_ms=5 WHERE request_id='m-3';
		INSERT INTO request_passthrough(request_id,delivered_at_ms,state) VALUES('m-4',5,'pending');
		INSERT INTO request_turns(request_id,started_ms) VALUES('m-5',5);
		INSERT INTO capture_entries(identity_id,kind,request_id,delivery,created_ms) VALUES('agent','input','m-6','pending',5);
		UPDATE request_attempts SET recipient_attention_acknowledged_revision=recipient_attention_revision WHERE request_id='m-7'`)
	if err := migrateThrough(t.Context(), conn, 119); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		var got string
		if err := conn.QueryRowContext(t.Context(), `SELECT group_concat(request_id||':'||delivery||':'||created_ms,' ') FROM
			(SELECT * FROM capture_entries ORDER BY sequence)`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	const want = "m-6:pending:5 m-0:pending:1000 m-1:pending:1001 m-7:pending:1007 m-8:pending:1008 m-9:pending:1009"
	if got := read(); got != want {
		t.Fatalf("entries\n %s, want\n %s", got, want)
	}
	if err := migrateThrough(t.Context(), conn, 119); err != nil || read() != want {
		t.Fatalf("a second start changed it: %v %s", err, read())
	}
}

// A page reads its messages together; each one reads as it does alone.
func TestPageTellsOfEachMessageWhatItTellsAlone(t *testing.T) {
	w := newTurnWorld(t)
	w.send("answered", "one", false)
	w.final("the answer")
	w.send("silent", "two", false)
	w.prompt("typed by hand")
	for _, id := range []core.RequestID{"held", "talk", "waits", "unsent", "typed", "uncertain"} {
		w.enqueue(id, "message "+string(id))
	}
	w.wake("unsent", core.WakeUnavailable)
	w.wake("typed", core.WakeSent)
	w.wake("uncertain", core.WakeUncertain)
	editResumeFixture(t, w.store, "INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms) VALUES(?,'held','fyi','incoming',10100)", bindingOwnerID)
	w.enqueueLong("early", "sendable", core.RequestDeliveryRequest)
	w.enqueueLong("withdrawn", "withdrawn", core.RequestDeliveryRequest)
	if _, err := w.service.Withdraw(t.Context(), *passthroughFixtureInput().Originator.IdentityID, "withdrawn", "no longer needed"); err != nil {
		t.Fatal(err)
	}
	editResumeFixture(t, w.store, "INSERT INTO orchestration_talk_holds(request_id,from_id,to_id,held_ms) VALUES('talk',?,?,10100)",
		*passthroughFixtureInput().Originator.IdentityID, bindingOwnerID)
	states := map[string]bool{}
	for _, later := range []int64{0, 5 * 60_000, 2 * core.RetentionDayMs} {
		now := uint64(w.clock.ms + later)
		page, err := w.store.ReadResponseTimeline(t.Context(), ResponseTimelineQuery{IdentityID: bindingOwnerID, Limit: 50, NowMs: now, IncludeWaiting: true})
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		if err := w.store.transact(t.Context(), true, func(r records) error {
			for _, entry := range page.Entries {
				if entry.Kind != "input" {
					continue
				}
				seen++
				attempt, err := r.Requests().FindByID(*entry.RequestID)
				if err != nil {
					return err
				}
				alone := deliveryProjector{r: r, now: now}
				if alone.calendar, err = readDigestCalendar(r.one(digestCalendarSelection)); err != nil {
					return err
				}
				want, err := alone.project(*attempt)
				if err != nil {
					return err
				}
				if !reflect.DeepEqual(entry.Message.State, want) || entry.Message.SentAtMs != attempt.PreparedAtMs {
					t.Errorf("%s after %d ms: %+v, alone %+v", *entry.RequestID, later, entry.Message.State, want)
				}
				states[string(want.Reason)] = true
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if seen != 10 {
			t.Fatalf("%d messages", seen)
		}
	}
	if len(states) < 7 {
		t.Fatalf("the messages have too few states to compare: %v", states)
	}
}
