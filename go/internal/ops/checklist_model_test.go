package ops

import (
	"strings"
	"testing"
)

// Ports of checklist/model/tests.rs.

const (
	clUser      = "11111111-1111-4111-8111-111111111111"
	clLead      = "22222222-2222-4222-8222-222222222222"
	clWorker    = "33333333-3333-4333-8333-333333333333"
	clRoom      = "44444444-4444-4444-8444-444444444444"
	clChecklist = "55555555-5555-4555-8555-555555555555"
	clItem      = "66666666-6666-4666-8666-666666666666"
	clOther     = "77777777-7777-4777-8777-777777777777"
)

func strp(s string) *string { return &s }

func clCreate(item string, absent bool, revision uint64, assignee *string) *ChecklistRequest {
	action := ChecklistAction{Kind: ActionCreate, ItemID: ChecklistID(item), InventoryAbsent: absent, InventoryRevision: revision,
		Content: ItemContent{"Authored title", strp("literal body\n\t$() !"), strp("https://example.org/ref")}}
	if assignee != nil {
		id := ChecklistID(*assignee)
		action.Assignee = &id
	}
	return &ChecklistRequest{clRoom, clChecklist, action}
}

func clMutate(item string, revision uint64, mutation ChecklistMutation) *ChecklistRequest {
	return &ChecklistRequest{clRoom, clChecklist, ChecklistAction{Kind: ActionItem, ItemID: ChecklistID(item), Revision: revision, Mutation: mutation}}
}

func decodeText(t *testing.T, text string) any {
	t.Helper()
	value, err := Decode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

const (
	literalV1        = `{"version":1,"roomId":"` + clRoom + `","checklistId":"` + clChecklist + `","inventoryRevision":1,"items":[{"id":"` + clItem + `","revision":1,"title":"literal","body":null,"reference":null,"assignee":null,"completion":"open","archived":false}],"deleted":[]}`
	literalV2Unknown = `{"version":2,"roomId":"` + clRoom + `","checklistId":"` + clChecklist + `","inventoryRevision":1,"items":[{"id":"` + clItem + `","revision":1,"title":"literal","body":null,"reference":null,"assignee":null,"completion":"open","archived":false,"addedBy":null,"addedAtMs":null,"lastChangedBy":null,"lastChangedAtMs":null}],"deleted":[]}`
	literalV2        = `{"version":2,"roomId":"` + clRoom + `","checklistId":"` + clChecklist + `","inventoryRevision":1,"items":[{"id":"` + clItem + `","revision":1,"title":"literal","body":null,"reference":null,"assignee":null,"completion":"open","archived":false,"addedBy":"` + clWorker + `","addedAtMs":500,"lastChangedBy":"` + clLead + `","lastChangedAtMs":900}],"deleted":[]}`
)

func TestChecklistFieldBoundsAndUUIDAliasesAreExplicit(t *testing.T) {
	if id, err := ParseChecklistID("AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"); err != nil || id != "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" {
		t.Fatal(id, err)
	}
	for _, bad := range []string{"../room", "", "44444444444444448444444444444444", "44444444-4444-4444-8444-44444444444z"} {
		if _, err := ParseChecklistID(bad); err == nil || err.Code != ChecklistInputInvalid {
			t.Fatal(bad, err)
		}
	}
	if _, err := newItemContent(strings.Repeat("x", 1024), strp(strings.Repeat("x", 65536)), strp("https://example.org/"+strings.Repeat("x", 4076))); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{" ", "line\n", "\x00", strings.Repeat("x", 1025)} {
		if _, err := newItemContent(title, nil, nil); err == nil || err.Code != ChecklistInputInvalid {
			t.Fatalf("%q", title)
		}
	}
	if _, err := newItemContent("title", strp(strings.Repeat("x", 65537)), nil); err == nil {
		t.Fatal("long body")
	}
	if _, err := newItemContent("title", strp("\x00"), nil); err == nil {
		t.Fatal("control body")
	}
	if c, _ := newItemContent("title", strp(""), nil); c.Body != nil {
		t.Fatal("empty body kept")
	}
	for _, link := range []string{"file:///private", "javascript:alert(1)", "https://", "https://host/white space"} {
		if _, err := newItemContent("title", nil, &link); err == nil {
			t.Fatal(link)
		}
	}
}

func clStamp() ChecklistStamp { return ChecklistStamp{clLead, 1000} }
func clLater() ChecklistStamp { return ChecklistStamp{clWorker, 2000} }

func mustDecodeChecklist(t *testing.T, text string) *ChecklistDocument {
	t.Helper()
	document, err := decodeChecklist(decodeText(t, text))
	if err != nil {
		t.Fatal(err)
	}
	return document
}

func TestChecklistLiteralSchemaFailsClosedAndTombstonesHaveOnlyIdentity(t *testing.T) {
	document := mustDecodeChecklist(t, literalV1)
	if document.Items[0].Content.Title != "literal" {
		t.Fatal(document)
	}
	// Storing it again writes the current version, every stamp still unknown.
	if got := Encode(document.encode()); got != literalV2Unknown {
		t.Fatal(got)
	}
	if again := mustDecodeChecklist(t, literalV2Unknown); !again.equal(document) {
		t.Fatal("round trip")
	}
	for _, edit := range []func(*Object){
		func(o *Object) { o.Set("version", Num(3)) },
		func(o *Object) { o.Set("inventoryRevision", Num(0)) },
		func(o *Object) { o.Set("unexpected", true) },
		func(o *Object) { firstItem(o).Set("completion", "done") },
		func(o *Object) { firstItem(o).Set("body", "") },
		func(o *Object) { firstItem(o).Remove("archived") },
	} {
		value := decodeText(t, literalV1).(*Object)
		edit(value)
		if _, err := decodeChecklist(value); err == nil || err.Code != ChecklistStorageError {
			t.Fatal(Encode(value), err)
		}
	}
	mutation := ChecklistMutation{Kind: MutationDelete, InventoryRevision: 1}
	mutation.Confirm.ItemID, mutation.Confirm.ItemRevision = clItem, 1
	if _, err := applyChecklist(&document, clMutate(clItem, 1, mutation), nil, clStamp()); err != nil {
		t.Fatal(err)
	}
	stored := document.encode()
	if got := Encode(stored.Get("items")); got != "[]" {
		t.Fatal(got)
	}
	if got := Encode(stored.Get("deleted")); got != `[{"roomId":"`+clRoom+`","checklistId":"`+clChecklist+`","itemId":"`+clItem+`","deletionRevision":2}]` {
		t.Fatal(got)
	}
}

func TestChecklistNoopsStillCheckRevisionsAndOverflowNeverWraps(t *testing.T) {
	document := mustDecodeChecklist(t, literalV1)
	result, err := applyChecklist(&document, clMutate(clItem, 1, ChecklistMutation{Kind: MutationReopen}), nil, clStamp())
	if err != nil || result.changed || document.InventoryRevision != 1 {
		t.Fatal(result, err)
	}
	if _, err := applyChecklist(&document, clMutate(clItem, 2, ChecklistMutation{Kind: MutationReopen}), nil, clStamp()); err == nil || err.Code != ChecklistConflict {
		t.Fatal(err)
	}
	max := ^uint64(0)
	document.Items[0].Revision = max
	if _, err := applyChecklist(&document, clMutate(clItem, max, ChecklistMutation{Kind: MutationComplete}), nil, clStamp()); err == nil || err.Code != ChecklistStorageError {
		t.Fatal(err)
	}
	document.InventoryRevision = max
	if _, err := applyChecklist(&document, clCreate(clOther, false, max, nil), nil, clStamp()); err == nil || err.Code != ChecklistStorageError {
		t.Fatal(err)
	}
}

func TestChecklistAVersion2DocumentKeepsWhoAddedAndLastChangedEachItem(t *testing.T) {
	document := mustDecodeChecklist(t, literalV2)
	if *document.Items[0].Added != (ChecklistStamp{clWorker, 500}) || *document.Items[0].LastChanged != (ChecklistStamp{clLead, 900}) {
		t.Fatal(document.Items[0])
	}
	if got := Encode(document.encode()); got != literalV2 {
		t.Fatal(got)
	}
	item := func(o *Object) *Object { return firstItem(o) }
	for label, edit := range map[string]func(*Object){
		"a missing key":                 func(o *Object) { item(o).Remove("addedAtMs") },
		"an author without a time":      func(o *Object) { item(o).Set("addedAtMs", nil) },
		"a time without an author":      func(o *Object) { item(o).Set("lastChangedBy", nil) },
		"a non-canonical author":        func(o *Object) { item(o).Set("addedBy", "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA") },
		"a time JavaScript cannot hold": func(o *Object) { item(o).Set("addedAtMs", Num(uint64(1)<<53)) },
		"a time that is not a number":   func(o *Object) { item(o).Set("lastChangedAtMs", "900") },
	} {
		value := decodeText(t, literalV2).(*Object)
		edit(value)
		if _, err := decodeChecklist(value); err == nil || err.Code != ChecklistStorageError {
			t.Fatal(label, err)
		}
	}
	// Version 1 has no such keys, so a version 1 document carrying them is not one.
	value := decodeText(t, literalV1).(*Object)
	item(value).Set("addedBy", clWorker)
	item(value).Set("addedAtMs", Num(500))
	item(value).Set("lastChangedBy", clWorker)
	item(value).Set("lastChangedAtMs", Num(500))
	if _, err := decodeChecklist(value); err == nil || err.Code != ChecklistStorageError {
		t.Fatal(err)
	}
}

func TestChecklistAVersion1ItemGetsItsChangeStampedAndNeverAGuessedAuthor(t *testing.T) {
	document := mustDecodeChecklist(t, literalV1)
	if result, err := applyChecklist(&document, clMutate(clItem, 1, ChecklistMutation{Kind: MutationReopen}), nil, clLater()); err != nil || result.changed || document.Items[0].LastChanged != nil {
		t.Fatal(result, err)
	}
	if _, err := applyChecklist(&document, clMutate(clItem, 1, ChecklistMutation{Kind: MutationComplete}), nil, clLater()); err != nil {
		t.Fatal(err)
	}
	if document.Items[0].Added != nil || *document.Items[0].LastChanged != clLater() {
		t.Fatal(document.Items[0])
	}
	stored := document.encode()
	if Encode(stored.Get("version")) != "2" || Path(firstItem(stored), "addedBy") != nil ||
		Path(firstItem(stored), "lastChangedBy") != clWorker || Encode(Path(firstItem(stored), "lastChangedAtMs")) != "2000" {
		t.Fatal(Encode(stored))
	}
}

func TestChecklistEveryChangeStampsTheItemAndOnlyAChangeDoes(t *testing.T) {
	var document *ChecklistDocument
	if _, err := applyChecklist(&document, clCreate(clItem, true, 0, nil), nil, clStamp()); err != nil {
		t.Fatal(err)
	}
	if _, err := applyChecklist(&document, clCreate(clOther, false, 1, nil), nil, clStamp()); err != nil {
		t.Fatal(err)
	}
	created := clStamp()
	for _, item := range document.Items {
		if *item.Added != created || *item.LastChanged != created {
			t.Fatal(item)
		}
	}
	worker := &ChecklistAssignee{clWorker, "worker"}
	revision := uint64(1)
	for _, step := range []struct {
		label    string
		mutation ChecklistMutation
		assignee *ChecklistAssignee
	}{
		{"edit", ChecklistMutation{Kind: MutationEdit, Edit: ChecklistEdit{Title: strp("Renamed")}}, nil},
		{"assign", ChecklistMutation{Kind: MutationAssign, Assignee: clWorker}, worker},
		{"unassign", ChecklistMutation{Kind: MutationUnassign}, nil},
		{"complete", ChecklistMutation{Kind: MutationComplete}, nil},
		{"reopen", ChecklistMutation{Kind: MutationReopen}, nil},
		{"archive", ChecklistMutation{Kind: MutationArchive}, nil},
		{"restore", ChecklistMutation{Kind: MutationRestore}, nil},
	} {
		by := ChecklistStamp{clWorker, 3000 + revision}
		result, err := applyChecklist(&document, clMutate(clItem, revision, step.mutation), step.assignee, by)
		if err != nil || !result.changed || result.event.Action != step.label {
			t.Fatal(step.label, result, err)
		}
		revision = *result.itemRevision
		if *document.Items[0].LastChanged != by || *document.Items[0].Added != created {
			t.Fatal(step.label, document.Items[0])
		}
	}
	if *document.Items[1].LastChanged != created {
		t.Fatal(document.Items[1])
	}
	reorder := &ChecklistRequest{clRoom, clChecklist, ChecklistAction{Kind: ActionReorder, InventoryRevision: 2, Order: []ChecklistID{clOther, clItem}}}
	if _, err := applyChecklist(&document, reorder, nil, clLater()); err != nil {
		t.Fatal(err)
	}
	if *document.Items[0].LastChanged != created || document.Items[1].LastChanged.AtMS != 3007 {
		t.Fatal(document.Items)
	}
}

func TestConversationChecklistIDIsAStableV5StyleUUID(t *testing.T) {
	id := ConversationChecklistID(clRoom, clWorker)
	if id != "4819a16c-91ff-59a7-8b7c-4d6b2792073f" {
		t.Fatal(id)
	}
	if id == ConversationChecklistID(clRoom, clLead) || id != ConversationChecklistID(clRoom, clWorker) {
		t.Fatal("not keyed by member")
	}
	if got := ChecklistID(clItem).ShortIn([]ChecklistID{clItem, "66667777-0000-4000-8000-000000000000"}); got != "66666" {
		t.Fatal(got)
	}
}

func firstItem(o *Object) *Object { return firstOf(o.Get("items")).(*Object) }
