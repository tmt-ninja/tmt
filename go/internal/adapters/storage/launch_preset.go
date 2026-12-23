package storage

import (
	"encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// launchPresetKey is native runtime/launch_preset.rs KEY.
const launchPresetKey = "resume.launch"

// document is native LaunchPreset::document: the serde JSON of a valid
// preset (field order as declared, env sorted, absent values null) that fits
// one metadata value, or false.
func (p resumePreset) document() (string, bool) {
	if p.Env == nil {
		p.Env = map[string]string{}
	}
	encoded, err := json.Marshal(p, json.Deterministic(true))
	if err != nil {
		return "", false
	}
	document := string(encoded)
	if readResumePreset(document) == nil ||
		core.ValidateMetadataChanges([]core.MetadataChange{{Key: launchPresetKey, Value: &document}}) != nil {
		return "", false
	}
	return document, true
}

// RecordLaunchPreset is native run.rs:756-813: a valid captured preset is
// remembered (launch_preset::remember; LaunchPreset::capture refuses an
// invalid one), otherwise the launch preset is cleared when asked
// (launch_preset::clear). remembered reports which branch ran, so the caller
// names the failed step.
func (r bindingRows) RecordLaunchPreset(identity core.IdentityID, capture *ports.LaunchPresetCapture, clear bool) (remembered bool, err error) {
	if capture != nil {
		preset := resumePreset{Executable: capture.Executable, Profile: capture.Profile, Model: capture.Model, Effort: capture.Effort,
			Env: capture.Env, Binding: string(capture.Binding), OwnerPID: capture.Owner.PID, OwnerStart: capture.Owner.StartIdentity}
		if document, ok := preset.document(); ok {
			_, err := r.applyLaunchPreset(identity, []core.MetadataChange{{Key: launchPresetKey, Value: &document}})
			return true, err
		}
	}
	if !clear {
		return false, nil
	}
	changes := []core.MetadataChange{{Key: launchPresetKey}}
	snapshot, err := r.ReadResume(identity)
	if err != nil {
		return false, err
	}
	if snapshot != nil && snapshot.Selected != nil {
		changes = append(changes, core.MetadataChange{Key: "resume.driver." + string(snapshot.Selected.Driver)})
	}
	_, err = r.applyLaunchPreset(identity, changes)
	return false, err
}

// RetainLaunchPreset is native launch_preset::retain of the remembered
// session's preset (read_for_session) under resume.driver.<harness>.
func (r bindingRows) RetainLaunchPreset(identity core.IdentityID) error {
	_, preset, _, err := r.rememberedPreset(identity)
	if err != nil || preset == nil || preset.Harness == nil {
		return err
	}
	document, ok := preset.document()
	if !ok {
		return nil
	}
	_, err = r.applyLaunchPreset(identity, []core.MetadataChange{{Key: "resume.driver." + string(*preset.Harness), Value: &document}})
	return err
}

// rememberedPreset is the preset of the remembered session and its metadata
// key and stored text; nil when none matches it.
func (r bindingRows) rememberedPreset(identity core.IdentityID) (string, *resumePreset, string, error) {
	snapshot, err := r.ReadResume(identity)
	if err != nil || snapshot == nil || snapshot.Selected == nil {
		return "", nil, "", err
	}
	metadata, err := r.Identities().ReadMetadata(identity)
	if err != nil {
		return "", nil, "", err
	}
	selected := *snapshot.Selected
	for _, key := range []string{launchPresetKey, "resume.driver." + string(selected.Driver)} {
		if found := readResumePreset(metadata[key]); found != nil && found.matches(selected) {
			return key, found, metadata[key], nil
		}
	}
	return "", nil, "", nil
}

func (r bindingRows) ChangeLaunchPreset(identity core.IdentityID, model, effort *string) (bool, error) {
	key, preset, stored, err := r.rememberedPreset(identity)
	if err != nil || preset == nil {
		return false, err
	}
	if model != nil {
		preset.Model = model
	}
	if effort != nil {
		preset.Effort = effort
	}
	document, ok := preset.document()
	if !ok {
		return false, nil
	}
	return r.applyLaunchPreset(identity, []core.MetadataChange{{Key: key,
		Expect: core.MetadataExpectation{Mode: core.MetadataExact, Value: stored}, Value: &document}})
}

// AssociateLaunchPreset is native launch_preset::associate, run inside the
// commit that remembered a session: the identity's launch preset recorded by
// this exact binding and owner is tied to the remembered session, taking the
// model that session's driver state reports. With committed set (the
// launcher's admission, run.rs:1288-1335) the remembered session must be that
// committed one. Anything that does not match is left unchanged.
func (r bindingRows) AssociateLaunchPreset(identity core.IdentityID, binding core.BindingID, owner core.ProcessIncarnation, committed *string) error {
	snapshot, err := r.ReadResume(identity)
	if err != nil || snapshot == nil || snapshot.Selected == nil {
		return err
	}
	session := *snapshot.Selected
	if committed != nil && *committed != session.ProviderSession {
		return nil
	}
	metadata, err := r.Identities().ReadMetadata(identity)
	if err != nil {
		return err
	}
	previous, ok := metadata[launchPresetKey]
	if !ok {
		return nil
	}
	preset := readResumePreset(previous)
	if preset == nil || preset.Binding != string(binding) || preset.OwnerPID != owner.PID || preset.OwnerStart != owner.StartIdentity {
		return nil
	}
	driver, provider := session.Driver, session.ProviderSession
	preset.Harness, preset.Session = &driver, &provider
	if model := resumeStateModel(&session); model != nil {
		preset.Model = model
	}
	document, ok := preset.document()
	if !ok {
		return nil
	}
	_, err = r.applyLaunchPreset(identity, []core.MetadataChange{{Key: launchPresetKey,
		Expect: core.MetadataExpectation{Mode: core.MetadataExact, Value: previous}, Value: &document}})
	return err
}

// applyLaunchPreset is native launch_preset::apply: true once applied,
// false on a conflicting expectation.
func (r bindingRows) applyLaunchPreset(identity core.IdentityID, changes []core.MetadataChange) (bool, error) {
	result, err := r.Identities().ApplyMetadata(identity, changes)
	if errors.Is(err, core.ErrMetadataEntryLimit) {
		return false, nil
	}
	return err == nil && len(result.Conflicts) == 0, err
}

// associateCurrentLaunch associates the launch preset with the session the
// current commit remembered, through the binding's own launch owner after
// that commit (native next.launch_owner, provider_hook_command.rs:1789-1806).
func (r bindingRows) associateCurrentLaunch(identity core.IdentityID, committed *string) error {
	binding, err := r.FindByIdentity(identity)
	if err != nil || binding == nil || binding.Session.LaunchOwner == nil {
		return err
	}
	return r.AssociateLaunchPreset(identity, binding.ID, *binding.Session.LaunchOwner, committed)
}

// AssociateAdmittedLaunchPreset is native run.rs:1331-1376
// associate_remembered_preset: the current row must be the same binding
// still held by this launch owner; the admitted key's provider session, or
// without an admission the one a start hook committed first, takes the
// preset recorded by that owner, when it is the remembered session.
func (r bindingRows) AssociateAdmittedLaunchPreset(expected core.Binding, owner core.ProcessIncarnation, admitted *core.Binding) error {
	current, err := r.FindByIdentity(expected.IdentityID)
	if err != nil || current == nil || current.ID != expected.ID || current.Session.LaunchOwner == nil ||
		*current.Session.LaunchOwner != owner {
		return err
	}
	committed := current.Session.ProviderSessionID
	if admitted != nil {
		committed = admitted.Session.ProviderSessionID
	}
	if committed == nil {
		return nil
	}
	return r.AssociateLaunchPreset(expected.IdentityID, expected.ID, owner, committed)
}
