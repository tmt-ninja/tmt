//go:build darwin || linux

package api

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

const notebookFixtureID core.IdentityID = "11111111-1111-4111-8111-111111111111"

// Native notes/tests.rs pins exact, bounded reads and requires an active saved identity.
func TestOpsNotesReadRequiresSavedIdentityAndNeverInitializes(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	s := requestSession{root: root}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	request := func(input string) (any, *Fault) {
		return s.respondOpsNotes(t.Context(), Request{Operation: opsNotesRead, Input: []byte(input)})
	}
	if _, fault := request(`{"identityId":"../../notes"}`); fault == nil || fault.Code != "API_INPUT_INVALID" || s.store != nil {
		t.Fatalf("invalid request opened storage: %v", fault)
	}
	input := `{"identityId":"` + string(notebookFixtureID) + `"}`
	if _, fault := request(input); fault == nil || fault.Code != "NOTEBOOK_IDENTITY_NOT_FOUND" {
		t.Fatalf("missing identity: %v", fault)
	}
	identity := core.Identity{ID: notebookFixtureID, Name: "Fixture", CanonicalName: "fixture", Lifetime: core.LifetimeTemporary}
	if err := s.store.Write(t.Context(), func(tx ports.StoreTx) error { return tx.Identities().Insert(identity, 1) }); err != nil {
		t.Fatal(err)
	}
	if _, fault := request(input); fault == nil || fault.Code != "NOTEBOOK_SAVED_IDENTITY_REQUIRED" {
		t.Fatalf("temporary identity: %v", fault)
	}
	if err := s.store.Write(t.Context(), func(tx ports.StoreTx) error { return tx.Identities().Promote(identity.ID, 2) }); err != nil {
		t.Fatal(err)
	}
	if _, fault := request(input); fault == nil || fault.Code != "NOTEBOOK_NOT_FOUND" {
		t.Fatalf("missing notebook: %v", fault)
	}
	dir := filepath.Join(root.Dir, "notes", string(identity.ID))
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read initialized notebook: %v", err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(dir, "notes.md")
	const want = "heading\r\n\n雪\n"
	if err := os.WriteFile(note, []byte(want), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(note)
	if err != nil {
		t.Fatal(err)
	}
	value, fault := request(input)
	if fault != nil || value != (opsNotebook{IdentityID: identity.ID, Name: identity.Name, Content: want}) {
		t.Fatalf("notebook read: %+v, %v", value, fault)
	}
	after, err := os.Stat(note)
	if err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("read replaced or rewrote notebook: %v", err)
	}
}

func TestOpsNotesReadRejectsLinksInvalidTextAndOversize(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "notes", string(notebookFixtureID))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "notes.md")
	for _, fixture := range []struct{ content, want string }{
		{strings.Repeat("x", opsNotebookReadLimit), ""},
		{strings.Repeat("x", opsNotebookReadLimit+1), "NOTEBOOK_TOO_LARGE"},
		{"\xff", "NOTEBOOK_INVALID_TEXT"},
	} {
		if err := os.WriteFile(path, []byte(fixture.content), 0600); err != nil {
			t.Fatal(err)
		}
		text, fault := readOpsNotebook(root, notebookFixtureID)
		if fixture.want == "" && (fault != nil || text != fixture.content) ||
			fixture.want != "" && (fault == nil || fault.Code != fixture.want || text != "") {
			t.Fatalf("notebook length %d: %v, %d bytes", len(fixture.content), fault, len(text))
		}
	}
	for _, depth := range []string{"notes.md", string(notebookFixtureID), "notes", "root"} {
		fake := filepath.Join(t.TempDir(), "root")
		leaf := filepath.Join(fake, "notes", string(notebookFixtureID), "notes.md")
		link := filepath.Join(filepath.Dir(fake), depth)
		switch depth {
		case "notes.md":
			link = leaf
		case string(notebookFixtureID):
			link = filepath.Dir(leaf)
		case "notes":
			link = filepath.Dir(filepath.Dir(leaf))
		}
		if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		text, fault := readOpsNotebook(fake, notebookFixtureID)
		if text != "" || fault == nil || fault.Code != "NOTEBOOK_UNAVAILABLE" {
			t.Fatalf("link at %s: %q, %v", depth, text, fault)
		}
	}
}
