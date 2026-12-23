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

// Native run.rs associate_remembered_preset: after the foreground admission,
// the session a start hook committed before the preset was recorded takes
// it, only while the same binding is held by this launch owner.
func TestAdmittedLaunchAssociatesTheHookCommittedSessionLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "ps-v1:start"}
	preset := &ports.LaunchPresetCapture{Executable: "claude", Model: new("opus"), Binding: bindingID1, Owner: owner}
	read := func() string {
		t.Helper()
		var document string
		if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			metadata, err := tx.Identities().ReadMetadata(bindingOwnerID)
			document = metadata["resume.launch"]
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return document
	}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		_, err := tx.Bindings().RecordLaunchPreset(bindingOwnerID, preset, false)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	recorded := read()
	associate := func(expected core.Binding, owner core.ProcessIncarnation, admitted ...core.Binding) string {
		t.Helper()
		var admission *core.Binding
		if len(admitted) == 1 {
			admission = &admitted[0]
		}
		if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
			return tx.Bindings().AssociateAdmittedLaunchPreset(expected, owner, admission)
		}); err != nil {
			t.Fatal(err)
		}
		return read()
	}
	expected := core.Binding{ID: bindingID1, IdentityID: bindingOwnerID}
	// No launch owner holds the binding yet: nothing to associate.
	if got := associate(expected, owner); got != recorded {
		t.Fatalf("unheld binding associated: %s", got)
	}
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running', last_transition='started',
		runtime_pid=77, runtime_start_identity='ps-v1:child', observed_provider_session_id=?2,
		launch_owner_pid=41, launch_owner_start_identity='ps-v1:start' WHERE id=?1`, bindingID1, savedResumeSession)
	if got := associate(expected, core.ProcessIncarnation{PID: 42, StartIdentity: "ps-v1:start"}); got != recorded {
		t.Fatalf("another owner associated: %s", got)
	}
	if got := associate(core.Binding{ID: "7c57fcc9-96b1-4022-b071-870b81288814", IdentityID: bindingOwnerID}, owner); got != recorded {
		t.Fatalf("another binding associated: %s", got)
	}
	// An admission's own session wins over the row's: an admitted key with
	// another session is not the remembered one, so nothing associates.
	other := expected
	other.Session.ProviderSessionID = new("019a0000-0000-7000-8000-000000000009")
	if got := associate(expected, owner, other); got != recorded {
		t.Fatalf("another admitted session associated: %s", got)
	}
	want := strings.Replace(recorded, `"harness":null,"session":null`, `"harness":"claude","session":"`+savedResumeSession+`"`, 1)
	if got := associate(expected, owner); got != want {
		t.Fatalf("admitted association = %s, want %s", got, want)
	}
}

// The isolated profile is stored only for a launch that used one, and a name
// that could leave the profiles directory is never stored.
func TestLaunchPresetKeepsTheIsolatedProfile(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	record := func(profile string) (remembered bool, document string, snapshot *core.ResumeSnapshot) {
		t.Helper()
		preset := &ports.LaunchPresetCapture{Executable: "claude", Profile: profile, Binding: bindingID1,
			Owner: core.ProcessIncarnation{PID: 41, StartIdentity: "ps-v1:start"}}
		if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
			var err error
			if remembered, err = tx.Bindings().RecordLaunchPreset(bindingOwnerID, preset, true); err != nil {
				return err
			}
			metadata, err := tx.Identities().ReadMetadata(bindingOwnerID)
			if err != nil {
				return err
			}
			document = metadata["resume.launch"]
			snapshot, err = tx.Bindings().ReadResume(bindingOwnerID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return remembered, document, snapshot
	}
	if remembered, document, snapshot := record("reviewer"); !remembered || !strings.HasSuffix(document, `"session":null,"profile":"reviewer"}`) ||
		snapshot.LaunchPreset == nil || snapshot.LaunchPreset.Profile != "reviewer" {
		t.Fatalf("isolated: %t %s", remembered, document)
	}
	if remembered, document, _ := record(""); !remembered || strings.Contains(document, "profile") {
		t.Fatalf("plain: %t %s", remembered, document)
	}
	if remembered, document, _ := record("../other"); remembered || document != "" {
		t.Fatalf("escaping name: %t %s", remembered, document)
	}
}

// A restart changes only what it names, and only for a remembered session.
func TestChangeLaunchPresetKeepsWhatIsNotNamed(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	change := func(model, effort *string) (changed bool, preset *core.ResumeLaunchPreset) {
		t.Helper()
		if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
			var err error
			if changed, err = tx.Bindings().ChangeLaunchPreset(bindingOwnerID, model, effort); err != nil {
				return err
			}
			snapshot, err := tx.Bindings().ReadResume(bindingOwnerID)
			preset = snapshot.LaunchPreset
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return changed, preset
	}
	if changed, preset := change(new("opus"), nil); changed || preset != nil {
		t.Fatalf("nothing remembered: %t %+v", changed, preset)
	}
	document, ok := (&resumePreset{Executable: "claude", Model: new("opus"), Effort: new("low"),
		Env: map[string]string{}, Binding: string(bindingID1), OwnerPID: 41, OwnerStart: "ps-v1:start",
		Harness: new(core.DriverClaude), Session: new(savedResumeSession)}).document()
	if !ok {
		t.Fatal("fixture preset")
	}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		_, err := tx.Identities().ApplyMetadata(bindingOwnerID, []core.MetadataChange{{Key: "resume.launch", Value: &document}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if changed, preset := change(nil, new("high")); !changed || preset == nil || *preset.Model != "opus" || *preset.Effort != "high" {
		t.Fatalf("effort: %t %+v", changed, preset)
	}
	if changed, preset := change(new("sonnet"), nil); !changed || *preset.Model != "sonnet" || *preset.Effort != "high" {
		t.Fatalf("model: %t %+v", changed, preset)
	}
}

func TestOnlyAWaitingOperationOpensTheStoreAtATurnEnd(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	store := testStorageAt(t, root)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: bindingOwnerID, Name: "Alice", CanonicalName: "alice", Lifetime: core.LifetimeSaved}, 1000)
	})
	for _, step := range []struct {
		state   core.MemberOperationState
		waiting bool
	}{{"", false}, {core.OperationQueued, false}, {core.OperationWaiting, true}, {core.OperationDone, false}} {
		if step.state != "" {
			document, _ := core.MemberOperation{ID: "a", Kind: core.MemberRestart, State: step.state}.Document()
			if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				_, err := tx.Identities().ApplyMetadata(bindingOwnerID, []core.MetadataChange{{Key: core.MemberOperationKey, Value: &document}})
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		if got := HasWaitingMemberOperation(t.Context(), root); got != step.waiting {
			t.Errorf("%q waiting = %t", step.state, got)
		}
	}
}
