//go:build darwin || linux

package api

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

func TestOpsPaneScreenMatchesContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../contracts/pane-screen-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vector struct {
		IdentityID    core.IdentityID
		Resources     map[string]opsPaneScreenDocument
		InvalidInputs []jsontext.Value
	}
	if err := json.Unmarshal(raw, &vector, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatal(err)
	}
	absent := filepath.Join(t.TempDir(), "state")
	for _, input := range append(vector.InvalidInputs, jsontext.Value(`{"identityId":"00000000-0000-0000-0000-000000000000"}`)) {
		s := requestSession{root: home.Root{Dir: absent}}
		_, fault := s.respondOpsPaneScreen(t.Context(), Request{Input: input})
		if fault == nil || fault.Code != "API_INPUT_INVALID" || s.store != nil {
			t.Fatalf("invalid screen input %s = %v", input, fault)
		}
	}
	for _, want := range vector.Resources {
		got, fault := opsPaneScreenResource(vector.IdentityID, want.Host, want.Format, want.Text)
		if fault != nil || got != want {
			t.Fatalf("screen vector = %+v, %v; want %+v", got, fault, want)
		}
	}
	text := strings.Repeat("é", tmux.VisibleScreenMaxBytes/2)
	if _, fault := opsPaneScreenResource(vector.IdentityID, "tmux", "ansi", text); fault != nil {
		t.Fatal(fault)
	}
	if doc, fault := opsPaneScreenResource(vector.IdentityID, "tmux", "ansi", text+"x"); doc.Text != "" || fault == nil || fault.Code != "API_UNAVAILABLE" {
		t.Fatal("over-cap screen returned partial text")
	}
}

func TestOpsPaneScreenDistinguishesMissingIdentityAndNoPane(t *testing.T) {
	const id core.IdentityID = "11111111-1111-4111-8111-111111111111"
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	s := requestSession{root: root}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	request := Request{Input: jsontext.Value(`{"identityId":"` + string(id) + `"}`)}
	if value, fault := s.respondOpsPaneScreen(t.Context(), request); value != nil || fault == nil || fault.Code != "NAME_NOT_FOUND" {
		t.Fatalf("missing identity = %+v, %v", value, fault)
	}
	if err := s.store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: id, Name: "Fixture", CanonicalName: "fixture", Lifetime: core.LifetimeSaved}, 100)
	}); err != nil {
		t.Fatal(err)
	}
	if value, fault := s.respondOpsPaneScreen(t.Context(), request); value != nil || fault == nil || fault.Code != "PANE_NOT_FOUND" {
		t.Fatalf("offline identity = %+v, %v", value, fault)
	}
}
