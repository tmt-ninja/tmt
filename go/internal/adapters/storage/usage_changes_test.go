package storage

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Maps all four native storage/usage_changes.rs tests: sampler stamps, cursor
// reset, the 32/33 boundary and retired-member exclusion.
func TestReadUsageChangesMatchesNativeCursorAndActiveBoundary(t *testing.T) {
	parallelStorageFixture(t)
	store := testStorage(t)
	ctx := t.Context()
	ids := make([]core.IdentityID, maxUsageChanges+1)
	if err := store.transact(ctx, false, func(r records) error {
		for n := range ids {
			ids[n] = core.IdentityID(fmt.Sprintf("12345678-0000-4000-8000-%012d", n))
			name := fmt.Sprintf("member-%02d", n)
			if err := r.Identities().Insert(core.Identity{ID: ids[n], Name: core.Name(name), CanonicalName: name, Lifetime: core.LifetimeSaved}, 1000); err != nil {
				return err
			}
			if _, err := r.exec(`INSERT INTO bindings
				(id,identity_id,transport,server_id,socket_path,server_pid,server_start_time,pane_id,pane_pid,bound_at,last_verified_at)
				VALUES (?1,?1,'tmux','s','/tmp/fixture.sock',10,'start',?2,11,'t','t')`, ids[n], fmt.Sprintf("%%%d", n)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sample := func(id core.IdentityID) {
		t.Helper()
		editResumeFixture(t, store, `INSERT INTO consumption_sources(identity_id,binding_id,driver,session)
			VALUES (?1,?1,'claude','s') ON CONFLICT(identity_id) DO UPDATE SET session=session||'x'`, id)
	}
	read := func(since uint64, reset bool, want ...core.IdentityID) uint64 {
		t.Helper()
		if want == nil {
			want = []core.IdentityID{}
		}
		before := noticeChanges(t, store)
		page, err := store.ReadUsageChanges(ctx, since)
		_, usage, cursorErr := store.ReadChangeCursors(ctx)
		if err != nil || cursorErr != nil || page.Usage != usage || page.Reset != reset || !reflect.DeepEqual(page.IdentityIDs, want) {
			t.Fatalf("changes after %d = %+v, %v; cursor %d, %v; want reset %t and %v",
				since, page, err, usage, cursorErr, reset, want)
		}
		requireNoNoticeWrites(t, store, before)
		return usage
	}

	sample(ids[1])
	sample(ids[0])
	since := read(0, false, ids[1], ids[0])
	sample(ids[1])
	latest := read(since, false, ids[1])
	if latest <= since {
		t.Fatalf("updated sampler stamp %d did not advance %d", latest, since)
	}
	read(latest, false)
	read(latest+1, true)
	read(^uint64(0), true)

	for _, id := range ids[2:maxUsageChanges] {
		sample(id)
	}
	// Equal stamps retain UUID order as a secondary key.
	editResumeFixture(t, store, `UPDATE usage_changes SET usage_seq=(
		SELECT usage_seq FROM usage_changes WHERE identity_id=?1) WHERE identity_id=?2`, ids[2], ids[1])
	read(0, false, ids[:maxUsageChanges]...)
	sample(ids[maxUsageChanges])
	read(0, true)
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=1000 WHERE id=?", ids[0])
	current := read(0, false, ids[1:]...)
	editResumeFixture(t, store, "UPDATE usage_floor SET value=? WHERE id=1", current)
	read(current-1, true)
	read(current, false)
}
