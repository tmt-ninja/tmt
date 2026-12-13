package ops

import (
	"path/filepath"
	"testing"
)

// digest_owner.rs assign and settle: a new owner retires the former
// owner's open cards, a stale revision changes nothing, and a card
// settles once.
func TestDigestOwnerAssignAndSettle(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ops")
	first, err := assignDigestOwner(root, 0, &DigestOwner{ID: "a", Name: "worker"}, "person", 10)
	if err != nil || first.Owner == nil || first.Owner.SetBy != "person" || first.Owner.SetAtMS != 10 {
		t.Fatalf("assign: %+v %v", first, err)
	}
	if _, err := updateDigestOwner(root, func(document *DigestOwnerDocument) *SquadError {
		document.Suggestions = append(document.Suggestions, DigestSuggestion{ID: "card", By: "a", State: "open", Mutation: Obj()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := assignDigestOwner(root, first.Revision, nil, "person", 20); err == nil || err.Code != "SQUAD_DIGEST_OWNER_CONFLICT" {
		t.Fatalf("a stale revision: %v", err)
	}
	if _, err := settleDigestSuggestion(root, "card", "dismissed", "person", nil, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := settleDigestSuggestion(root, "card", "dismissed", "person", nil, 40); err == nil || err.Code != "SQUAD_DIGEST_SUGGESTION_SETTLED" {
		t.Fatalf("settles once: %v", err)
	}
	if _, err := updateDigestOwner(root, func(document *DigestOwnerDocument) *SquadError {
		document.Suggestions = append(document.Suggestions, DigestSuggestion{ID: "next", By: "a", State: "open", Mutation: Obj()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	current, _ := readDigestOwnerAt(root)
	after, err := assignDigestOwner(root, current.Revision, &DigestOwner{ID: "b", Name: "other"}, "person", 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, card := range after.Suggestions {
		if card.ID == "next" && card.State != "superseded" {
			t.Fatalf("the former owner's open card retires: %q", card.State)
		}
	}
}
