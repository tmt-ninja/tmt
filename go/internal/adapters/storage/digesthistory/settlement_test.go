package digesthistory

import "testing"

func TestSettlementStoreAdvancesTheCursorWithoutCountingAnEventTwice(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Baseline(ctx, testMember, 60_000, 10, 2); err != nil {
		t.Fatal(err)
	}
	settled, sealed, contextTokens := uint64(60_050), uint64(2), uint64(215)
	event := Settlement{
		ChecklistID: "20000000-0000-4000-8000-000000000001", SettlementSequence: 11,
		ClaimedAtMs: 60_025, SettledAtMs: &settled, Outcome: "delivered",
		SealedCount: &sealed, RetainedCount: 2, MembershipComplete: true,
		Items: []SettlementInput{{Sequence: 1, CreatedAtMs: 59_000}, {
			Sequence: 2, CreatedAtMs: 60_000, ContextTokensAtArrival: &contextTokens,
		}},
	}
	for range 2 {
		if err := store.Record(ctx, testMember, event, 60_100); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Checkpoint(ctx, testMember, 60_100, 11, 3); err != nil {
		t.Fatal(err)
	}
	var tokens, avoided, pending uint64
	if err := store.db.QueryRowContext(ctx, "SELECT tokens,avoided,pending FROM members WHERE id=?", testMember).
		Scan(&tokens, &avoided, &pending); err != nil || tokens != contextTokens || avoided != 1 || pending != 0 {
		t.Fatalf("tokens=%d avoided=%d pending=%d, %v", tokens, avoided, pending, err)
	}
	if err := store.Checkpoint(ctx, testMember, 60_200, 12, 4); err != nil {
		t.Fatal(err)
	}
	var gap string
	if err := store.db.QueryRowContext(ctx, "SELECT reason FROM gaps WHERE identity_id=?", testMember).Scan(&gap); err != nil || gap != "missing_deliveries" {
		t.Fatalf("a missing delivery was hidden: %q, %v", gap, err)
	}
}
