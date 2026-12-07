package cli

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const hookStart = "ps-v1:Sat Jan 1 00:00:00 2000"

func TestHookCoordinatesRejectUnknownAndDuplicateFields(t *testing.T) {
	// Native HookLaunch requires canonical UUIDs (dispatch.rs canonical_id).
	coords := hookCoordinates{IdentityID: "11111111-1111-4111-8111-111111111111", BindingID: "22222222-2222-4222-8222-222222222222",
		Owner: core.ProcessIncarnation{PID: 42, StartIdentity: hookStart}, StartupInput: true}
	raw, err := json.Marshal(coords)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := decodeHookCoordinates(string(raw)); !ok || got != coords {
		t.Fatalf("decodeHookCoordinates = %+v, %t", got, ok)
	}
	for _, value := range []string{
		string(raw) + "{}",
		strings.TrimSuffix(string(raw), "}") + `,"binding_id":"duplicate"}`,
		strings.TrimSuffix(string(raw), "}") + `,"provider":"codex"}`,
		// Native ProcessIncarnation::new: a blank, control-character or
		// over-long start token, or a zero pid, is not an owner.
		strings.Replace(string(raw), hookStart, " ", 1),
		strings.Replace(string(raw), hookStart, `a\u0007b`, 1),
		strings.Replace(string(raw), hookStart, strings.Repeat("s", 257), 1),
		strings.Replace(string(raw), `"owner_pid":42`, `"owner_pid":0`, 1),
	} {
		if _, ok := decodeHookCoordinates(value); ok {
			t.Errorf("accepted invalid coordinates %q", value)
		}
	}
	// The start token is opaque to the scope (endpoint.rs:
	// ProcessIncarnation::new); a forged one is refused later, when the live
	// owner is proved.
	if _, ok := decodeHookCoordinates(strings.Replace(string(raw), hookStart, "not-the-owner", 1)); !ok {
		t.Error("refused an opaque owner start token native accepts")
	}
}

func TestSubagentStopDoesNotProbeHostOrOpenStorage(t *testing.T) {
	const payload = `{"hook_event_name":"SubagentStop","session_id":"fixture"}`
	raw, err := json.Marshal(hookCoordinates{IdentityID: "identity", BindingID: "binding",
		Owner: core.ProcessIncarnation{PID: 42, StartIdentity: hookStart}})
	if err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	if _, err := writer.WriteString(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	app := application{stdin: reader, caller: callerSelector{
		lookup: func(name string) (string, bool) {
			if name != hookLaunchEnv {
				t.Fatalf("hook queried host environment key %s", name)
			}
			return string(raw), true
		},
		probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
			t.Fatal("Stop hook probed a host")
			return core.EndpointProbe{}, nil
		},
	}, store: refusingHookStore{t: t}, hookStarted: time.Now()}
	report := app.runHook(t.Context(), home.Root{}, invocation{operands: []string{"claude"}})
	var output bytes.Buffer
	if err := report.Human(&output); err != nil || report.ExitStatus() != 0 || output.Len() != 0 {
		t.Fatalf("hook response = %q, status %d, error %v", output.String(), report.ExitStatus(), err)
	}
}

type refusingHookStore struct {
	ports.Store
	t *testing.T
}

func (store refusingHookStore) Read(context.Context, func(ports.StoreTx) error) error {
	store.t.Fatal("Stop hook opened storage")
	return nil
}
