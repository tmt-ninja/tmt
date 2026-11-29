package api

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOpsPersonReadDoesNotCreateAndIdentityMarksOnlyAbsent(t *testing.T) {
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
	wanted, fault := opsWantedPerson("Fixture", "ignored-login")
	if fault != nil {
		t.Fatal(fault)
	}
	if person, fault := ReadConfiguredPerson(t.Context(), s.store, string(wanted.DisplayName())); fault != nil || person != nil {
		t.Fatalf("unconfigured person: %+v, %v", person, fault)
	}
	fresh, fault := resolveOpsUser(t.Context(), s.store, wanted, 100)
	if fault != nil || !fresh.Created || !core.IsCanonicalIdentityID(string(fresh.ID)) || fresh.Name != "Fixture" ||
		fresh.RenamedFrom != "" {
		t.Fatalf("first identity: %+v, %v", fresh, fault)
	}
	again, fault := resolveOpsUser(t.Context(), s.store, wanted, 101)
	if fault != nil || again.Created || again.ID != fresh.ID {
		t.Fatalf("reused identity: %+v, %v", again, fault)
	}
	if person, fault := ReadConfiguredPerson(t.Context(), s.store, string(wanted.DisplayName())); fault != nil || person == nil || person.ID != fresh.ID || person.Name != fresh.Name {
		t.Fatalf("configured person: %+v, %v", person, fault)
	}
	falseMarker := "false"
	if err := s.store.Write(t.Context(), func(tx ports.StoreTx) error {
		_, err := tx.Identities().ApplyMetadata(fresh.ID, []core.MetadataChange{{Key: "user", Value: &falseMarker}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if again, fault := resolveOpsUser(t.Context(), s.store, wanted, 102); fault != nil || again.ID != fresh.ID || again.Created {
		t.Fatalf("explicit marker retains identity: %+v, %v", again, fault)
	}
	if person, fault := ReadConfiguredPerson(t.Context(), s.store, string(wanted.DisplayName())); fault != nil || person != nil {
		t.Fatalf("explicit false is preserved: %+v, %v", person, fault)
	}
}

func TestOpsUserDoesNotTakeAnAgentName(t *testing.T) {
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
	const owner = core.IdentityID("11111111-1111-4111-8111-111111111111")
	start := "pane-start"
	r := core.BindingReservation{
		Target: core.Binding{ID: "22222222-2222-4222-8222-222222222222", IdentityID: owner,
			PaneID: "%1", PanePID: 789, PaneIncarnation: &start, Server: core.ServerEvidence{Host: "tmux",
				ID: "33333333-3333-4333-8333-333333333333", Socket: filepath.Join(root.Dir, "fixture.sock"),
				PID: 456, StartTime: "server-start"}},
		Publisher: core.ProcessIncarnation{PID: 123, StartIdentity: "publisher-start"}, CreatedAtMs: 2000, ExpiresAtMs: 3000,
	}
	if err := s.store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: owner, Name: "ben", CanonicalName: "ben", Lifetime: core.LifetimeSaved}, 1000); err != nil {
			return err
		}
		ok, err := tx.Bindings().Reserve(r, nil)
		if err != nil || !ok {
			t.Fatalf("reserve fixture: %v, %v", ok, err)
		}
		bound, err := tx.Bindings().Activate(r, nil, 2100)
		if err != nil || bound == nil {
			t.Fatalf("activate fixture: %+v, %v", bound, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wanted, fault := opsWantedPerson("", " ben ")
	if fault != nil {
		t.Fatal(fault)
	}
	first, fault := resolveOpsUser(t.Context(), s.store, wanted, 2200)
	if fault != nil || !first.Created || first.ID == owner || first.Name != "ben-user" || first.RenamedFrom != "ben" {
		t.Fatalf("agent name must be preserved: %+v, %v", first, fault)
	}
	if result, fault := ReadConfiguredPerson(t.Context(), s.store, string(wanted.DisplayName())); fault != nil || result == nil || result.ID != first.ID {
		t.Fatalf("read configured suffix: %+v, %v", result, fault)
	}
}

func TestOpsPersonInputAndConfigFailurePrecedeStorage(t *testing.T) {
	for _, operation := range []string{opsUserIdentity, opsUserPerson} {
		root := filepath.Join(t.TempDir(), "absent")
		configReads := 0
		s := requestSession{
			root: home.Root{Dir: root},
			resolveUserName: func() (string, error) {
				configReads++
				return "", errors.New("fixture invalid setting")
			},
		}
		for _, input := range []string{`null`, `[]`, `{"name":"Fixture"}`} {
			_, fault := s.respondOpsPerson(t.Context(), Request{Operation: operation, Input: jsontext.Value(input)}, 100)
			if fault == nil || fault.Code != "API_INPUT_INVALID" || configReads != 0 {
				t.Fatalf("%s %s: %v, config reads %d", operation, input, fault, configReads)
			}
		}
		_, fault := s.respondOpsPerson(t.Context(), Request{Operation: operation, Input: jsontext.Value("{}")}, 100)
		if fault == nil || fault.Code != "CONFIG_ERROR" || fault.Message != "Could not load delivery settings." ||
			configReads != 1 || s.store != nil {
			t.Fatalf("%s config admission: %v, config reads %d", operation, fault, configReads)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("%s inspected data root: %v", operation, err)
		}
	}
}

func TestOpsUserNameUsesLoginOnlyWhenUnset(t *testing.T) {
	for _, tc := range []struct{ setting, login, name, code string }{
		{"Fixture", "bad\nlogin", "Fixture", ""},
		{"", " fallback ", "fallback", ""},
		{"", "", "", "USER_NAME_UNAVAILABLE"},
		{"", "bad\nlogin", "", "USER_NAME_INVALID"},
	} {
		name, fault := opsWantedPerson(tc.setting, tc.login)
		if tc.code != "" {
			if fault == nil || fault.Code != tc.code {
				t.Fatalf("name refusal: %v, want %s", fault, tc.code)
			}
		} else if fault != nil || string(name.DisplayName()) != tc.name {
			t.Fatalf("wanted name: %q, %v", name.DisplayName(), fault)
		}
	}
}

func TestOpsPersonSettingsResolverReachesBothProtocols(t *testing.T) {
	const query = `{"version":1,"operation":"user.person","input":{}}`
	const response = `{"error":{"code":"CONFIG_ERROR","message":"Could not load delivery settings."}}`
	root := filepath.Join(t.TempDir(), "absent")
	server := Server{
		Root: home.Root{Dir: root},
		ResolveUserName: func() (string, error) {
			return "", errors.New("fixture invalid setting")
		},
	}
	input, _ := sessionFiles(t, []byte(query))
	var stdout bytes.Buffer
	if status, err := server.ServeOnce(input, &stdout); err != nil || status != 1 || stdout.String() != response+"\n" {
		t.Fatalf("one-shot settings result: %d, %v, %s", status, err, stdout.String())
	}
	input, out := sessionFiles(t, []byte(query+"\n"))
	if status, err := server.ServeSession(input, out); err != nil || status != 0 {
		t.Fatalf("session settings result: %d, %v", status, err)
	}
	if data, err := os.ReadFile(out.Name()); err != nil || string(data) != response+"\n" {
		t.Fatalf("session response: %s, %v", data, err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("invalid config opened a data root: %v", err)
	}
}
