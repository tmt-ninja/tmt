package storage

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native runtime/launch_preset.rs LaunchPreset::valid, remember, associate
// and retain: only the two allowlisted environment keys with bounded,
// control-free values are ever stored; an invalid capture writes nothing and
// takes the clear branch; association needs the exact binding and owner.
func TestLaunchPresetStoresOnlyBoundedAllowlistedEnvLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "ps-v1:start"}
	capture := func(env map[string]string) *ports.LaunchPresetCapture {
		return &ports.LaunchPresetCapture{Executable: "claude", Model: new("opus"), Env: env, Binding: bindingID1, Owner: owner}
	}
	record := func(preset *ports.LaunchPresetCapture, clear bool) (bool, map[string]string) {
		t.Helper()
		var remembered bool
		var metadata map[string]string
		if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
			var err error
			if remembered, err = tx.Bindings().RecordLaunchPreset(bindingOwnerID, preset, clear); err != nil {
				return err
			}
			metadata, err = tx.Identities().ReadMetadata(bindingOwnerID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return remembered, metadata
	}
	editResumeFixture(t, store, `INSERT INTO identity_metadata (identity_id,key,value) VALUES (?1,'resume.launch','old')`, bindingOwnerID)
	for name, env := range map[string]map[string]string{
		"unlisted token key": {"GITHUB_TOKEN": "secret-value"},
		"over-long value":    {"CLAUDE_MINI_PCT": strings.Repeat("9", 129)},
		"control character":  {"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "5\n0"},
	} {
		remembered, metadata := record(capture(env), false)
		if remembered || metadata["resume.launch"] != "old" {
			t.Fatalf("%s: remembered %t, metadata %q", name, remembered, metadata)
		}
	}
	// An invalid capture on a fresh launch clears like native's None branch.
	if remembered, metadata := record(capture(map[string]string{"GITHUB_TOKEN": "x"}), true); remembered || metadata["resume.launch"] != "" {
		t.Fatalf("invalid capture with clear: remembered %t, metadata %q", remembered, metadata)
	}
	remembered, metadata := record(capture(map[string]string{"CLAUDE_MINI_PCT": strings.Repeat("9", 128)}), false)
	want := `{"executable":"claude","model":"opus","effort":null,"env":{"CLAUDE_MINI_PCT":"` + strings.Repeat("9", 128) +
		`"},"binding":"` + string(bindingID1) + `","owner_pid":41,"owner_start":"ps-v1:start","harness":null,"session":null}`
	if !remembered || metadata["resume.launch"] != want {
		t.Fatalf("valid capture: remembered %t, document %s", remembered, metadata["resume.launch"])
	}
	associate := func(binding core.BindingID, owner core.ProcessIncarnation, committed *string) string {
		t.Helper()
		var document string
		if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
			if err := tx.Bindings().(interface {
				AssociateLaunchPreset(core.IdentityID, core.BindingID, core.ProcessIncarnation, *string) error
			}).AssociateLaunchPreset(bindingOwnerID, binding, owner, committed); err != nil {
				return err
			}
			metadata, err := tx.Identities().ReadMetadata(bindingOwnerID)
			document = metadata["resume.launch"]
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return document
	}
	if got := associate("7c57fcc9-96b1-4022-b071-870b81288814", owner, nil); got != want {
		t.Fatalf("another binding associated: %s", got)
	}
	if got := associate(bindingID1, core.ProcessIncarnation{PID: 42, StartIdentity: "ps-v1:start"}, nil); got != want {
		t.Fatalf("another owner associated: %s", got)
	}
	if got := associate(bindingID1, owner, new("other-session")); got != want {
		t.Fatalf("a different committed session associated: %s", got)
	}
	associated := strings.Replace(want, `"harness":null,"session":null`, `"harness":"claude","session":"`+savedResumeSession+`"`, 1)
	if got := associate(bindingID1, owner, nil); got != associated {
		t.Fatalf("exact association = %s, want %s", got, associated)
	}
	// retain keeps the remembered session's preset under its driver's key.
	var retained map[string]string
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Bindings().RetainLaunchPreset(bindingOwnerID); err != nil {
			return err
		}
		var err error
		retained, err = tx.Identities().ReadMetadata(bindingOwnerID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if retained["resume.driver.claude"] != associated {
		t.Fatalf("retained preset = %q", retained["resume.driver.claude"])
	}
}
