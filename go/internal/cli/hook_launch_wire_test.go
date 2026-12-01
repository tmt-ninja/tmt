package cli

import (
	"encoding/json/v2"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// GO2-25: launch coordinates use native runtime/hook_protocol.rs HookLaunch
// byte for byte (serde field order, startup_input only when true,
// deny_unknown_fields, 1024-byte cap) under the flavor's environment name, so
// either runtime's hooks read the other's launches. The literal is the shape
// a native launcher writes (its __digest-hook --launch argument carries the
// same serde document).
func TestHookLaunchCoordinatesMatchNativeWire(t *testing.T) {
	if flavor.NativeCompatible && hookLaunchEnv != "TMT_LAUNCH_OBSERVATION" {
		t.Fatalf("nativecompat launch environment = %q", hookLaunchEnv)
	}
	native := `{"identity_id":"162ce13c-a584-47bf-93ba-7bec8e413756","binding_id":"0003d404-161f-45d8-8fbd-f8bc6c18f1ed",` +
		`"owner_pid":8636,"owner_start":"ps-v1:Mon Nov 30 12:15:13 2026","startup_input":true}`
	launch, ok := decodeHookCoordinates(native)
	want := hookCoordinates{IdentityID: "162ce13c-a584-47bf-93ba-7bec8e413756", BindingID: "0003d404-161f-45d8-8fbd-f8bc6c18f1ed",
		Owner: core.ProcessIncarnation{PID: 8636, StartIdentity: "ps-v1:Mon Nov 30 12:15:13 2026"}, StartupInput: true}
	if !ok || launch != want {
		t.Fatalf("native value decoded as %+v, %t", launch, ok)
	}
	encoded, err := json.Marshal(want)
	if err != nil || string(encoded) != native {
		t.Fatalf("Go encodes %s, %v; native %s", encoded, err, native)
	}
	want.StartupInput = false
	if encoded, err := json.Marshal(want); err != nil || string(encoded) !=
		`{"identity_id":"162ce13c-a584-47bf-93ba-7bec8e413756","binding_id":"0003d404-161f-45d8-8fbd-f8bc6c18f1ed",`+
			`"owner_pid":8636,"owner_start":"ps-v1:Mon Nov 30 12:15:13 2026"}` {
		t.Fatalf("startup_input false encodes %s, %v", encoded, err)
	}
	for name, value := range map[string]string{
		"unknown member": native[:len(native)-1] + `,"extra":1}`,
		"Go's old shape": `{"identity_id":"162ce13c-a584-47bf-93ba-7bec8e413756","binding_id":"0003d404-161f-45d8-8fbd-f8bc6c18f1ed","owner":{"PID":8636,"StartIdentity":"x"}}`,
		"uppercase id":   `{"identity_id":"162CE13C-A584-47BF-93BA-7BEC8E413756","binding_id":"0003d404-161f-45d8-8fbd-f8bc6c18f1ed","owner_pid":8636,"owner_start":"ps-v1:x"}`,
		"over 1024":      native[:len(native)-1] + `,"owner_start":"` + string(make([]byte, 1024)) + `"}`,
	} {
		if _, ok := decodeHookCoordinates(value); ok {
			t.Fatalf("%s accepted", name)
		}
	}
}
