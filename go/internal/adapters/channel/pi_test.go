//go:build darwin || linux

package channel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const piTestBinding = "11111111-1111-4111-8111-111111111111"

func writePiRecord(t *testing.T, root home.Root, body string) {
	t.Helper()
	directory := piChannelDirectory(root)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, piTestBinding+".json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func piRecordJSON(t *testing.T, owner core.ProcessIncarnation) string {
	t.Helper()
	data, err := json.Marshal(claudeRecord{Version: 1, BindingID: piTestBinding, Generation: "22222222-2222-4222-8222-222222222222",
		LaunchOwner: storedProcess(owner)})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Native drivers/pi/channel.rs needs_receipt_window over claude/channel.rs read_record.
func TestPiReceiptWindowFollowsTheRecordAndTheBindingsLaunchOwner(t *testing.T) {
	ctx := t.Context()
	runner := process.Runner{}
	seen, err := runtime.Observer{Process: runner}.Observe(ctx, os.Getpid())
	if err != nil || seen.State != runtime.Alive {
		t.Fatalf("observe self %+v: %v", seen, err)
	}
	alive := core.ProcessIncarnation{PID: uint64(seen.Incarnation.PID), StartIdentity: seen.Incarnation.Start}
	gone := core.ProcessIncarnation{PID: alive.PID, StartIdentity: "ps-v1:Sat Jan 1 00:00:00 2000"}
	other := core.ProcessIncarnation{PID: 1, StartIdentity: "ps-v1:Sat Jan 1 00:00:00 2000"}
	binding := func(owner *core.ProcessIncarnation) *core.Binding {
		return &core.Binding{ID: piTestBinding, Session: core.BindingSessionState{LaunchOwner: owner}}
	}
	for _, tc := range []struct {
		name    string
		record  string
		binding *core.Binding
		want    bool
	}{
		{"no binding", piRecordJSON(t, alive), nil, false},
		{"no record", "", binding(&alive), false},
		{"own launch", piRecordJSON(t, alive), binding(&alive), true},
		{"binding without a launch owner", piRecordJSON(t, other), binding(nil), true},
		{"stale record for another live launch", piRecordJSON(t, other), binding(&alive), false},
		{"stale record and a gone launch owner", piRecordJSON(t, other), binding(&gone), true},
		{"unknown field", `{"version":1,"bindingId":"x","generation":"g","launchOwner":{"pid":1,"start":"s"},"claude":null,"extra":1}`, binding(&alive), true},
		{"null launch owner", `{"version":1,"bindingId":"x","generation":"g","launchOwner":null}`, binding(&alive), true},
		{"values judged by send, not the reader", `{"version":9,"bindingId":"x","generation":"g","launchOwner":{"pid":1,"start":"s"}}`, binding(&alive), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			if tc.record != "" {
				writePiRecord(t, root, tc.record)
			}
			if got := PiNeedsReceiptWindow(ctx, runner, root, tc.binding); got != tc.want {
				t.Fatalf("needs window = %v, want %v", got, tc.want)
			}
		})
	}
	// A record that is not a regular file, or a link, is invalid: the window stays reserved.
	root := home.Root{Dir: t.TempDir()}
	directory := piChannelDirectory(root)
	target := filepath.Join(root.Dir, "elsewhere.json")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(piRecordJSON(t, other)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(directory, piTestBinding+".json")); err != nil {
		t.Fatal(err)
	}
	if !PiNeedsReceiptWindow(ctx, runner, root, binding(&alive)) {
		t.Fatal("a linked record must not be followed")
	}
}
