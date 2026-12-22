package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type digestTestClock int64

func (c digestTestClock) NowMs() int64 { return int64(c) }

func TestUnmanagedTmuxDigestTargetUsesPreferredHookClass(t *testing.T) {
	for _, tc := range []struct {
		preferred core.DriverName
		want      bool
	}{
		{core.DriverGemini, true},
		{"pi", true},
		{core.DriverClaude, false},
		{"unknown", false},
	} {
		t.Run(string(tc.preferred), func(t *testing.T) {
			snapshot := &core.ResumeSnapshot{PreferredDriver: &tc.preferred, PriorBinding: &core.Binding{
				Server: core.ServerEvidence{Host: "tmux"}, PaneIncarnation: new("start"),
				Session: core.BindingSessionState{RuntimeState: "unknown"},
			}}
			if got := unmanagedTmuxDigestTarget(snapshot); got != tc.want {
				t.Fatalf("ordinary tmux eligibility for %s = %t, want %t", tc.preferred, got, tc.want)
			}
		})
	}
}

func TestUnmanagedTmuxDigestTargetRefusesRecordedOrUnprovedRuntime(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*core.ResumeSnapshot)
	}{
		{"non-tmux", func(s *core.ResumeSnapshot) { s.PriorBinding.Server.Host = "pty" }},
		{"unproved pane", func(s *core.ResumeSnapshot) { s.PriorBinding.PaneIncarnation = nil }},
		{"ended", func(s *core.ResumeSnapshot) { s.PriorBinding.Session.RuntimeState = "ended" }},
		{"recorded runtime", func(s *core.ResumeSnapshot) { s.PriorBinding.Session.Runtime = &core.ProcessIncarnation{PID: 10} }},
		{"plain program", func(s *core.ResumeSnapshot) { s.PriorBinding.Session.PlainProgram = new("cat") }},
		{"preferred driver", func(s *core.ResumeSnapshot) { s.PreferredDriver = new(core.DriverClaude) }},
		{"remembered session", func(s *core.ResumeSnapshot) { s.Selected = &core.ResumeSession{Driver: core.DriverClaude} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := &core.ResumeSnapshot{PriorBinding: &core.Binding{
				Server: core.ServerEvidence{Host: "tmux"}, PaneIncarnation: new("start"),
				Session: core.BindingSessionState{RuntimeState: "unknown"},
			}}
			if !unmanagedTmuxDigestTarget(snapshot) {
				t.Fatal("unmanaged tmux binding refused")
			}
			tc.edit(snapshot)
			if unmanagedTmuxDigestTarget(snapshot) {
				t.Fatal("unproved or managed binding took the ordinary route")
			}
		})
	}
}

func TestDigestAPIClaimsExactHeldRequestAndFlushRefusesOffline(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
	session := requestSession{root: root}
	if err := session.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	})
	worker := core.IdentityID("633631ab-fe10-45b3-832b-c76c9d0a97d6")
	sender := core.IdentityID("772ea84a-0238-4e82-935c-be14058d0729")
	lead := core.IdentityID("757d5538-4d65-4239-88b8-bd2ec5e1ee2b")
	now := uint64(time.Now().UnixMilli())
	if err := session.store.Write(t.Context(), func(tx ports.StoreTx) error {
		for _, identity := range []core.Identity{
			{ID: worker, Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved},
			{ID: sender, Name: "Sender", CanonicalName: "sender", Lifetime: core.LifetimeSaved},
			{ID: lead, Name: "Lead", CanonicalName: "lead", Lifetime: core.LifetimeSaved},
		} {
			if err := tx.Identities().Insert(identity, now); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.store.WritePolicy(t.Context(), core.DigestPolicyWrite{
		IdentityID: worker, OwnerID: lead, SetterID: lead, NowMs: now, UntilMs: now + 60_000,
	}); err != nil {
		t.Fatal(err)
	}
	in := core.PrepareRequest{
		RequestID: "req_09175482-a733-409c-b94e-05f93de8e1a8", AttemptID: "a_req_09175482-a733-409c-b94e-05f93de8e1a8",
		Kind: core.RequestKindRequest, Origin: core.RequestOriginAutomation,
		Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender}, Recipient: &worker,
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &worker}, Message: "exact prompt 🌙\nsecond line",
		ExpiresAtMs: now + 120_000, RetentionDays: 1,
		DeliveryPolicy: &core.RequestDeliveryPolicy{Kind: core.DigestKindReview, Mode: core.RequestDeliveryRequest, Automatic: true},
	}
	prepared, err := storage.NewRequestService(session.store, digestTestClock(now)).Enqueue(t.Context(), in)
	if err != nil || prepared.DigestUntilMs == nil {
		t.Fatalf("enqueue held request = %+v, %v", prepared, err)
	}
	call := func(t *testing.T, operation, input string) SessionResponse {
		t.Helper()
		body := fmt.Sprintf(`{"version":1,"operation":%q,"input":%s}`, operation, input)
		response, err := session.respond([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	if got := call(t, "digest.checklist.flush", fmt.Sprintf(`{"identityId":%q,"whenBusy":null}`, worker)); got.Status != 1 {
		t.Fatalf("null whenBusy admitted: %+v", got)
	}
	if _, err := session.store.MarkDue(t.Context(), core.DigestDueQuery{IdentityID: worker, NowMs: now}); err != nil {
		t.Fatal(err)
	}
	got := call(t, "digest.checklist.flush", fmt.Sprintf(`{"identityId":%q,"whenBusy":true}`, worker))
	if got.Status != 0 || !strings.Contains(string(got.Body), `"state":"not_idle"`) {
		t.Fatalf("offline flush = %s", got.Body)
	}
	inClaim := fmt.Sprintf(`{"identityId":%q,"opportunity":"turn_boundary"}`, worker)
	got = call(t, "digest.checklist.claim", inClaim)
	var claim struct {
		Claimed   bool
		Checklist struct{ ChecklistID, AttemptToken string }
		Text      string
		Page      struct {
			Items []struct{ RequestID core.RequestID }
			Total uint64
		}
	}
	if err := json.Unmarshal(got.Body, &claim); got.Status != 0 || err != nil || !claim.Claimed || claim.Page.Total != 1 ||
		len(claim.Page.Items) != 1 || claim.Page.Items[0].RequestID != in.RequestID ||
		!strings.Contains(claim.Text, in.Message) || !strings.Contains(claim.Text, "--receipt "+string(prepared.Receipt)) {
		t.Fatalf("claim exact page and receipt = %s (%v)", got.Body, err)
	}
	if again := call(t, "digest.checklist.claim", inClaim); string(again.Body) != `{"claimed":false}` || again.Status != 0 {
		t.Fatalf("active claim replay = %s", again.Body)
	}
	settle := fmt.Sprintf(`{"identityId":%q,"checklistId":%q,"attemptToken":%q,"outcome":"definitely_unsent"}`,
		worker, claim.Checklist.ChecklistID, claim.Checklist.AttemptToken)
	if done := call(t, "digest.checklist.settle", settle); done.Status != 0 || !strings.Contains(string(done.Body), `"changed":true`) {
		t.Fatalf("exact settlement = %s", done.Body)
	}
	t.Run("stalled idle paste retains sealed input and releases only later work", func(t *testing.T) {
		ctx := t.Context()
		claim := core.DigestClaim{IdentityID: worker, Opportunity: core.DigestOpportunityIdle, Kind: core.DigestProjectionFull,
			ChecklistID: "00000000-0000-4000-8000-000000000001", AttemptToken: "00000000-0000-4000-8000-000000000002", NowMs: now}
		// The next arrival is beyond the first offer's due watermark.
		later := in
		later.RequestID = "req_09175482-a733-409c-b94e-05f93de8e1a9"
		later.AttemptID = core.AttemptID("a_" + string(later.RequestID))
		later.Message = "independent arrival"
		later.ExpiresAtMs = now + 600000
		if got, err := storage.NewRequestService(session.store, digestTestClock(now)).Enqueue(ctx, later); err != nil || got.DigestUntilMs == nil {
			t.Fatalf("later arrival: %+v %v", got, err)
		}
		// Simulate the sender disappearing just after sealing its one item.
		reservation := core.BindingReservation{
			Target: core.Binding{ID: "22222222-2222-4222-8222-222222222222", IdentityID: worker, PaneID: "%1", PanePID: 789, PaneIncarnation: new("pane-start"),
				Server: core.ServerEvidence{Host: "tmux", ID: "33333333-3333-4333-8333-333333333333", Socket: filepath.Join(root.Dir, "fixture.sock"), PID: 456, StartTime: "server-start"}},
			Publisher: core.ProcessIncarnation{PID: 123, StartIdentity: "publisher-start"}, CreatedAtMs: now, ExpiresAtMs: now + 1000,
		}
		if err := session.store.Write(ctx, func(tx ports.StoreTx) error {
			if ok, err := tx.Bindings().Reserve(reservation, nil); err != nil || !ok {
				return fmt.Errorf("reserve: %t %v", ok, err)
			}
			if bound, err := tx.Bindings().Activate(reservation, nil, now); err != nil || bound == nil {
				return fmt.Errorf("activate: %v", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		sealed, err := session.store.Claim(ctx, claim)
		if err != nil || sealed == nil {
			t.Fatalf("initial idle claim: %+v %v", sealed, err)
		}
		if due, err := session.store.MarkDue(ctx, core.DigestDueQuery{IdentityID: worker, NowMs: now + 200}); err != nil || due.HeldCount != 1 || due.ThroughSequence <= sealed.ThroughSequence {
			t.Fatalf("due: %+v %v", due, err)
		}
		stats := func(at, held, due uint64) {
			t.Helper()
			rows, err := session.store.ReadStats(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{worker}, NowMs: at})
			if err != nil || len(rows) != 1 || rows[0].HeldCount != held || rows[0].DueCount != due {
				t.Fatalf("stats at %d: %+v %v", at, rows, err)
			}
		}
		flush := func(at uint64, state, reason string) {
			t.Helper()
			result, err := session.flushChecklist(ctx, flushInput{IdentityID: worker}, at, 0)
			if err != nil {
				t.Fatal(err)
			}
			doc := result.(map[string]any)
			if got, _ := doc["reason"].(string); got != reason || doc["state"] != state {
				t.Fatalf("flush at %d: %+v", at, doc)
			}
		}
		stats(now+119999, 2, 0)
		flush(now+119999, "nothing_due", "")
		stats(now+120000, 2, 0)
		flush(now+120000, "uncertain", "stale_idle_claim")
		stats(now+120001, 1, 1)
		timeline, err := session.store.ReadResponseTimeline(ctx, storage.ResponseTimelineQuery{IdentityID: worker, Limit: 10, NowMs: now + 120001})
		if err != nil || len(timeline.Entries) != 1 || timeline.Entries[0].Delivery != "uncertain" || timeline.Entries[0].RequestID == nil || *timeline.Entries[0].RequestID != in.RequestID {
			t.Fatalf("uncertain input missing from x: %+v %v", timeline, err)
		}
		if changed, err := session.store.Settle(ctx, core.DigestSettlement{IdentityID: worker, ChecklistID: sealed.ID, AttemptToken: sealed.AttemptToken, Outcome: core.DigestStateDefinitelyUnsent, NowMs: now + 120002}); changed || err == nil {
			t.Fatal("late sender released uncertain input")
		}
		deliveries := 0
		send := func(_ context.Context, body string) (ports.DeliveryOutcome, bool, error) {
			deliveries++
			if strings.Contains(body, string(in.RequestID)) || !strings.Contains(body, string(later.RequestID)) {
				t.Fatal("wrong sealed membership")
			}
			return ports.DeliveryDelivered, false, nil
		}
		input := digest.ClaimInput{IdentityID: worker, Opportunity: core.DigestOpportunityIdle, NowMs: now + 120003}
		if result, err := digest.DeliverChecklist(ctx, session.store, input, send); err != nil || result == nil || *result != ports.DeliveryDelivered {
			t.Fatalf("next offer: %v %v", result, err)
		}
		if result, err := digest.DeliverChecklist(ctx, session.store, input, send); err != nil || result != nil || deliveries != 1 {
			t.Fatal("replayed checklist")
		}
		stats(now+120004, 0, 0)
	})
	t.Run("quiet result waits for a companion", func(t *testing.T) {
		in.RequestID = "req_7824dc24-aa1b-4b92-a959-4f456f058bc7"
		in.AttemptID = core.AttemptID("a_" + string(in.RequestID))
		in.Recipient, in.Route.Recipient = &lead, &lead
		in.DeliveryPolicy = nil
		service := storage.NewRequestService(session.store, digestTestClock(now))
		queued, err := service.EnqueueWithNotifications(t.Context(), in, core.NotificationPolicy{DeadlineMs: now + 1000, TimeoutMs: 1000})
		if err != nil || queued.DigestUntilMs != nil {
			t.Fatalf("queue ordinary attempt = %+v, %v", queued, err)
		}
		const answer = "quiet answer"
		_, hint, err := service.SubmitQuietResponseWithHint(t.Context(), core.SubmitResponse{
			RequestID: in.RequestID, Receipt: queued.Receipt, Body: answer,
		}, nil)
		if err != nil || hint != nil {
			t.Fatalf("quiet final: %+v %v", hint, err)
		}
		if due, err := session.store.MarkDue(t.Context(), core.DigestDueQuery{IdentityID: sender, NowMs: now}); err != nil || due.HeldCount != 0 {
			t.Fatalf("quiet due item: %+v %v", due, err)
		}
		stats := call(t, "digest.stats.show", fmt.Sprintf(`{"identities":[%q]}`, sender))
		if stats.Status != 0 || !strings.Contains(string(stats.Body), `"heldCount":0,`) || !strings.Contains(string(stats.Body), `"dueCount":0,`) || !strings.Contains(string(stats.Body), `"nextEligibleAtMs":null`) {
			t.Errorf("quiet reply must not wait or get an idle opportunity: %s", stats.Body)
		}
		// A relative PATH entry makes readiness fail at executable lookup.
		// The quiet-only flush must return before either readiness path.
		t.Chdir(t.TempDir())
		t.Setenv("PATH", ".")
		t.Setenv("GODEBUG", "execerrdot=1")
		if err := os.WriteFile("tmux", []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
		checkFlush := func(beforePending bool) {
			t.Helper()
			cursor, usage, err := session.store.ReadChangeCursors(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, busy := range []bool{false, true} {
				got := call(t, "digest.checklist.flush", fmt.Sprintf(`{"identityId":%q,"whenBusy":%t}`, sender, busy))
				if got.Status != 0 || !strings.Contains(string(got.Body), `"state":"nothing_due"`) {
					t.Errorf("quiet flush (pending=%t, whenBusy=%t) = %s", beforePending, busy, got.Body)
				}
			}
			after, afterUsage, err := session.store.ReadChangeCursors(t.Context())
			pending, pendingErr := session.store.WakePending(t.Context(), sender)
			if err != nil || pendingErr != nil || pending != beforePending || after != cursor || afterUsage != usage {
				t.Fatalf("quiet flush moved cursor or removed pending wake: %d/%d -> %d/%d, pending %t, %v %v",
					cursor, usage, after, afterUsage, pending, err, pendingErr)
			}
		}
		checkFlush(false)
		// A pending orchestration wake bypasses the ordinary zero-due shortcut.
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.ExecContext(t.Context(), "INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES (?,1,?)", sender, now); err != nil {
			t.Fatal(err)
		}
		checkFlush(true)
		got := call(t, "digest.checklist.claim", fmt.Sprintf(`{"identityId":%q,"opportunity":"turn_boundary"}`, sender))
		if got.Status != 0 || !strings.Contains(string(got.Body), `"claimed":false`) ||
			strings.Contains(string(got.Body), string(in.RequestID)) || strings.Contains(string(got.Body), answer) {
			t.Fatalf("quiet turn-boundary claim = %s", got.Body)
		}
	})
	t.Run("overdue quiet answer waits for an offline member", func(t *testing.T) {
		in.RequestID = "req_7824dc24-aa1b-4b92-a959-4f456f058bc8"
		in.AttemptID = core.AttemptID("a_" + string(in.RequestID))
		in.Originator.IdentityID, in.Recipient, in.Route.Recipient = &lead, &sender, &sender
		in.ExpiresAtMs = now + 600_000
		in.DeliveryPolicy = &core.RequestDeliveryPolicy{Kind: core.DigestKindReview, Mode: core.RequestDeliveryRequest, Automatic: true, Priority: "low", LowMaxWaitMs: 60_000}
		service := storage.NewRequestService(session.store, digestTestClock(now))
		queued, err := service.EnqueueWithNotifications(t.Context(), in, core.NotificationPolicy{DeadlineMs: now + 1000, TimeoutMs: 1000})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := service.SubmitQuietResponseWithHint(t.Context(), core.SubmitResponse{RequestID: in.RequestID, Receipt: queued.Receipt, Body: "do this next"}, nil); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			at, due uint64
			state   string
		}{{now + 59_999, 0, "nothing_due"}, {now + 60_000, 1, "not_idle"}} {
			result, err := session.flushChecklist(t.Context(), flushInput{IdentityID: lead, WhenBusy: true}, tc.at, 0)
			if err != nil || result.(map[string]any)["state"] != tc.state {
				t.Fatalf("flush at %d: %+v %v", tc.at, result, err)
			}
			rows, err := session.store.ReadStats(t.Context(), core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{lead}, NowMs: tc.at})
			if err != nil || len(rows) != 1 || rows[0].HeldCount != 1 || rows[0].DueCount != tc.due {
				t.Fatalf("stats at %d: %+v %v", tc.at, rows, err)
			}
		}
	})
}
