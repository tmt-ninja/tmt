package colabschema

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
)

// expand replaces `{"fill": text, "count": n}` by the text repeated n times.
func expand(value any) any {
	switch v := value.(type) {
	case map[string]any:
		if text, ok := v["fill"].(string); ok && len(v) == 2 {
			if count, ok := v["count"].(json.Number); ok {
				n, _ := count.Int64()
				return strings.Repeat(text, int(n))
			}
		}
		out := make(map[string]any, len(v))
		for key, member := range v {
			out[key] = expand(member)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = expand(item)
		}
		return out
	}
	return value
}

func TestEditRequestsMatchTheSharedVectors(t *testing.T) {
	var corpus struct {
		Cases []struct {
			Name, Root, Key string
			Record          any
			Valid           bool
		}
	}
	readVector(t, "edit-request-v1.json", &corpus)
	if len(corpus.Cases) == 0 {
		t.Fatal("missing edit-request vectors")
	}
	for _, row := range corpus.Cases {
		got := ValidateOwnRecord(row.Root, row.Key, expand(row.Record)) == nil
		if got != row.Valid {
			t.Errorf("%q: valid = %t; want %t", row.Name, got, row.Valid)
		}
	}
	// A record of another kind is not this validator's to judge.
	other := map[string]any{"kind": "ask-note", "anything": []any{json.Number("1")}}
	if ValidateOwnRecord("intents", "k", other) != nil {
		t.Error("judged a record of another kind")
	}
}

func TestDiscussionRecordsMatchTheSharedVectors(t *testing.T) {
	var corpus struct {
		Thread, Comment  map[string]any
		BlockAnchorCases []struct {
			Name   string
			Anchor any
			Valid  bool
		}
		FromPageCases []struct {
			Name     string
			FromPage any
			Valid    bool
		}
		SequenceCases struct{ Valid, Invalid, InvalidTypes []any }
	}
	readVector(t, "discussion-v1.json", &corpus)
	threadKey := corpus.Thread["threadId"].(string) + ":1"
	for _, row := range corpus.BlockAnchorCases {
		thread := maps.Clone(corpus.Thread)
		thread["anchor"] = row.Anchor
		if got := ValidateOwnRecord("threads", threadKey, thread) == nil; got != row.Valid {
			t.Errorf("anchor %q: valid = %t; want %t", row.Name, got, row.Valid)
		}
	}
	commentKey := corpus.Comment["messageId"].(string) + ":1"
	if err := ValidateOwnRecord("messages", commentKey, corpus.Comment); err != nil {
		t.Fatalf("the shared comment is refused: %v", err)
	}
	for _, row := range corpus.FromPageCases {
		comment := maps.Clone(corpus.Comment)
		comment["fromPage"] = row.FromPage
		if got := ValidateOwnRecord("messages", commentKey, comment) == nil; got != row.Valid {
			t.Errorf("fromPage %q: valid = %t; want %t", row.Name, got, row.Valid)
		}
	}
	check := func(sequence any, want bool) {
		comment := maps.Clone(corpus.Comment)
		comment["sequence"] = sequence
		if got := ValidateOwnRecord("messages", commentKey, comment) == nil; got != want {
			t.Errorf("sequence %v: valid = %t; want %t", sequence, got, want)
		}
	}
	for _, sequence := range corpus.SequenceCases.Valid {
		check(sequence, true)
	}
	for _, sequence := range append(corpus.SequenceCases.Invalid, corpus.SequenceCases.InvalidTypes...) {
		check(sequence, false)
	}
	comment := maps.Clone(corpus.Comment)
	comment["questionId"] = "00000000-0000-0000-0000-000000000001"
	if ValidateOwnRecord("messages", commentKey, comment) != nil {
		t.Error("a markup question ID is refused")
	}
	for _, id := range []any{nil, "", "not-a-question", "ABCDEF00-0000-0000-0000-000000000001"} {
		comment["questionId"] = id
		if ValidateOwnRecord("messages", commentKey, comment) == nil {
			t.Errorf("question ID %v admitted", id)
		}
	}
}

func TestEditLockMatchesTheSharedVector(t *testing.T) {
	var corpus struct {
		Record        map[string]any
		Whole, Blocks any
		BlocksRefused []any
		BlocksPerLock int
	}
	readVector(t, "edit-lock-v1.json", &corpus)
	key := corpus.Record["holder"].(map[string]any)["id"].(string) + ":edit-lock"
	if ValidateOwnRecord("messages", key, corpus.Record) != nil {
		t.Fatal("the shared lock is refused")
	}
	whole := maps.Clone(corpus.Record)
	whole["target"] = corpus.Whole
	next := maps.Clone(whole)
	next["revision"] = "2"
	if !EditLockAdvances(corpus.Record, next, "messages", key) || EditLockAdvances(next, whole, "messages", key) {
		t.Error("lock revisions do not order")
	}
	if ValidateOwnRecord("threads", key, corpus.Record) == nil {
		t.Error("a lock outside messages is admitted")
	}
	admits := func(target any) bool {
		lock := maps.Clone(corpus.Record)
		lock["target"] = target
		return ValidateOwnRecord("messages", key, lock) == nil
	}
	if !admits(corpus.Blocks) {
		t.Error("a lock on blocks is refused")
	}
	if len(corpus.BlocksRefused) == 0 {
		t.Fatal("the vector refuses no block target")
	}
	for _, target := range corpus.BlocksRefused {
		if admits(target) {
			t.Errorf("block target %v is admitted", target)
		}
	}
	ids := []any{}
	for n := range corpus.BlocksPerLock + 1 {
		ids = append(ids, fmt.Sprintf("60000000-0000-4000-8000-%012d", n))
	}
	if !admits(map[string]any{"blocks": ids[:corpus.BlocksPerLock]}) || admits(map[string]any{"blocks": ids}) {
		t.Error("the number of blocks in one lock is not bounded at", corpus.BlocksPerLock)
	}
}
