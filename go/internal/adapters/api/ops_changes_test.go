package api

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOpsChangeCursorRejectsInvalidInputBeforeStorage(t *testing.T) {
	for _, input := range []string{`null`, `[]`, `{"since":1}`} {
		root := filepath.Join(t.TempDir(), "absent")
		s := requestSession{root: home.Root{Dir: root}}
		_, fault := s.respondOpsStartup(t.Context(), Request{Operation: opsChangesCursor, Input: jsontext.Value(input)}, 100)
		if fault == nil || fault.Code != "API_INPUT_INVALID" || s.store != nil {
			t.Fatalf("%s: %v, open=%v", input, fault, s.store != nil)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("%s inspected data root: %v", input, err)
		}
	}
}

func TestOpsChangeCursorExposesBothCountersWithoutWriting(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	s := requestSession{root: root}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	read := func() opsChangeCursorDocument {
		t.Helper()
		document, fault := s.respondOpsStartup(t.Context(), Request{
			Operation: opsChangesCursor, Input: jsontext.Value("{}"),
		}, 100)
		if fault != nil {
			t.Fatal(fault)
		}
		return document.(opsChangeCursorDocument)
	}
	before := read()
	if next := read(); before != next {
		t.Fatalf("read changed cursors: %+v, %+v", before, next)
	}
	if err := s.store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{
			ID: "11111111-1111-4111-8111-111111111111", Name: "Fixture", CanonicalName: "fixture",
			Lifetime: core.LifetimeSaved,
		}, 100)
	}); err != nil {
		t.Fatal(err)
	}
	after := read()
	if after.Cursor <= before.Cursor || after.Usage != before.Usage {
		t.Fatalf("identity change did not advance the general cursor alone: %+v, %+v", before, after)
	}
}
