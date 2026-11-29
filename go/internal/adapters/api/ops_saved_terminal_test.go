//go:build darwin || linux

package api

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOpsSavedTerminalPlacementAndNullableFields(t *testing.T) {
	member := core.IdentityID("11111111-1111-4111-8111-111111111111")
	room := core.RoomID("22222222-2222-4222-8222-222222222222")
	for _, test := range []struct {
		member *core.IdentityID
		room   *core.RoomID
		want   string
	}{
		{nil, nil, `{"kind":"local"}`},
		{nil, &room, `{"kind":"room","roomId":"22222222-2222-4222-8222-222222222222"}`},
		{&member, nil, `{"identityId":"11111111-1111-4111-8111-111111111111","kind":"member","roomId":null}`},
		{&member, &room, `{"identityId":"11111111-1111-4111-8111-111111111111","kind":"member","roomId":"22222222-2222-4222-8222-222222222222"}`},
	} {
		const id = "33333333-3333-4333-8333-333333333333"
		projected := projectOpsSavedTerminal(core.SavedTerminal{ID: id, Revision: 3, Command: "exit 0",
			Cwd: "/fixture", StartedMs: 10, EndedMs: 20, IdentityID: test.member, RoomID: test.room})
		body, err := json.Marshal(projected)
		if err != nil || !strings.Contains(string(body), `"placement":`+test.want) ||
			!strings.Contains(string(body), `"exitCode":null,"signal":null`) ||
			!strings.Contains(string(body), `"terminalId":"`+id+`","revision":3`) {
			t.Fatalf("metadata = %s, %v", body, err)
		}
	}
}

func TestOpsSavedTerminalReadsRequireExactInputAndReturnEmptyOrMissing(t *testing.T) {
	absent := requestSession{root: home.Root{Dir: filepath.Join(t.TempDir(), "absent")}}
	for _, request := range []Request{
		{Operation: opsTerminalSavedList, Input: []byte(`{"limit":2}`)},
		{Operation: opsTerminalSavedGet, Input: []byte(`{"terminalId":"fixture"}`)},
		{Operation: opsTerminalSavedGet, Input: []byte(`{"terminalId":"00000000-0000-0000-0000-000000000000"}`)},
	} {
		value, fault := absent.respondOpsSavedTerminals(t.Context(), request)
		if value != nil || fault == nil || fault.Code != "API_INPUT_INVALID" || absent.store != nil {
			t.Fatalf("invalid %s = %+v, %v", request.Input, value, fault)
		}
	}
	session := requestSession{root: storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))}
	t.Cleanup(func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	})
	value, fault := session.respondOpsSavedTerminals(t.Context(), Request{Operation: opsTerminalSavedList, Input: []byte(`{}`)})
	encoded, err := json.Marshal(value)
	if err != nil || fault != nil || string(encoded) != `{"terminals":[]}` {
		t.Fatalf("empty list = %s, %v, %v", encoded, fault, err)
	}
	value, fault = session.respondOpsSavedTerminals(t.Context(), Request{Operation: opsTerminalSavedGet,
		Input: []byte(`{"terminalId":"33333333-3333-4333-8333-333333333333"}`)})
	if value != nil || fault == nil || fault.Code != "TERMINAL_SAVED_NOT_FOUND" {
		t.Fatalf("missing id = %+v, %v", value, fault)
	}
}
