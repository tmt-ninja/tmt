package cli

import (
	"bytes"
	"context"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

type exchangeReaderFake struct {
	ports.RequestService
	list func(core.XQuery) (core.XPage, error)
	show func(core.IdentityID, core.XDirection, core.RequestID) (core.XDetail, error)
}

func (f exchangeReaderFake) ListX(_ context.Context, query core.XQuery) (core.XPage, error) {
	return f.list(query)
}

func (f exchangeReaderFake) ShowX(_ context.Context, identity core.IdentityID, direction core.XDirection, request core.RequestID) (core.XDetail, error) {
	return f.show(identity, direction, request)
}

func TestExchangeListAndShowProtectContentBoundaries(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	store, me, other := requestIdentitiesFixture()
	const id = "req_exact"
	message := "☃\n\x00"
	response := ""
	receipt := core.Receipt("v2_fixture")
	bodyBytes, submitted, expires, after := uint64(0), uint64(10), uint64(20), uint64(12)
	item := core.XItem{
		RequestID: id, Recipient: &other.ID, Urgent: true, DigestKind: "review", Mode: "request",
		PreparedAtMs: 7, Delivery: core.AttemptSent, Revision: after, RetentionExpiresAtMs: 30,
		MessageState: core.DeliveryView{State: "answered", Reason: "answered_by_reply", ReasonText: "answered"},
		Final:        core.XFinal{Status: core.FinalRetained, BodyBytes: &bodyBytes, SubmittedAtMs: &submitted, ExpiresAtMs: &expires, Response: &response},
	}
	var showDirection core.XDirection
	service := exchangeReaderFake{
		list: func(q core.XQuery) (core.XPage, error) {
			if want := (core.XQuery{Identity: me.ID, Direction: core.XOutgoing, After: 3, Limit: 1}); q != want {
				t.Fatalf("list query = %+v, want %+v", q, want)
			}
			return core.XPage{Items: []core.XItem{item}, NextAfter: &after}, nil
		},
		show: func(identity core.IdentityID, direction core.XDirection, request core.RequestID) (core.XDetail, error) {
			if identity != me.ID || request != id || direction != showDirection {
				t.Fatalf("show input = %s %v %s", identity, direction, request)
			}
			return core.XDetail{Exchange: item, Prompt: &message, PromptExpiresAtMs: &expires, Receipt: &receipt}, nil
		},
	}
	identity := map[string]any{"id": string(me.ID), "name": "Worker", "canonicalName": "worker", "lifetime": "saved"}
	final := map[string]any{"status": "retained", "submittedAtMs": float64(10), "expiresAtMs": float64(20), "bodyBytes": float64(0)}
	row := map[string]any{
		"requestId": id, "recipientIdentityId": string(other.ID), "preparedAtMs": float64(7),
		"urgent": true, "digestKind": "review", "mode": "request", "delivery": "sent", "revision": float64(12),
		"acknowledged": false, "settled": false, "retentionExpiresAtMs": float64(30), "final": final,
		"messageState": map[string]any{
			"state": "answered", "reason": map[string]any{"code": "answered_by_reply", "text": "answered"},
			"latestMs": nil, "remainingMs": nil, "canSendNow": false,
		},
	}
	app := application{store: store, requests: service}
	assertResponse(t, app, []string{"x", "--identity", "worker", "--after", "3", "--limit", "1", "--json"}, 0, map[string]any{
		"identity": identity, "items": []any{row}, "nextAfter": float64(12),
	})

	detail := maps.Clone(row)
	detailFinal := maps.Clone(final)
	detailFinal["response"] = response
	detail["final"] = detailFinal
	detail["prompt"] = map[string]any{"status": "retained", "message": message, "messageBytes": float64(len(message)), "expiresAtMs": float64(20)}
	want := map[string]any{"identity": identity, "exchange": detail}
	args := []string{"x", "show", id, "--identity", "worker", "--json"}
	assertResponse(t, app, args, 0, want)

	showDirection = core.XIncoming
	detail["reply"] = map[string]any{
		"receipt": string(receipt),
		"command": flavor.Binary + " reply " + id + " --receipt " + string(receipt) + " --message <text>",
	}
	assertResponse(t, app, append(args, "--incoming"), 0, want)
	var stdout, stderr bytes.Buffer
	if status := app.run(t.Context(), []string{"x", "show", id, "--identity", "worker", "--incoming"}, &stdout, &stderr); status != 0 ||
		!strings.HasSuffix(stdout.String(), "hint: "+flavor.Binary+" reply "+id+" --receipt "+string(receipt)+" --message <text>\n") || stderr.Len() != 0 {
		t.Fatalf("human reply command: exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}
}

func TestExchangePromptDistinguishesExpiredFromUnavailable(t *testing.T) {
	expires := uint64(24)
	if got := exchangePromptJSON(core.XDetail{PromptExpiresAtMs: &expires}); got.Status != "expired" || got.ExpiresAtMs != &expires || got.Message != nil {
		t.Fatalf("expired prompt = %+v", got)
	}
	if got := exchangePromptJSON(core.XDetail{}); got.Status != "unavailable" || got.ExpiresAtMs != nil {
		t.Fatalf("unavailable prompt = %+v", got)
	}
}

// Native exchange_command/listen.rs uses find_identity_by_id for both participants.
func TestListenNamesExactRetiredParticipant(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	_, me, sender := requestIdentitiesFixture()
	replacement := *sender
	replacement.ID = "33333333-0000-4000-8000-000000000000"
	replacement.Lifetime = core.LifetimeSaved
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		repo := tx.Identities()
		for _, identity := range []*core.Identity{me, sender} {
			if err := repo.Insert(*identity, 1); err != nil {
				return err
			}
		}
		stored, err := repo.FindByID(sender.ID)
		if err != nil || stored == nil {
			t.Fatalf("sender fixture: %+v, %v", stored, err)
		}
		retired, err := repo.Retire(*stored, nil, false, 2)
		if err != nil || !retired {
			t.Fatalf("retire sender: %t, %v", retired, err)
		}
		return repo.Insert(replacement, 3)
	}); err != nil {
		t.Fatal(err)
	}

	missing := core.IdentityID("44444444-0000-4000-8000-000000000000")
	app := application{store: store, requests: exchangeReaderFake{list: func(core.XQuery) (core.XPage, error) {
		return core.XPage{Items: []core.XItem{
			{RequestID: "req_retired", Sender: &sender.ID, Recipient: &me.ID},
			{RequestID: "req_missing", Sender: &missing, Recipient: &me.ID},
		}}, nil
	}}}
	report, ok := app.listenXPage(t.Context(), me, core.XQuery{Identity: me.ID, Direction: core.XIncoming}).(listenReport)
	if !ok || len(report.Items) != 2 {
		t.Fatalf("listen report = %+v", report)
	}
	if got, want := report.Items[0].Sender, (listenParty{sender.ID, sender.Name, sender.CanonicalName, sender.Lifetime}); got == nil || *got != want {
		t.Fatalf("retired sender = %+v, want %+v", got, want)
	}
	if got := report.Items[1].Sender; got == nil || *got != (listenParty{IdentityID: missing}) {
		t.Fatalf("missing sender = %+v, want UUID only", got)
	}
}

func TestListenTimingMatchesNativeTrailingEdgeAndDeadline(t *testing.T) {
	type event struct {
		at       time.Duration
		revision uint64
		finish   bool
	}
	for _, tc := range []struct {
		name   string
		timing listenTiming
		steps  []event
	}{
		{name: "new revisions extend quiet time", timing: listenTiming{timeout: time.Minute, debounce: 10 * time.Second}, steps: []event{{0, 1, false}, {5 * time.Second, 1, false}, {5 * time.Second, 2, false},
			{12 * time.Second, 3, false}, {21 * time.Second, 3, false}, {22 * time.Second, 3, true}}},
		{name: "older revisions do not extend quiet time", timing: listenTiming{timeout: time.Minute, debounce: 10 * time.Second}, steps: []event{{0, 3, false}, {5 * time.Second, 2, false}, {10 * time.Second, 2, true}}},
		{name: "hard deadline wins", timing: listenTiming{timeout: 5 * time.Second, debounce: 10 * time.Second}, steps: []event{{0, 1, false}, {5 * time.Second, 2, true}}},
		{name: "no attention waits for the deadline", timing: listenTiming{timeout: 15 * time.Second, debounce: 10 * time.Second}, steps: []event{{10 * time.Second, 0, false}, {15 * time.Second, 0, true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, step := range tc.steps {
				delay, finished := tc.timing.step(step.at, step.revision)
				if finished != step.finish || !finished && delay != 250*time.Millisecond {
					t.Fatalf("at %s revision %d: wait %s finished=%v, want finished=%v", step.at, step.revision, delay, finished, step.finish)
				}
			}
		})
	}
}
