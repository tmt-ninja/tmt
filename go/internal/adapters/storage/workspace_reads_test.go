package storage

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestWorkspaceReadsShareExactCurrentReadOnlyProjection(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	seedResumeFixture(t, store)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET stale_at_ms=4200,resume_pending_at_ms=4300 WHERE identity_id=?", bindingOwnerID)
	editResumeFixture(t, store, "INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel) VALUES (?,'codex',1)", bindingOtherID)
	const retired = "757d5538-4d65-4239-88b8-bd2ec5e1ee99"
	editResumeFixture(t, store, "INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) SELECT ?,'Old','old',lifetime,created_at,updated_at FROM identities WHERE id=?",
		retired, bindingOwnerID)
	publishBindingFixture(t, store, reservationFixture(core.BindingID(retired), core.IdentityID(retired), "%2"))
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=6000 WHERE id=?", retired)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	disk, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	wal, err := os.ReadFile(root.Database + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	ids := []core.IdentityID{bindingOwnerID, bindingOtherID, retired, "alice", bindingOwnerID}
	preview, err := ReadWorkspacePreview(ctx, root, ids)
	if err != nil || len(preview) != 2 {
		t.Fatalf("preview only exact active IDs: %+v %v", preview, err)
	}
	byID := make(map[core.IdentityID]WorkspaceIdentity)
	for _, row := range preview {
		byID[row.Identity.ID] = row
	}
	bound := byID[bindingOwnerID]
	if !reflect.DeepEqual(bound.Binding, &binding) || bound.PreferredDriver == nil || *bound.PreferredDriver != core.DriverCodex ||
		bound.Channel == nil || *bound.Channel || bound.Remembered == nil || bound.Remembered.Driver != core.DriverClaude ||
		bound.Remembered.Mode != "default" || bound.Remembered.ProviderSession != savedResumeSession ||
		bound.Remembered.State != nil || bound.Remembered.StaleAtMs == nil || *bound.Remembered.StaleAtMs != 4200 ||
		bound.Remembered.PendingAtMs == nil || *bound.Remembered.PendingAtMs != 4300 {
		t.Fatalf("bound snapshot: %+v, session %+v", bound, bound.Remembered)
	}
	unbound := byID[bindingOtherID]
	if unbound.Binding != nil || unbound.Remembered != nil || unbound.Channel == nil || !*unbound.Channel ||
		unbound.PreferredDriver == nil || *unbound.PreferredDriver != core.DriverCodex {
		t.Fatalf("unbound independent preference: %+v", unbound)
	}
	got, err := ReadWorkspaceSocket(ctx, root, binding.Server.Socket)
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], bound) {
		t.Fatalf("socket snapshot: %+v %v", got, err)
	}
	other, err := ReadWorkspaceSocket(ctx, root, binding.Server.Socket+".other")
	if err != nil || len(other) != 0 {
		t.Fatalf("non-exact socket matched: %+v %v", other, err)
	}
	assertFootprintFile(t, root.Database, disk)
	assertFootprintFile(t, root.Database+"-wal", wal)

	noIndex := testRoot(t)
	writeFootprintFixture(t, noIndex.Dir, filepath.Base(noIndex.Database), string(disk))
	writeFootprintFixture(t, noIndex.Dir, filepath.Base(noIndex.Database)+"-wal", string(wal))
	got, err = ReadWorkspaceSocket(ctx, noIndex, binding.Server.Socket)
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], bound) {
		t.Fatalf("committed unindexed workspace snapshot: %+v %v", got, err)
	}
	assertFootprintFile(t, noIndex.Database, disk)
	assertFootprintFile(t, noIndex.Database+"-wal", wal)
	if _, err := os.Lstat(noIndex.Database + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("workspace projection created a shared-memory sidecar: %v", err)
	}
}

func TestWorkspaceReadsDoNotProvisionAndRejectOverLimit(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	root := testRoot(t)
	if rows, err := ReadWorkspacePreview(ctx, root, []core.IdentityID{bindingOwnerID}); err != nil || len(rows) != 0 {
		t.Fatalf("missing preview: %+v %v", rows, err)
	}
	if rows, err := ReadWorkspaceSocket(ctx, root, "/tmp/fixture.sock"); err != nil || len(rows) != 0 {
		t.Fatalf("missing capture: %+v %v", rows, err)
	}
	if rows, err := ReadWorkspaceBuiltin(ctx, root); err != nil || len(rows) != 0 {
		t.Fatalf("missing built-in capture: %+v %v", rows, err)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("workspace read provisioned its missing home: %v", err)
	}
	if _, err := ReadWorkspacePreview(ctx, root, make([]core.IdentityID, 1025)); !errors.Is(err, errWorkspaceIdentityLimit) {
		t.Fatalf("over-limit preview accepted: %v", err)
	}

	store := testStorage(t)
	root = home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	const socket = "/tmp/fixture.sock"
	if err := store.transact(ctx, false, func(r records) error {
		if _, err := r.exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<1025)
			INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at)
			SELECT printf('60000000-0000-4000-8000-%012d',x),printf('member%d',x),printf('member%d',x),
				'saved','1970-01-01T00:00:01.000Z','1970-01-01T00:00:01.000Z' FROM n`); err != nil {
			return err
		}
		_, err := r.exec(`INSERT INTO bindings(id,identity_id,transport,socket_path,server_id,server_pid,server_start_time,
			pane_id,pane_pid,bound_at,last_verified_at)
			SELECT id,id,'tmux',?,'server',456,'server-start','%'||substr(id,25),789,'1000','1000' FROM identities`, socket)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if rows, err := ReadWorkspaceSocket(ctx, root, socket); !errors.Is(err, errWorkspaceIdentityLimit) || rows != nil {
		t.Fatalf("over-limit socket returned partial records: %d %v", len(rows), err)
	}
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=6000 WHERE id='60000000-0000-4000-8000-000000001025'")
	if rows, err := ReadWorkspaceSocket(ctx, root, socket); err != nil || len(rows) != 1024 {
		t.Fatalf("native 1024-row boundary refused: %d %v", len(rows), err)
	}
}

func TestWorkspaceBuiltinReadsOnlyActivePTYBindings(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	builtin := reservationFixture(bindingID1, bindingOwnerID, "member-1")
	builtin.Target.Server.Host = "pty"
	binding := publishBindingFixture(t, store, builtin)
	editResumeFixture(t, store, "INSERT INTO identity_metadata(identity_id,key,value) VALUES (?,?,'true')", bindingOwnerID, core.MemberHeadlessKey)
	publishBindingFixture(t, store, reservationFixture(bindingID2, bindingOtherID, "%2"))
	editResumeFixture(t, store, "INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel) VALUES (?,'codex',0)", bindingOwnerID)
	const retired = "757d5538-4d65-4239-88b8-bd2ec5e1ee99"
	editResumeFixture(t, store, "INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) SELECT ?,'Old','old',lifetime,created_at,updated_at FROM identities WHERE id=?",
		retired, bindingOwnerID)
	old := reservationFixture(core.BindingID(retired), core.IdentityID(retired), "member-2")
	old.Target.Server.Host = "pty"
	publishBindingFixture(t, store, old)
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=6000 WHERE id=?", retired)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	rows, err := ReadWorkspaceBuiltin(ctx, root)
	if err != nil || len(rows) != 1 || rows[0].Identity.ID != bindingOwnerID || !rows[0].Headless ||
		!reflect.DeepEqual(rows[0].Binding, &binding) || rows[0].PreferredDriver == nil || *rows[0].PreferredDriver != core.DriverCodex ||
		rows[0].Channel == nil || *rows[0].Channel || rows[0].Remembered != nil {
		t.Fatalf("built-in workspace rows = %+v, %v", rows, err)
	}
}
