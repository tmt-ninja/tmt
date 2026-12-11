//go:build darwin || linux

package api

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOpsTerminalStreamNamesExactSocketAndPane(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	i := core.Identity{ID: id}
	b := core.Binding{PaneID: "m_test", Server: core.ServerEvidence{Host: "pty", Socket: "/private/fixture/m_test.sock"}}
	for _, test := range []struct {
		state  pty.TerminalState
		fields string
	}{
		{pty.TerminalState{}, `"paused":false`},
		{pty.TerminalState{Paused: true}, `"paused":true`},
		{pty.TerminalState{Ended: &ptyprotocol.Exit{Kind: ptyprotocol.ExitCode}}, `"paused":false,"ended":{"code":0}`},
		{pty.TerminalState{Ended: &ptyprotocol.Exit{Kind: ptyprotocol.ExitSignal, Value: 15}}, `"paused":false,"ended":{"signal":15}`},
		{pty.TerminalState{Shell: true}, `"paused":false,"foreground":"shell"`},
	} {
		got, err := json.Marshal(opsTerminalStreamDocument(i, b, test.state))
		want := `{"identityId":"` + id + `","host":"pty","socket":"/private/fixture/m_test.sock","pane":"m_test",` + test.fields + `}`
		if err != nil || string(got) != want {
			t.Fatalf("stream = %s, %v; want %s", got, err, want)
		}
	}
}

func TestOpsTerminalMemberRejectsInvalidAndUnavailableIdentity(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	session := requestSession{root: root}
	t.Cleanup(func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	})
	for _, operation := range []string{opsTerminalStream, opsTerminalResume} {
		absent := requestSession{root: home.Root{Dir: filepath.Join(t.TempDir(), "absent")}}
		for _, input := range []string{`{}`, `{"identityId":"name"}`, `{"identityId":"` + id + `","socket":"/tmp/no"}`} {
			_, fault := absent.respondOpsTerminalMember(t.Context(), Request{Operation: operation, Input: []byte(input)})
			if fault == nil || fault.Code != "API_INPUT_INVALID" || absent.store != nil {
				t.Fatalf("%s invalid input %s = %v", operation, input, fault)
			}
		}
	}
	for _, want := range []string{"NAME_NOT_FOUND", "TERMINAL_STREAM_UNAVAILABLE"} {
		if want == "TERMINAL_STREAM_UNAVAILABLE" {
			if err := session.store.Write(t.Context(), func(tx ports.StoreTx) error {
				return tx.Identities().Insert(core.Identity{ID: id, Name: "Fixture", CanonicalName: "fixture", Lifetime: core.LifetimeSaved}, 100)
			}); err != nil {
				t.Fatal(err)
			}
		}
		for _, operation := range []string{opsTerminalStream, opsTerminalResume} {
			value, fault := session.respondOpsTerminalMember(t.Context(), Request{Operation: operation, Input: []byte(`{"identityId":"` + id + `"}`)})
			if value != nil || fault == nil || fault.Code != want {
				t.Fatalf("%s = %+v, %v; want %s", operation, value, fault, want)
			}
		}
	}
}
