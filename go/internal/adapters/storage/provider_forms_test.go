package storage

import (
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestProviderFormsOrderScopeAndMarkSentOnce(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	first := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	second := publishBindingFixture(t, store, reservationFixture(bindingID2, bindingOtherID, "%2"))
	const (
		older = "11111111-1111-4111-8111-111111111111"
		tied  = "22222222-2222-4222-8222-222222222222"
		newer = "33333333-3333-4333-8333-333333333333"
	)
	document := `{"kind":"planApproval","plan":"fixture","toolUseId":"private","truncated":false}`
	for _, item := range []struct {
		id      string
		binding core.Binding
		at      uint64
	}{{newer, first, 11}, {tied, second, 10}, {older, first, 10}} {
		editResumeFixture(t, store, `INSERT INTO provider_forms
			(form_id,binding_id,identity_id,provider_session,kind,opened_ms,document,provider_version)
			VALUES(?,?,?,'session','planApproval',?,?,'2.1.325')`, item.id, item.binding.ID, item.binding.IdentityID, item.at, document)
	}
	ctx := t.Context()
	before := noticeChanges(t, store)
	all, err := store.ProviderForms(ctx, nil)
	if err != nil || len(all) != 3 || all[0].FormID != older || all[1].FormID != tied || all[2].FormID != newer {
		t.Fatalf("all forms: %+v, %v", all, err)
	}
	scoped, err := store.ProviderForms(ctx, new(bindingOwnerID))
	if err != nil || len(scoped) != 2 || scoped[0].FormID != older || scoped[1].FormID != newer {
		t.Fatalf("scoped forms: %+v, %v", scoped, err)
	}
	form, err := store.ProviderForm(ctx, older)
	if err != nil || form == nil || form.SentMs != nil || form.Form.Plan == nil || *form.Form.Plan != "fixture" {
		t.Fatalf("exact stored form: %+v, %v", form, err)
	}
	requireNoNoticeWrites(t, store, before)
	var senders sync.WaitGroup
	results := make(chan bool, 2)
	for _, now := range []uint64{100, 101} {
		senders.Go(func() {
			changed, err := store.MarkProviderFormSent(ctx, older, now)
			if err != nil {
				t.Error(err)
			}
			results <- changed
		})
	}
	senders.Wait()
	if a, b := <-results, <-results; a == b {
		t.Fatalf("one writer must win: %t, %t", a, b)
	}
	form, err = store.ProviderForm(ctx, older)
	if err != nil || form == nil || form.SentMs == nil || *form.SentMs < 100 || *form.SentMs > 101 {
		t.Fatalf("sent mark: %+v, %v", form, err)
	}
	before = noticeChanges(t, store)
	if changed, err := store.MarkProviderFormSent(ctx, older, 102); changed || err != nil {
		t.Fatalf("replayed mark: %t, %v", changed, err)
	}
	requireNoNoticeWrites(t, store, before)
	editResumeFixture(t, store, "DELETE FROM bindings WHERE id=?", second.ID)
	if got, err := store.ProviderForm(ctx, tied); got != nil || err != nil {
		t.Fatalf("form outlived binding: %+v, %v", got, err)
	}
}

func TestRecordProviderFormKeepsFirstAndPrunesOnlyItsBinding(t *testing.T) {
	store := bindingFixture(t)
	first := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	second := publishBindingFixture(t, store, reservationFixture(bindingID2, bindingOtherID, "%2"))
	ctx := t.Context()
	form := core.ProviderForm{Kind: core.FormQuestion, Questions: []core.FormQuestionRow{{
		Text: "which?", Choice: core.FormSingle, Options: []core.FormOption{{Label: "one"}}, FreeText: true,
	}}}
	record := func(binding core.Binding, session, tool string, since, now uint64) string {
		t.Helper()
		id, err := store.RecordProviderForm(ctx, ports.ProviderFormObservation{
			BindingID: binding.ID, IdentityID: binding.IdentityID, Session: session, Form: form,
			ToolUseID: &tool, WaitingSinceMs: since, OpenedAtMs: now,
		})
		if err != nil || !core.ValidUUID(id) {
			t.Fatalf("recorded form = %q, %v", id, err)
		}
		return id
	}
	other := record(second, "other", "tool", 1, 2)
	otherSession := record(first, "old", "tool", 10, 15)
	early := record(first, "current", "tool", 1, 2)
	firstID := record(first, "current", "tool", 10, 12)
	if changed, err := store.MarkProviderFormSent(ctx, firstID, 13); err != nil || !changed {
		t.Fatalf("sent mark = %t, %v", changed, err)
	}
	form.Questions[0].Text = "changed replay"
	before := noticeChanges(t, store)
	if replay := record(first, "current", "tool", 10, 14); replay != firstID {
		t.Fatalf("replay UUID = %s, want %s", replay, firstID)
	}
	requireNoNoticeWrites(t, store, before)
	if stored, err := store.ProviderForm(ctx, firstID); err != nil || stored == nil || stored.OpenedMs != 12 ||
		stored.SentMs == nil || *stored.SentMs != 13 || stored.ProviderVersion != nil || stored.Form.Questions[0].Text != "which?" {
		t.Fatalf("replayed row = %+v, %v", stored, err)
	}
	all, err := store.ProviderForms(ctx, nil)
	if err != nil || len(all) != 2 || all[0].FormID != other || all[1].FormID != firstID ||
		early == firstID || otherSession == firstID {
		t.Fatalf("forms after scoped prune = %+v, %v", all, err)
	}
}
