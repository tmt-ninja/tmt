package ops

import (
	"os"
	"path/filepath"
	"testing"
)

// Ports of checklist/tests.rs.

func TestChecklistCollaboratorCreateAndManagerAssignmentAreDistinctAndInert(t *testing.T) {
	f := newChecklistFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	service := f.service()
	untouched := map[string][]byte{}
	for _, name := range []string{"pending", "agent-state", "requests", "config.json", "ops.toml"} {
		untouched[name], _ = os.ReadFile(filepath.Join(f.root, name))
	}
	if current, _, err := service.List(ChecklistFilter{}); err != nil || current.ChecklistID != nil || f.opsExists() {
		t.Fatal(current, err)
	}
	for _, assignee := range []string{clWorker, clLead} {
		_, err := service.Apply(clCreate(clItem, true, 0, &assignee))
		if err == nil || err.Code != ChecklistForbidden || err.Current != nil || f.opsExists() {
			t.Fatal(err)
		}
	}
	applied, err := service.Apply(clCreate(clItem, true, 0, nil))
	if err != nil || *applied.ItemRevision != 1 || *applied.Current.InventoryRevision != 1 || applied.Current.Items[0].Item.Assignee != nil || applied.Current.Items[0].Item.Complete {
		t.Fatal(applied, err)
	}
	worker := clWorker
	if _, err := f.manager().Apply(clCreate(clOther, false, 1, &worker)); err != nil {
		t.Fatal(err)
	}
	items, _ := Arr(f.literal().Get("items"))
	if got := Encode(Path(items[1], "assignee")); got != `{"id":"`+clWorker+`","label":"Worker"}` {
		t.Fatal(got)
	}
	for name, before := range untouched {
		if after, _ := os.ReadFile(filepath.Join(f.root, name)); !sameBytes(after, before) {
			t.Fatal(name)
		}
	}
	m := f.model()
	if m.Get("pending") != "waiting" || m.Get("agentState") != "busy" || Encode(m.Get("requests")) != `["unchanged request"]` {
		t.Fatal(Encode(m))
	}
	calls, _ := Arr(m.Get("calls"))
	locked := false
	for _, call := range calls {
		locked = locked || Path(call, "operation") == "rooms.roster" && Path(call, "locked") == true
	}
	if !locked {
		t.Fatal("no roster read under the writer")
	}
}

func TestChecklistIndependentItemEditsStaleGuardsAndFullArchivedOrderSurviveRestart(t *testing.T) {
	f := newChecklistFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	service := f.manager()
	mustApply := func(s *ChecklistService, request *ChecklistRequest) ChecklistApplied {
		t.Helper()
		applied, err := s.Apply(request)
		if err != nil {
			t.Fatal(err)
		}
		return applied
	}
	mustApply(service, clCreate(clItem, true, 0, nil))
	mustApply(service, clCreate(clOther, false, 1, nil))
	draft := clMutate(clItem, 1, ChecklistMutation{Kind: MutationEdit, Edit: ChecklistEdit{Title: strp("retained draft")}})
	mustApply(service, clMutate(clItem, 1, ChecklistMutation{Kind: MutationComplete}))
	if _, err := service.Apply(draft); err == nil || err.Code != ChecklistConflict || err.Current.Items[0].Item.Revision != 2 {
		t.Fatal(err)
	}
	mustApply(service, clMutate(clOther, 1, ChecklistMutation{Kind: MutationEdit, Edit: ChecklistEdit{Title: strp("independent")}}))
	mustApply(service, clMutate(clItem, 2, ChecklistMutation{Kind: MutationArchive}))
	if current, total, _ := service.List(ChecklistFilter{}); total != 2 || len(current.Items) != 1 {
		t.Fatal(total, current.Items)
	}
	reorder := func(revision uint64, order ...ChecklistID) *ChecklistRequest {
		return &ChecklistRequest{clRoom, clChecklist, ChecklistAction{Kind: ActionReorder, InventoryRevision: revision, Order: order}}
	}
	before := f.bytes()
	if _, err := service.Apply(reorder(1, clOther, clItem)); err == nil || err.Code != ChecklistConflict {
		t.Fatal(err)
	}
	if _, err := service.Apply(reorder(2, clOther)); err == nil || err.Code != ChecklistInputInvalid {
		t.Fatal(err)
	}
	if !sameBytes(f.bytes(), before) {
		t.Fatal("a refusal changed bytes")
	}
	mustApply(service, reorder(2, clOther, clItem))
	mustApply(service, clMutate(clItem, 3, ChecklistMutation{Kind: MutationRestore}))
	if err := f.core.CloseReader(); err != nil {
		t.Fatal(err)
	}
	restarted := f.service()
	all, _, err := restarted.List(ChecklistFilter{IncludeArchived: true})
	if err != nil || *all.InventoryRevision != 3 || all.Items[0].Item.ID != clOther || all.Items[0].Item.Content.Title != "independent" ||
		!all.Items[1].Item.Complete || all.Items[1].Item.Archived {
		t.Fatal(all, err)
	}
	noop := mustApply(restarted, clMutate(clItem, 4, ChecklistMutation{Kind: MutationComplete}))
	if noop.Changed || *noop.ItemRevision != 4 {
		t.Fatal(noop)
	}
	if _, err := restarted.Apply(clMutate(clItem, 3, ChecklistMutation{Kind: MutationComplete})); err == nil || err.Code != ChecklistConflict {
		t.Fatal(err)
	}
}

func TestChecklistARetiredUserLeavesNoActorAndASameNameMemberIsNeverAdopted(t *testing.T) {
	f := newChecklistFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	user := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	f.change(func(m *Object) {
		firstOf(m.Get("members")).(*Object).Set("id", user)
		m.Set("user", user)
	})
	if _, err := f.service().Apply(clCreate(clItem, true, 0, nil)); err != nil {
		t.Fatal(err)
	}
	f.change(func(m *Object) { m.Set("caller", user) })
	current, _, err := f.service().List(ChecklistFilter{})
	if err != nil || !current.Room.Manager || current.Room.ID != clRoom {
		t.Fatal(current, err)
	}
	f.change(func(m *Object) {
		m.Set("retired", []any{user})
		members, _ := Arr(m.Get("members"))
		m.Set("members", append(members, Obj("id", clOther, "name", "Ben", "lifetime", "saved")))
		m.Set("caller", nil)
	})
	if _, err := NewChecklistService(f.core, clRoom); err == nil || err.Code != ChecklistForbidden {
		t.Fatal(err)
	}
}

func TestChecklistTitleOnlyCreateNormalizesEmptyOptionalBodyBeforePublication(t *testing.T) {
	f := newChecklistFixture(t)
	t.Parallel()
	request := &ChecklistRequest{clRoom, clChecklist, ChecklistAction{Kind: ActionCreate, ItemID: clItem, InventoryAbsent: true,
		Content: ItemContent{Title: "title only", Body: strp("")}}}
	result, err := f.service().Apply(request)
	if err != nil || result.Current.Items[0].Item.Content.Body != nil || result.Current.Items[0].Item.Content.Reference != nil {
		t.Fatal(result, err)
	}
	item := firstItem(f.literal())
	if item.Get("body") != nil || item.Get("reference") != nil || !item.Has("body") {
		t.Fatal(Encode(item))
	}
}

func TestChecklistTheLogNamesTheAdmittedCallerAndReadingItChangesNothing(t *testing.T) {
	f := newChecklistFixture(t)
	f.core = fixtureSession(t, f.core)
	t.Parallel()
	service := f.service()
	if page, err := service.Events(0, 100); err != nil || len(page.Events) != 0 || page.Gap != "" || f.opsExists() {
		t.Fatal(page, err)
	}
	if _, err := service.Apply(clCreate(clItem, true, 0, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager().Apply(clMutate(clItem, 1, ChecklistMutation{Kind: MutationComplete})); err != nil {
		t.Fatal(err)
	}
	before := f.bytes()
	page, err := service.Events(0, 100)
	if err != nil || len(page.Events) != 2 {
		t.Fatal(page, err)
	}
	want := [][3]any{{"add", clWorker, uint64(1)}, {"complete", clLead, uint64(2)}}
	for i, event := range page.Events {
		if event.Action != want[i][0] || event.ActorID != want[i][1] || event.Revision != want[i][2] {
			t.Fatal(i, event)
		}
	}
	if !sameBytes(f.bytes(), before) || Encode(f.model().Get("requests")) != `["unchanged request"]` {
		t.Fatal("a read changed state")
	}
	notes := f.conversation(clWorker)
	create := clCreate(clOther, true, 0, nil)
	create.ChecklistID = *notes.conversationChecklistID()
	if _, err := notes.Apply(create); err != nil {
		t.Fatal(err)
	}
	own, err := notes.Events(0, 100)
	if err != nil || len(own.Events) != 1 || *own.Events[0].MemberID != clWorker {
		t.Fatal(own, err)
	}
	if room, _ := service.Events(0, 100); len(room.Events) != 2 {
		t.Fatal(room)
	}
}

func TestChecklistAShortIDIsTheShortestUniquePrefixOfAtLeastFourHexCharacters(t *testing.T) {
	a, b, c := ChecklistID("3f2a1111-1111-4111-8111-111111111111"), ChecklistID("3f2a1112-1111-4111-8111-111111111111"), ChecklistID("9b0c0000-0000-4000-8000-000000000000")
	all := []ChecklistID{a, b, c}
	if c.ShortIn(all) != "9b0c" || a.ShortIn(all) != "3f2a1111" || b.ShortIn(all) != "3f2a1112" || a.ShortIn([]ChecklistID{a}) != "3f2a" {
		t.Fatal(c.ShortIn(all), a.ShortIn(all), b.ShortIn(all))
	}
	d := ChecklistID("3f2a1111-2222-4222-8222-222222222222")
	near := []ChecklistID{a, d}
	if a.ShortIn(near) != "3f2a1111-1" || d.ShortIn(near) != "3f2a1111-2" {
		t.Fatal(a.ShortIn(near), d.ShortIn(near))
	}
}
