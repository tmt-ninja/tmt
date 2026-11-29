package api

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOpsRosterRejectsInvalidInputBeforeOpeningStorage(t *testing.T) {
	for _, input := range []string{`null`, `{}`, `{"room":""}`, `{"room":"Design","metadataPrefix":""}`,
		`{"room":"Design","metadataPrefix":"invalid key"}`, `{"room":"Design","other":true}`} {
		root := filepath.Join(t.TempDir(), "absent")
		s := requestSession{root: home.Root{Dir: root}}
		_, fault := s.respondOpsStartup(t.Context(), Request{Operation: opsRoomsRoster, Input: jsontext.Value(input)}, 100)
		if fault == nil || fault.Code != "API_INPUT_INVALID" || s.store != nil {
			t.Fatalf("%s: %v, open=%v", input, fault, s.store != nil)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("%s inspected data root: %v", input, err)
		}
	}
}

func TestOpsRosterProjectsEffectiveMembersAndLiteralPrefix(t *testing.T) {
	const alice = core.IdentityID("11111111-1111-4111-8111-111111111111")
	const bob = core.IdentityID("22222222-2222-4222-8222-222222222222")
	const room = core.RoomID("33333333-3333-4333-8333-333333333333")
	const twin = core.RoomID("44444444-4444-4444-8444-444444444444")
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	s := requestSession{root: root}
	if fault := s.open(t.Context()); fault != nil {
		t.Fatal(fault)
	}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	write := func(fn func(ports.StoreTx) error) {
		t.Helper()
		if err := s.store.Write(t.Context(), fn); err != nil {
			t.Fatal(err)
		}
	}
	write(func(tx ports.StoreTx) error {
		for _, identity := range []core.Identity{
			{ID: alice, Name: "Alice", CanonicalName: "alice", Lifetime: core.LifetimeSaved},
			{ID: bob, Name: "Bob", CanonicalName: "bob", Lifetime: core.LifetimeTemporary},
		} {
			if err := tx.Identities().Insert(identity, 100); err != nil {
				return err
			}
		}
		_, err := tx.Rooms().Put(room, core.RoomWrite{Name: "Design room", MemberIDs: []core.IdentityID{bob, alice}})
		if err != nil {
			return err
		}
		review, other, team := "review", "other squad", "core"
		_, err = tx.Identities().ApplyMetadata(alice, []core.MetadataChange{
			{Key: "squad.a.state", Value: &review}, {Key: "squad.ab.state", Value: &other}, {Key: "team", Value: &team},
		})
		if err != nil {
			return err
		}
		return tx.Identities().PutStatus(alice, core.IdentityStatus{Activity: "Reviewing", UpdatedAtMs: 100, ExpiresAtMs: 1100})
	})
	prefix := "squad.a."
	read := func(selector string) (opsRosterDocument, *Fault) {
		return readOpsRoster(t.Context(), s.store, opsRosterInput{Room: selector, MetadataPrefix: &prefix}, 1100)
	}
	document, fault := read("Design room")
	if fault != nil || document.Room.ID != room || !reflect.DeepEqual(document.Room.MemberIDs, []core.IdentityID{alice, bob}) ||
		len(document.Members) != 2 || document.Members[0].ID != alice || document.Members[1].ID != bob {
		t.Fatalf("roster: %+v, %v", document, fault)
	}
	first, second := document.Members[0], document.Members[1]
	if !reflect.DeepEqual(first.Metadata, map[string]string{"squad.a.state": "review"}) ||
		first.Status == nil || first.Status.Activity != "Reviewing" || !first.Status.Stale ||
		second.Metadata == nil || len(second.Metadata) != 0 || second.Status != nil {
		t.Fatalf("member evidence: %+v, %+v", first, second)
	}
	write(func(tx ports.StoreTx) error {
		_, err := tx.Rooms().Put(twin, core.RoomWrite{Name: "Design room"})
		return err
	})
	for _, tc := range []struct{ selector, fault string }{
		{"Design room", "ROOM_AMBIGUOUS"}, {"design room", "ROOM_NOT_FOUND"},
		{"55555555-5555-4555-8555-555555555555", "ROOM_NOT_FOUND"},
	} {
		if _, fault := read(tc.selector); fault == nil || fault.Code != tc.fault {
			t.Fatalf("%q: %v", tc.selector, fault)
		}
	}
	if document, fault := read(string(twin)); fault != nil || document.Members == nil || len(document.Members) != 0 {
		t.Fatalf("exact empty roster: %+v, %v", document, fault)
	}
}
