package api

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

const (
	opsReferenceActive  = "11111111-1111-4111-8111-111111111111"
	opsReferenceRetired = "22222222-2222-4222-8222-222222222222"
	opsReferenceMissing = "33333333-3333-4333-8333-333333333333"
	opsReferenceRoom    = "44444444-4444-4444-8444-444444444444"
)

func TestOpsReferencesRejectsInvalidInputBeforeStorage(t *testing.T) {
	root := filepath.Join(t.TempDir(), "absent")
	tooMany := `{"identityIds":[` + strings.Repeat(`"`+opsReferenceActive+`",`, 255) + `"` + opsReferenceActive + `"],"roomIds":["` + opsReferenceRoom + `"]}`
	for _, input := range []string{
		`null`, `[]`, `{"identityIds":null}`, `{"roomIds":null}`, `{"identityIds":[null]}`,
		`{"identityIds":["not-a-uuid"]}`, `{"roomIds":["44444444444444444444444444444444"]}`,
		`{"roomIds":["00000000-0000-0000-0000-000000000000"]}`,
		`{"identityIds":["AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA"]}`, `{"identityIds":[],"extra":true}`, tooMany,
	} {
		s := requestSession{root: home.Root{Dir: root}}
		doc, fault := s.respondOpsReferences(t.Context(), Request{Input: jsontext.Value(input)})
		if fault == nil || fault.Code != "API_INPUT_INVALID" || doc != nil || s.store != nil {
			t.Fatalf("invalid input of %d bytes reached storage or gave wrong fault: %+v, %v", len(input), doc, fault)
		}
	}
}

func TestOpsReferencesProjectsExactActiveRetiredAndMissing(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	s := requestSession{root: root}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	if fault := s.open(t.Context()); fault != nil {
		t.Fatal(fault)
	}
	if err := s.store.Write(t.Context(), func(tx ports.StoreTx) error {
		identities := tx.Identities()
		for _, identity := range []core.Identity{
			{ID: opsReferenceActive, Name: "Ada", CanonicalName: "ada", Lifetime: core.LifetimeSaved},
			{ID: opsReferenceRetired, Name: "Old", CanonicalName: "old", Lifetime: core.LifetimeTemporary},
		} {
			if err := identities.Insert(identity, 100); err != nil {
				return err
			}
		}
		old, err := identities.FindByID(opsReferenceRetired)
		if err != nil {
			return err
		}
		if old == nil {
			return errors.New("fixture retirement target not found")
		}
		if retired, err := identities.Retire(*old, nil, false, 101); err != nil || !retired {
			return errors.Join(errors.New("fixture identity retirement failed"), err)
		}
		room, err := tx.Rooms().Put(opsReferenceRoom, core.RoomWrite{Name: "Review"})
		if err != nil {
			return err
		}
		_, err = tx.Rooms().Retire(room.ID, room.Revision)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cursor, usage, err := s.store.ReadChangeCursors(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	call := func(input string) string {
		t.Helper()
		value, fault := s.respondOpsReferences(t.Context(), Request{Input: jsontext.Value(input)})
		if fault != nil {
			t.Fatal(fault)
		}
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	input := `{"identityIds":["` + opsReferenceActive + `","` + opsReferenceRetired + `","` + opsReferenceMissing + `","` + opsReferenceActive + `"],"roomIds":["` + opsReferenceRoom + `","` + opsReferenceMissing + `"]}`
	active := `{"id":"` + opsReferenceActive + `","found":true,"name":"Ada","lifetime":"saved","retired":false}`
	retired := `{"id":"` + opsReferenceRetired + `","found":true,"name":"Old","lifetime":"temporary","retired":true}`
	missing := `{"id":"` + opsReferenceMissing + `","found":false}`
	room := `{"id":"` + opsReferenceRoom + `","found":true,"retired":true}`
	want := `{"identities":[` + strings.Join([]string{active, retired, missing, active}, ",") + `],"rooms":[` + room + `,` + missing + `]}`
	if got := call(input); got != want {
		t.Fatalf("references = %s, want %s", got, want)
	}
	if got := call(`{}`); got != `{"identities":[],"rooms":[]}` {
		t.Fatalf("empty lookup = %s", got)
	}
	exactCap := `{"identityIds":[` + strings.Repeat(`"`+opsReferenceActive+`",`, 254) + `"` + opsReferenceActive + `"],"roomIds":["` + opsReferenceRoom + `"]}`
	if got := strings.Count(call(exactCap), `"found":true`); got != 256 {
		t.Fatalf("exact cap returned %d references, want 256", got)
	}
	if next, nextUsage, err := s.store.ReadChangeCursors(t.Context()); err != nil || next != cursor || nextUsage != usage {
		t.Fatalf("reference reads changed cursors: %d,%d -> %d,%d (%v)", cursor, usage, next, nextUsage, err)
	}
}
