package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// The number printed at session start is what the inbox lists. A seat that has
// worked for months keeps thousands of answered requests that nobody
// acknowledged; they are done, so neither the count nor the list names them.
func TestSessionStartCountIsWhatTheInboxLists(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	clock := &requestClock{ms: 10_000}
	service := NewRequestService(store, clock)
	const answered = 5000
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?1)
		INSERT INTO request_attempts(attempt_id,request_id,route_kind,wait_active,status,inject_preamble,cadence_reserved,
			prepared_at_ms,expires_at_ms,retention_expires_at_ms,originator_kind,originator_identity_id,recipient_identity_id,
			recipient_attention_revision,response_submitted_at_ms,message_text)
		SELECT 'old-attempt-'||i,'old-request-'||i,'inbox',0,'queued',0,0,100,900000,900000,'verified',?2,?3,i,200,'old' FROM n`,
		answered, bindingOtherID, bindingOwnerID)
	exec(`INSERT INTO request_recipient_attention_identities(identity_id,latest_revision,acknowledged_through) VALUES(?,?,0)`,
		bindingOwnerID, answered)
	send := func(n int, kind core.RequestKind) core.RequestID {
		t.Helper()
		in := holdRequest()
		in.RequestID = core.RequestID(fmt.Sprintf("req_020b1600-4d94-4f36-91e0-%012d", n))
		in.AttemptID, in.Kind, in.Wait, in.ExpiresAtMs = core.AttemptID(fmt.Sprint("a", n)), kind, false, 900_000
		clock.ms++
		if _, err := service.Enqueue(ctx, in); err != nil {
			t.Fatal(err)
		}
		return in.RequestID
	}
	counted := func() uint64 {
		t.Helper()
		var out core.CallerContextSnapshot
		if err := store.transact(ctx, true, func(r records) error {
			if err := callerContextCounts(r, bindingOwnerID, uint64(clock.ms), &out); err != nil {
				return err
			}
			return contextOpen(r, bindingOwnerID, uint64(clock.ms), &out)
		}); err != nil {
			t.Fatal(err)
		}
		return out.Incoming + out.Open
	}
	check := func(when string, requests, announcements []core.RequestID) core.InboxPage {
		t.Helper()
		page, err := service.Inbox(ctx, core.InboxQuery{Recipient: bindingOwnerID})
		if err != nil {
			t.Fatal(err)
		}
		ids := func(items []core.InboxItem) (out []core.RequestID) {
			for _, item := range items {
				out = append(out, item.RequestID)
			}
			return out
		}
		if !slices.Equal(ids(page.Items), requests) || !slices.Equal(ids(page.Announcements), announcements) || page.More || page.MoreAnnouncements {
			t.Fatalf("%s: requests %v, announcements %v, want %v and %v", when, ids(page.Items), ids(page.Announcements), requests, announcements)
		}
		if got := counted(); got != uint64(len(requests)+len(announcements)) {
			t.Fatalf("%s: counted %d, the inbox lists %d", when, got, len(requests)+len(announcements))
		}
		return page
	}

	check("only answered requests", nil, nil)
	request, first, second := send(1, core.RequestKindRequest), send(2, core.RequestKindAnnouncement), send(3, core.RequestKindAnnouncement)
	before := roomFixtureCursor(t, store)
	page := check("one request and two announcements", []core.RequestID{request}, []core.RequestID{first, second})
	if roomFixtureCursor(t, store) != before {
		t.Fatal("listing changed durable state")
	}
	news := page.Announcements[0]
	if news.Preview == nil || news.Revision == 0 || news.Originator.IdentityID == nil || *news.Originator.IdentityID != bindingOtherID {
		t.Fatalf("announcement = %+v", news)
	}
	if none, err := service.Inbox(ctx, core.InboxQuery{Recipient: bindingOwnerID, Originator: new(core.IdentityID(bindingOwnerID))}); err != nil ||
		len(none.Items)+len(none.Announcements) != 0 {
		t.Fatalf("another sender = %+v, %v", none, err)
	}
	if one, err := service.Inbox(ctx, core.InboxQuery{Recipient: bindingOwnerID, Limit: 1}); err != nil ||
		len(one.Announcements) != 1 || !one.MoreAnnouncements || one.More {
		t.Fatalf("limited = %+v, %v", one, err)
	}
	if _, err := service.AckX(ctx, bindingOwnerID, core.XIncoming, first, news.Revision); err != nil {
		t.Fatal(err)
	}
	check("after one acknowledgment", []core.RequestID{request}, []core.RequestID{second})
	if _, err := service.Answer(ctx, core.AnswerRequest{Recipient: bindingOwnerID, RequestID: &request, Body: "done"}); err != nil {
		t.Fatal(err)
	}
	check("after the answer", nil, []core.RequestID{second})
	clock.ms = 900_000 + 7*24*3_600_000*10
	check("after retention", nil, nil)

	requireAnnouncementPlan(ctx, t, store)
}

// The index bounds the read by one identity's items above its bulk acknowledgment.
func requireAnnouncementPlan(ctx context.Context, t *testing.T, store *Storage) {
	t.Helper()
	rows, err := store.db.QueryContext(ctx, "EXPLAIN QUERY PLAN SELECT COUNT(*) FROM "+unreadAnnouncements, bindingOwnerID, 10_000)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail + "\n")
	}
	if err := rows.Err(); err != nil || !strings.Contains(plan.String(),
		"request_attempts_recipient_attention (recipient_identity_id=? AND status=? AND recipient_attention_revision>?)") {
		t.Fatalf("plan %q, %v", plan.String(), err)
	}
}
