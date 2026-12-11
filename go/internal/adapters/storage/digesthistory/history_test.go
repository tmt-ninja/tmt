package digesthistory

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const testMember = "10000000-0000-4000-8000-000000000001"

func TestHistoryDecisionsRespectReadOnlyWindowAndPreserveBytes(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	absent, err := Open(ctx, root, false)
	if err != nil || absent != nil {
		t.Fatalf("missing history = %v, %v", absent, err)
	}
	if _, err := os.Stat(filepath.Join(root, "digest")); !os.IsNotExist(err) {
		t.Fatalf("read-only history created a directory: %v", err)
	}
	writer, err := Open(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	age := uint64(10)
	decision := Decision{AtMs: 11, Identity: testMember, FlushCount: 10, Rule: "auto_hold",
		HeldCount: 1, OldestHeldAgeMs: &age}
	if !errors.Is(writer.RecordDecision(ctx, decision), ErrInvalid) {
		t.Fatal("an offered decision without an outcome was admitted")
	}
	outcome := "not_idle"
	decision.Outcome = &outcome
	if err := writer.RecordDecision(ctx, decision); err != nil {
		t.Fatal(err)
	}
	decision.AtMs = 12
	if err := writer.RecordDecision(ctx, decision); err != nil {
		t.Fatal(err)
	}
	if latest, err := writer.LastDecision(ctx, testMember); err != nil || latest == nil || latest.AtMs != 12 {
		t.Fatalf("last decision = %+v, %v", latest, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "digest", "history", "history.sqlite")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := Open(ctx, root, false)
	if err != nil || reader == nil {
		t.Fatalf("read-only open = %v, %v", reader, err)
	}
	defer reader.Close()
	rows, err := reader.Decisions(ctx, 11, 12)
	if err != nil || len(rows) != 1 || rows[0].AtMs != 12 {
		t.Fatalf("decisions = %+v, %v", rows, err)
	}
	if err := reader.RecordDecision(ctx, decision); !errors.Is(err, ErrInvalid) {
		t.Fatalf("read-only writer = %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("readonly decision query changed database bytes: %v", err)
	}
}

func TestHistoryWriterPrunesDecisionsBeyondRetention(t *testing.T) {
	store, err := Open(t.Context(), t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	at := uint64(retention) + 5
	age, outcome := uint64(1), "unavailable"
	d := Decision{AtMs: 4, Identity: testMember, FlushCount: 10, Rule: "auto_hold", HeldCount: 1, OldestHeldAgeMs: &age, Outcome: &outcome}
	if err := store.RecordDecision(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	d.AtMs = 5
	if err := store.RecordDecision(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if err := store.Maintain(t.Context(), at); err != nil {
		t.Fatal(err)
	}
	rows, err := store.Decisions(t.Context(), 0, at)
	if err != nil || len(rows) != 1 || rows[0].AtMs != 5 {
		t.Fatalf("retention results: %+v, %v", rows, err)
	}
}
