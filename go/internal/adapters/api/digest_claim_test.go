package api

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	t.Run("quiet result waits for a turn boundary", func(t *testing.T) {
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
		if due, err := session.store.MarkDue(t.Context(), core.DigestDueQuery{IdentityID: sender, NowMs: now}); err != nil || due.HeldCount != 1 {
			t.Fatalf("quiet due item: %+v %v", due, err)
		}
		// A relative PATH entry makes readiness fail at executable lookup.
		// The quiet-only flush must return before either readiness path.
		t.Chdir(t.TempDir())
		t.Setenv("PATH", ".")
		t.Setenv("GODEBUG", "execerrdot=1")
		if err := os.WriteFile("tmux", []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
		cursor, usage, err := session.store.ReadChangeCursors(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		beforePending, err := session.store.WakePending(t.Context(), sender)
		if err != nil {
			t.Fatal(err)
		}
		for _, busy := range []bool{false, true} {
			got := call(t, "digest.checklist.flush", fmt.Sprintf(`{"identityId":%q,"whenBusy":%t}`, sender, busy))
			if got.Status != 0 || !strings.Contains(string(got.Body), `"state":"not_idle"`) {
				t.Fatalf("quiet flush (whenBusy=%t) = %s", busy, got.Body)
			}
		}
		after, afterUsage, err := session.store.ReadChangeCursors(t.Context())
		pending, pendingErr := session.store.WakePending(t.Context(), sender)
		if err != nil || pendingErr != nil || pending != beforePending || after != cursor || afterUsage != usage {
			t.Fatalf("quiet flush moved cursor or removed pending wake: %d/%d -> %d/%d, pending %t, %v %v",
				cursor, usage, after, afterUsage, pending, err, pendingErr)
		}
		got := call(t, "digest.checklist.claim", fmt.Sprintf(`{"identityId":%q,"opportunity":"turn_boundary"}`, sender))
		if got.Status != 0 || !strings.Contains(string(got.Body), `"claimed":true`) ||
			!strings.Contains(string(got.Body), string(in.RequestID)) || !strings.Contains(string(got.Body), answer) {
			t.Fatalf("quiet turn-boundary claim = %s", got.Body)
		}
	})

}
