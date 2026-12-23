package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// resumeFenceVersion 2 hashes no launch preset rows; a version 1 fence from
// an older binary is refused as invalid rather than compared.
const resumeFenceVersion = 2

var errInvalidResumeRow = errors.New("invalid stored resume evidence")

func (r bindingRows) ReadResume(id core.IdentityID) (*core.ResumeSnapshot, error) {
	identity, err := (identityRows{r.records}).FindByID(id)
	if err != nil || identity == nil {
		return nil, err
	}
	prior, err := r.FindByIdentity(id)
	if err != nil {
		return nil, err
	}
	snapshot, err := r.readResumePreferences(*identity)
	if err != nil {
		return nil, err
	}
	snapshot.PriorBinding = prior
	return snapshot, nil
}

// ReadBoundResumeBySession matches native context_by_provider_session_until.
// Both the binding and the current driver preference must name the session.
func (r bindingRows) ReadBoundResumeBySession(driver core.DriverName, session string) (*core.ResumeSnapshot, error) {
	if !validResumeToken(string(driver)) || !validStart(session) {
		return nil, nil
	}
	ids, err := scanRows(r.records, `SELECT b.identity_id FROM bindings b
		JOIN identities i ON i.id = b.identity_id
		JOIN identity_session_preferences p ON p.identity_id = b.identity_id
		WHERE i.retired_at_ms IS NULL
		  AND b.observed_provider_session_id = ?1
		  AND p.provider_session_id = ?1 AND p.remembered_harness = ?2 LIMIT 2`,
		func(row scanner) (core.IdentityID, error) {
			var id core.IdentityID
			err := row.Scan(&id)
			return id, err
		}, session, driver)
	if err != nil || len(ids) != 1 {
		return nil, err
	}
	return r.ReadResume(ids[0])
}

func (r bindingRows) ReadResumeDriver(id core.IdentityID, driver core.DriverName) (*core.ResumeSnapshot, error) {
	if !driver.HasNativeResumeRuntime() {
		return nil, &core.RequestFailure{Code: "RESUME_UNSUPPORTED", Status: 1,
			Message: "The selected driver cannot switch sessions; no new agent was launched."}
	}
	identity, err := r.Identities().FindByID(id)
	if err != nil || identity == nil {
		return nil, err
	}
	snapshot, err := r.readResumeDriverChoice(*identity, driver)
	if err != nil {
		return nil, err
	}
	snapshot.PriorBinding, err = r.FindByIdentity(id)
	return snapshot, err
}

func (r bindingRows) ActivateResumeDriver(expected core.ResumeSnapshot, binding core.Binding, driver core.DriverName) (*core.ResumeSnapshot, error) {
	if expected.Identity.ID != binding.IdentityID || expected.PreferredDriver == nil ||
		*expected.PreferredDriver != driver || !driver.HasNativeResumeRuntime() {
		return nil, resumeDriverConflict()
	}
	current, err := r.ReadResume(binding.IdentityID)
	if err != nil {
		return nil, err
	}
	if current == nil || !matchBinding(current.PriorBinding, &binding, false) {
		return nil, resumeDriverConflict()
	}
	choice, err := r.readResumeDriverChoice(current.Identity, driver)
	if err != nil {
		return nil, err
	}
	sameDriver := current.Selected != nil && current.Selected.Driver == driver
	if !sameResumeDriverSelection(expected, *choice, sameDriver) {
		return nil, resumeDriverConflict()
	}
	if err := r.selectRememberedDriver(binding.IdentityID, driver, choice.PreferredChannel); err != nil {
		return nil, err
	}
	return r.ReadResume(binding.IdentityID)
}

func resumeDriverConflict() *core.RequestFailure {
	return requestFailure("IDENTITY_CONFLICT", "The binding or selected driver's resume record changed before launch; no new agent was launched.", 5)
}

func sameResumeDriverSelection(expected, current core.ResumeSnapshot, sameDriver bool) bool {
	if !reflect.DeepEqual(expected.PreferredChannel, current.PreferredChannel) {
		return false
	}
	if expected.Selected == nil || current.Selected == nil {
		return expected.Selected == nil && current.Selected == nil
	}
	old, next := *expected.Selected, *current.Selected
	// A matching preset is derived from metadata rather than provider state.
	old.HasMatchingPreset, next.HasMatchingPreset = false, false
	if sameDriver {
		// Native activation ignores activity progress for the current session
		// while continuing to fence its recorded starting model.
		old.State, next.State = nil, nil
		if !reflect.DeepEqual(expected.ResumeModel, current.ResumeModel) {
			return false
		}
	}
	return reflect.DeepEqual(old, next)
}

// ReadSkillTarget takes one snapshot and reads only the remembered harness,
// without decoding unrelated provider state.
func (s *Storage) ReadSkillTarget(ctx context.Context, id core.IdentityID) (
	identity *core.Identity, binding *core.Binding, driver *core.DriverName, err error,
) {
	err = s.transact(ctx, true, func(r records) error {
		identity, err = r.Identities().FindByID(id)
		if err != nil || identity == nil {
			return err
		}
		binding, err = r.Bindings().FindByIdentity(id)
		if err != nil {
			return err
		}
		driver, err = readRememberedDriver(r, id)
		if err == nil && driver != nil && !validResumeToken(string(*driver)) {
			driver = nil
		}
		return err
	})
	return identity, binding, driver, err
}

func (r bindingRows) ReadPreferredDriver(id core.IdentityID) (*core.DriverName, error) {
	var driver *core.DriverName
	err := r.one(`SELECT p.preferred_harness FROM identity_session_preferences p JOIN identities i ON i.id=p.identity_id
		WHERE p.identity_id=? AND i.retired_at_ms IS NULL`, id).Scan(&driver)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil && driver != nil && !validResumeToken(string(*driver)) {
		return nil, errInvalidResumeRow
	}
	return driver, err
}

func (r bindingRows) ReadRuntimeDisplay(id core.IdentityID) (*core.RuntimeDisplay, error) {
	var result core.RuntimeDisplay
	var version *uint16
	var document *string
	err := r.one(`SELECT p.remembered_harness, p.runtime_mode, p.provider_session_id,
		p.stale_at_ms, p.driver_state_version, p.driver_state
		FROM identity_session_preferences p JOIN identities i ON i.id=p.identity_id
		WHERE p.identity_id=? AND i.retired_at_ms IS NULL AND p.remembered_harness IS NOT NULL`, id).
		Scan(&result.Driver, &result.Mode, &result.Session, &result.StaleAtMs, &version, &document)
	if err != nil {
		return optional(&result, err)
	}
	if !validResumeToken(string(result.Driver)) || !validResumeToken(string(result.Mode)) || !validStart(result.Session) {
		return nil, errInvalidResumeRow
	}
	if document == nil || version == nil || len(*document) > 4096 || !utf8.ValidString(*document) ||
		strings.ContainsFunc(*document, unicode.IsControl) || !readsRuntimeDisplayState(result.Driver) {
		return &result, nil
	}
	state := readDriverState(&core.ResumeDriverState{Version: *version, JSON: *document})
	if state == nil {
		return &result, nil
	}
	if state.model != nil && concreteRuntimeModel(result.Driver, *state.model) {
		result.StartingModel = state.model
	}
	if state.observed != nil && concreteRuntimeModel(result.Driver, state.observed.Model) {
		result.ObservedModel = state.observed
	}
	result.Usage, result.Consumption = state.usage, state.reading
	if reading := result.Consumption; reading != nil && reading.RateLimits != nil {
		if err := r.attachSampledRateAccount(id, result.Driver, result.Session, reading.RateLimits); err != nil {
			return nil, err
		}
	}
	if activity := state.activity; activity != nil {
		result.Activity = &core.RuntimeActivity{
			Session: activity.Session, Runtime: core.ProcessIncarnation{PID: activity.PID, StartIdentity: activity.Start},
			Phase: core.DigestPhase(activity.State), Turn: activity.Turn,
			SinceMs: activity.SinceMs, LastActivityMs: activity.LastActivityMs,
		}
	}
	return &result, nil
}

// The newest sample may name the account for this exact observation. Its
// counters and other limits never replace the remembered reading.
func (r bindingRows) attachSampledRateAccount(id core.IdentityID, driver core.DriverName, session string, limits *core.UsageRateLimits) error {
	var raw []byte
	err := r.one("SELECT latest FROM consumption_sources WHERE identity_id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || raw == nil {
		return err
	}
	var latest core.ConsumptionLatest
	if err := decodeUsageJSON(raw, &latest); err != nil {
		return err
	}
	sampled := latest.Consumption.RateLimits
	if sampled != nil && sampled.Account != nil &&
		latest.Driver == driver && latest.Session == session &&
		sampled.Provider == limits.Provider && sampled.ObservedAtMs == limits.ObservedAtMs {
		if !validUsageLimits(sampled) {
			return errUsageEvidence
		}
		limits.Account = sampled.Account
	}
	return nil
}

func (r bindingRows) readResumePreferences(identity core.Identity) (*core.ResumeSnapshot, error) {
	snapshot, err := r.readResumeSelection(identity)
	if err != nil {
		return nil, err
	}
	snapshot.Fence, err = r.resumeFence(snapshot)
	return snapshot, err
}

func (r bindingRows) readResumeSelection(identity core.Identity) (*core.ResumeSnapshot, error) {
	snapshot := &core.ResumeSnapshot{Identity: identity}
	row := r.one(`SELECT preferred_harness, remembered_harness, runtime_mode, provider_session_id,
		channel, driver_state_version, driver_state, stale_at_ms, resume_pending_at_ms
		FROM identity_session_preferences WHERE identity_id=?`, identity.ID)
	if err := scanResumeSelection(snapshot, row); err != nil {
		return nil, err
	}
	return snapshot, nil
}

// Project SessionPreferences::launched without writing preferences. Channel
// belongs to the preferred driver or to the exact retained record.
func (r bindingRows) readResumeDriverChoice(identity core.Identity, driver core.DriverName) (*core.ResumeSnapshot, error) {
	snapshot := &core.ResumeSnapshot{Identity: identity}
	row := r.one(`SELECT ?2,
		CASE WHEN p.remembered_harness=?2 THEN p.remembered_harness ELSE retained.harness END,
		CASE WHEN p.remembered_harness=?2 THEN p.runtime_mode ELSE retained.runtime_mode END,
		CASE WHEN p.remembered_harness=?2 THEN p.provider_session_id ELSE retained.provider_session_id END,
		CASE WHEN p.remembered_harness IS NOT ?2 AND retained.harness IS NOT NULL THEN retained.channel
		     WHEN p.preferred_harness=?2 THEN p.channel END,
		CASE WHEN p.remembered_harness=?2 THEN p.driver_state_version ELSE retained.driver_state_version END,
		CASE WHEN p.remembered_harness=?2 THEN p.driver_state ELSE retained.driver_state END,
		CASE WHEN p.remembered_harness=?2 THEN p.stale_at_ms ELSE retained.stale_at_ms END,
		CASE WHEN p.remembered_harness=?2 THEN p.resume_pending_at_ms ELSE retained.resume_pending_at_ms END
		FROM identities i
		LEFT JOIN identity_session_preferences p ON p.identity_id=i.id
		LEFT JOIN identity_resume_records retained ON retained.identity_id=i.id AND retained.harness=?2
		WHERE i.id=?1 AND i.retired_at_ms IS NULL`, identity.ID, driver)
	if err := scanResumeSelection(snapshot, row); err != nil {
		return nil, err
	}
	var err error
	snapshot.Fence, err = r.resumeFence(snapshot)
	return snapshot, err
}

func scanResumeSelection(snapshot *core.ResumeSnapshot, row *sql.Row) error {
	var remembered *core.DriverName
	var mode *core.ResumeRuntimeMode
	var session, document *string
	var version *uint16
	var stale, pending *uint64
	err := row.Scan(&snapshot.PreferredDriver, &remembered, &mode, &session, &snapshot.PreferredChannel, &version, &document, &stale, &pending)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if snapshot.PreferredDriver != nil && !validResumeToken(string(*snapshot.PreferredDriver)) {
		return errInvalidResumeRow
	}
	if remembered != nil || mode != nil || session != nil {
		if remembered == nil || mode == nil || session == nil || !validResumeToken(string(*remembered)) ||
			!validResumeToken(string(*mode)) || !validStart(*session) {
			return errInvalidResumeRow
		}
		selected := &core.ResumeSession{
			Driver: *remembered, Mode: *mode, ProviderSession: *session, Channel: snapshot.PreferredChannel,
			StaleAtMs: stale, PendingAtMs: pending,
		}
		if version != nil || document != nil {
			if version == nil || *version == 0 || document == nil || len(*document) == 0 || len(*document) > 4096 ||
				!utf8.ValidString(*document) || strings.ContainsFunc(*document, unicode.IsControl) {
				return errInvalidResumeRow
			}
			selected.State = &core.ResumeDriverState{Version: *version, JSON: *document}
		}
		snapshot.Selected = selected
	}

	return nil
}

func validResumeToken(value string) bool {
	if len(value) == 0 || len(value) > 64 || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for _, c := range []byte(value) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// Resume reads an identity rather than a binding ID. Reservation and
// activation can replace the binding without invalidating this saved fence.
func (r bindingRows) resumeFence(snapshot *core.ResumeSnapshot) (core.ResumeFence, error) {
	values, err := r.resumeFenceRows(snapshot.Identity.ID, "SELECT * FROM identity_session_preferences WHERE identity_id=?")
	if err != nil {
		return core.ResumeFence{}, err
	}
	selected := snapshot.Selected
	snapshot.ResumeModel = resumeStateModel(selected)
	for _, row := range values[2] {
		key, keyOK := row[0].(string)
		doc, docOK := row[1].(string)
		if !keyOK || !docOK {
			return core.ResumeFence{}, errInvalidResumeRow
		}
		if key != "resume.launch" && (selected == nil || key != "resume.driver."+string(selected.Driver)) {
			continue
		}
		preset := readResumePreset(doc)
		if preset == nil {
			continue
		}
		matching := selected != nil && preset.matches(*selected)
		if key == "resume.launch" {
			snapshot.LaunchPreset = preset.projection()
			if matching && snapshot.ResumeModel != nil {
				snapshot.LaunchPreset.Model = snapshot.ResumeModel
			}
		}
		if matching && (snapshot.ReplayPreset == nil || key == "resume.launch") {
			snapshot.ReplayPreset = preset.projection()
			selected.HasMatchingPreset = true
		}
	}
	return hashResumeFence(values)
}

func (r bindingRows) resumeFenceRows(id core.IdentityID, preferencesQuery string) ([3][][]any, error) {
	sources := [...]string{
		preferencesQuery,
		"SELECT * FROM identity_resume_records WHERE identity_id=? ORDER BY harness",
		"SELECT key,value FROM identity_metadata WHERE identity_id=? AND (key='resume.launch' OR key GLOB 'resume.driver.*') ORDER BY key",
	}
	var values [len(sources)][][]any
	for i, source := range sources {
		rows, err := fingerprintRows(r.records, source, id)
		if err != nil {
			return values, err
		}
		values[i] = rows
	}
	return values, nil
}

// hashResumeFence is native launch_observations.rs:251 preferences_fingerprint
// scope: identity_session_preferences and identity_resume_records only. The
// launch preset rows (values[2]) feed the projection but are no part of
// SessionPreferences (binding/session.rs:112), and the launcher rewrites them
// after the spawn, so they must not fence admission.
func hashResumeFence(values [3][][]any) (core.ResumeFence, error) {
	encoded, err := json.Marshal([]any{"tmt-resume-fence", resumeFenceVersion, values[:2]})
	if err != nil {
		return core.ResumeFence{}, err
	}
	return core.ResumeFence{Version: resumeFenceVersion, Digest: sha256.Sum256(encoded)}, nil
}

func (r bindingRows) VerifyResume(expected core.ResumeSnapshot, plan core.ResumePlan) error {
	current, err := r.readExpectedResume(expected)
	if err != nil {
		return err
	}
	return resumeRefusal(current, true, plan)
}

func (r bindingRows) readExpectedResume(expected core.ResumeSnapshot) (*core.ResumeSnapshot, error) {
	current, err := r.ReadResume(expected.Identity.ID)
	if err != nil {
		return nil, err
	}
	if current == nil || current.Identity != expected.Identity ||
		!matchBinding(current.PriorBinding, expected.PriorBinding, false) || current.Fence != expected.Fence {
		return nil, resumeDrift()
	}
	return current, nil
}

func (r bindingRows) ReconcileResume(expected *core.ResumeSnapshot) (*core.ResumeSnapshot, []core.PurgedResumeSession, error) {
	var current *core.ResumeSnapshot
	if expected != nil {
		var err error
		current, err = r.readExpectedResume(*expected)
		if err != nil {
			return nil, nil, err
		}
	}
	purged, err := r.unregisteredResumeSessions()
	if err != nil {
		return nil, nil, err
	}
	var selectedChanged bool
	for _, session := range purged {
		if _, err := r.exec(`UPDATE identity_session_preferences
			SET remembered_harness=NULL,runtime_mode=NULL,provider_session_id=NULL,
				driver_state_version=NULL,driver_state=NULL,stale_at_ms=NULL,resume_pending_at_ms=NULL,channel=NULL
			WHERE identity_id=? AND remembered_harness=?`, session.IdentityID, session.Driver); err != nil {
			return nil, nil, err
		}
		if _, err := r.exec("DELETE FROM identity_resume_records WHERE identity_id=? AND harness=?",
			session.IdentityID, session.Driver); err != nil {
			return nil, nil, err
		}
		selectedChanged = selectedChanged || current != nil && current.Identity.ID == session.IdentityID
	}
	if selectedChanged {
		current, err = r.ReadResume(current.Identity.ID)
		if err != nil {
			return nil, nil, err
		}
	}
	return current, purged, nil
}

func (r bindingRows) unregisteredResumeSessions() ([]core.PurgedResumeSession, error) {
	rows, err := r.query(`SELECT p.identity_id,i.name,p.remembered_harness FROM identity_session_preferences p
		JOIN identities i ON i.id=p.identity_id WHERE i.retired_at_ms IS NULL AND p.remembered_harness IS NOT NULL
		UNION SELECT r.identity_id,i.name,r.harness FROM identity_resume_records r
		JOIN identities i ON i.id=r.identity_id WHERE i.retired_at_ms IS NULL ORDER BY 1,3`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var purged []core.PurgedResumeSession
	for rows.Next() {
		var session core.PurgedResumeSession
		if err := rows.Scan(&session.IdentityID, &session.Name, &session.Driver); err != nil {
			return nil, err
		}
		if !session.Driver.HasNativeResumeRuntime() {
			purged = append(purged, session)
		}
	}
	return purged, rows.Err()
}

func (r bindingRows) savedResumeForForget(expected core.Identity) (*core.ResumeSnapshot, error) {
	current, err := r.Identities().FindByID(expected.ID)
	if err != nil {
		return nil, err
	}
	if current == nil || *current != expected {
		return nil, core.ErrIdentityInactive
	}
	return r.readResumePreferences(*current)
}

func (r bindingRows) ForgetResume(expected core.Identity) (*core.DriverName, error) {
	snapshot, err := r.savedResumeForForget(expected)
	if err != nil || snapshot.Selected == nil {
		return nil, err
	}
	_, err = r.exec(`UPDATE identity_session_preferences
		SET remembered_harness=NULL,runtime_mode=NULL,provider_session_id=NULL,
		    driver_state_version=NULL,driver_state=NULL,stale_at_ms=NULL,resume_pending_at_ms=NULL
		WHERE identity_id=?`, expected.ID)
	if err != nil {
		return nil, err
	}
	return &snapshot.Selected.Driver, nil
}

func (r bindingRows) ForgetResumeLaunch(expected core.Identity) error {
	snapshot, err := r.savedResumeForForget(expected)
	if err != nil {
		return err
	}
	changes := []core.MetadataChange{{Key: "resume.launch"}}
	if snapshot.Selected != nil {
		changes = append(changes, core.MetadataChange{Key: "resume.driver." + string(snapshot.Selected.Driver)})
	}
	_, err = r.Identities().ApplyMetadata(expected.ID, changes)
	return err
}

func (r bindingRows) BeginResumeLaunch(intent ports.LaunchIntent) (*ports.LaunchIntent, error) {
	if !validLaunchIntent(intent) || intent.Resume == nil || intent.Resume.PendingAtMs != nil || intent.Resume.AdmissionFence != nil {
		return nil, nil
	}
	binding, err := r.FindByIdentity(intent.Expected.IdentityID)
	// Native begin_launch_observation fences only the exact binding; the
	// recorded process's liveness is the CLI's can_admit gate before this
	// call (cli/launch_admission.go, run_command/run.rs:548-566).
	if err != nil || !matchBinding(binding, &intent.Expected, false) {
		return nil, err
	}
	current, err := r.exactResumePreferences(intent)
	if err != nil {
		return nil, err
	}
	if err := resumeRefusal(current, true, intent.Resume.ResumePlan); err != nil {
		return nil, err
	}
	// Distinct launches must never share the pending generation.
	if current.Selected.PendingAtMs != nil && *current.Selected.PendingAtMs == intent.CreatedAtMs {
		return nil, resumeDrift()
	}
	stored, err := r.findLaunchIntent(intent)
	if err != nil || stored != nil && stored.expires > intent.CreatedAtMs {
		return nil, err
	}
	var reused bool
	err = r.one(`SELECT EXISTS(SELECT 1 FROM launch_observations
		WHERE binding_id=? AND created_at_ms=?)`, binding.ID, intent.CreatedAtMs).Scan(&reused)
	if err != nil {
		return nil, err
	}
	if reused {
		return nil, resumeDrift()
	}
	changed, err := affectedOne(r.exec(`UPDATE identity_session_preferences SET resume_pending_at_ms=?
		WHERE identity_id=?`, intent.CreatedAtMs, binding.IdentityID))
	if err := requiredMutation(changed, err, "remembered session changed while beginning resume"); err != nil {
		return nil, err
	}
	next, err := r.readResumePreferences(current.Identity)
	if err != nil {
		return nil, err
	}
	expected := *intent.Resume
	pendingAt := intent.CreatedAtMs
	expected.Fence, expected.PendingAtMs = next.Fence, &pendingAt
	if next.PreferredDriver == nil || *next.PreferredDriver != intent.Driver {
		fence, err := r.projectResumeAdmissionFence(expected)
		if err != nil {
			return nil, err
		}
		expected.AdmissionFence = &fence
	}
	intent.Resume = &expected
	// Native launch_observations begin + advance_preferences: the row carries
	// the preferences fingerprint after the pending-resume preference write.
	digest, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil {
		return nil, err
	}
	changed, err = r.insertLaunchIntent(intent, digest)
	if err := requiredMutation(changed, err, "resume intent was not created"); err != nil {
		return nil, err
	}
	return &intent, nil
}

func (r bindingRows) SettleResumeLaunch(exit ports.ResumeLaunchExit) (bool, error) {
	intent := exit.Intent
	resume := intent.Resume
	if !validLaunchIntent(intent) || resume == nil || resume.PendingAtMs == nil || resume.Fence.Version != resumeFenceVersion ||
		*resume.PendingAtMs != intent.CreatedAtMs || resume.IdentityID != intent.Expected.IdentityID ||
		resume.Driver != intent.Driver || !safeTime(exit.Runtime.PID) ||
		!validStart(exit.Runtime.StartIdentity) || exit.Runtime == intent.Owner ||
		!safeTime(exit.ObservedAtMs) || exit.ObservedAtMs < intent.CreatedAtMs ||
		// An explicit choice records exactly the policy this resume prepared.
		exit.Channel != nil && (resume.Channel == nil || *exit.Channel != *resume.Channel) {
		return false, nil
	}
	binding, err := r.FindByIdentity(resume.IdentityID)
	if err != nil || binding == nil || binding.ID != intent.Expected.ID {
		return false, err
	}
	stored, err := r.findLaunchIntent(intent)
	if err != nil || stored == nil {
		return false, err
	}
	confirmed := false
	session := binding.Session
	if exit.BeforeAdmission {
		// The exact row the launch claimed: a Running key there belongs to
		// the prior process, which the CLI's can_admit proved gone before a
		// resume launches (check_process, run_command/resume.rs:66-89; Go's
		// foregroundLaunchAdmissionWith refuses a resume not proved gone,
		// cli/launch_admission.go), so
		// native admits the exited child over it (admit_foreground,
		// client_exit). A key already on this child was admitted.
		if !matchBinding(binding, &intent.Expected, false) ||
			session.Runtime != nil && *session.Runtime == exit.Runtime {
			return false, nil
		}
		switch stored.status {
		case "intent":
		case "pending":
			if !matchesPendingLaunch(*stored, exit.Runtime) || *stored.session != resume.ProviderSession ||
				*stored.observedAt > exit.ObservedAtMs {
				return false, nil
			}
			confirmed = true
		default:
			return false, nil
		}
	} else if stored.status != "admitted" || session.LaunchOwner == nil || *session.LaunchOwner != intent.Owner ||
		session.Runtime == nil || *session.Runtime != exit.Runtime || session.ProviderSessionID == nil ||
		*session.ProviderSessionID != resume.ProviderSession {
		return false, nil
	}
	current, err := r.ReadResume(binding.IdentityID)
	if err != nil || current == nil {
		return false, err
	}
	selected := current.Selected
	if selected == nil || selected.Driver != resume.Driver ||
		selected.ProviderSession != resume.ProviderSession || selected.PendingAtMs == nil ||
		*selected.PendingAtMs != *resume.PendingAtMs ||
		confirmed && !matchesResumeObservationMode(resume.Driver, selected.Mode, core.ResumeRuntimeMode(*stored.mode), resume.ResumePlan) {
		return false, nil
	}
	digest := stored.digest
	if intent.Driver == agyDriver && !exit.BeforeAdmission {
		// Native settle_resume_after_exit uses the exact launched key and
		// pending selection. Agy PreInvocation can advance driver state
		// without confirming the resume or changing the stored fingerprint.
		if selected.Mode != "default" {
			return false, nil
		}
	} else {
		// Native preferences_match: require the current stored preference
		// fingerprint before admission and for the existing other drivers.
		digest, err = launchPreferencesFingerprint(r.records, binding.ID)
		if err != nil {
			return false, err
		}
	}
	if !stored.matches(intent, digest) {
		return false, nil
	}
	// Native failure_is_trustworthy uses the actual Wait status and launch hook evidence.
	stale := !confirmed && exit.HooksInstalled && exit.ExitStatus > 0 && exit.ExitStatus <= 128
	changed, err := affectedOne(r.exec(`UPDATE identity_session_preferences SET resume_pending_at_ms=NULL,
		stale_at_ms=CASE WHEN ? THEN NULL WHEN ? THEN ? ELSE stale_at_ms END WHERE identity_id=?`,
		confirmed, stale, exit.ObservedAtMs, binding.IdentityID))
	if err := requiredMutation(changed, err, "remembered session changed during resume settlement"); err != nil {
		return false, err
	}
	if exit.BeforeAdmission {
		if err := r.recordResumeExit(exit, *binding, *stored); err != nil {
			return false, err
		}
	}
	return stale, nil
}

// recordResumeExit is native admission.rs:173 for a resumed provider that
// exited before admission: lifecycle.client_exit -> record_launched_exit
// (session.rs:363) keeps the exited incarnation, its launch owner and the
// resumed provider session as Ended, staged learning settles as
// LaunchEnded, remember_driver selects the driver and an explicit channel is
// recorded (admission.rs:295). The binding and intent columns are those
// AdmitLaunch writes for an already exited launch, with the resumed session
// native's admitted_key carries.
func (r bindingRows) recordResumeExit(exit ports.ResumeLaunchExit, binding core.Binding, stored storedLaunchIntent) error {
	intent := exit.Intent
	var priorPID *uint64
	var priorStart *string
	if prior := binding.Session.Runtime; prior != nil {
		priorPID, priorStart = &prior.PID, &prior.StartIdentity
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state = 'ended', last_transition = ?,
		runtime_pid = ?, runtime_start_identity = ?, observed_provider_session_id = ?,
		launch_owner_pid = ?, launch_owner_start_identity = ?, plain_program = NULL
		WHERE id = ? AND identity_id = ? AND runtime_state = ? AND runtime_pid IS ? AND runtime_start_identity IS ?`,
		launchTransitionEnded, exit.Runtime.PID, exit.Runtime.StartIdentity, intent.Resume.ProviderSession,
		intent.Owner.PID, intent.Owner.StartIdentity, binding.ID, binding.IdentityID,
		binding.Session.RuntimeState, priorPID, priorStart))
	if err := requiredMutation(changed, err, "binding changed during resume exit"); err != nil {
		return err
	}
	if err := endDigestContinuation(r.records, binding.IdentityID, exit.ObservedAtMs); err != nil {
		return err
	}
	digest := stored.digest
	if exit.Channel != nil {
		if digest, err = r.selectLaunchChannel(binding, intent, *exit.Channel); err != nil {
			return err
		}
	} else if _, err := r.exec(`UPDATE identity_session_preferences SET preferred_harness=?1, channel=NULL
		WHERE identity_id=?2 AND remembered_harness=?1 AND preferred_harness IS NOT ?1`, intent.Driver, binding.IdentityID); err != nil {
		// Native SessionPreferences::launched with this remembered driver: only a
		// change of preferred driver clears the channel.
		return err
	}
	changed, err = affectedOne(r.exec(`UPDATE launch_observations SET status = 'settled',
		provider_pid = NULL, provider_start = NULL, provider_session = NULL, provider_transition = NULL,
		runtime_mode = NULL, observed_at_ms = NULL, driver_state = NULL, driver_state_version = NULL,
		step = 'storage', reason = 'launch_ended', detail = NULL, preferences_fingerprint = ?6
		WHERE binding_id = ?1 AND owner_pid = ?2 AND owner_start = ?3
		  AND status = ?4 AND preferences_fingerprint = ?5`, binding.ID, intent.Owner.PID, intent.Owner.StartIdentity,
		stored.status, stored.digest, digest))
	return requiredMutation(changed, err, "launch intent changed during resume exit")
}

// Bind the projected preferences to the original intent and plan. This is
// caller-carried evidence. The database stores the native preference digest.
func resumeAdmissionFence(expected core.ResumeExpectation, successor core.ResumeFence) core.ResumeFence {
	plan := expected.ResumePlan
	prefix := fmt.Sprintf("tmt-resume-admission:%t:", plan.Retry)
	if plan.Channel != nil {
		prefix += fmt.Sprintf("%t:", *plan.Channel)
	}
	sum := sha256.Sum256(append(append([]byte(prefix), expected.Fence.Digest[:]...), successor.Digest[:]...))
	return core.ResumeFence{Version: resumeFenceVersion, Digest: sum}
}

func (r bindingRows) projectResumeAdmissionFence(expected core.ResumeExpectation) (core.ResumeFence, error) {
	// Project only the two columns changed by the native reselection.
	// Keep the order of identity_session_preferences in schema 099.
	rows, err := r.resumeFenceRows(expected.IdentityID, `SELECT
		identity_id, remembered_harness, remembered_harness, runtime_mode, provider_session_id,
		driver_state, driver_state_version, stale_at_ms, resume_pending_at_ms, NULL
		FROM identity_session_preferences WHERE identity_id=?`)
	if err != nil {
		return core.ResumeFence{}, err
	}
	successor, err := hashResumeFence(rows)
	if err != nil {
		return core.ResumeFence{}, err
	}
	return resumeAdmissionFence(expected, successor), nil
}

func (r bindingRows) hasPendingResumeAt(id core.IdentityID, launch storedLaunchIntent) (bool, error) {
	var pending bool
	err := r.one(`SELECT EXISTS(SELECT 1 FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness=? AND resume_pending_at_ms=?)`,
		id, launch.driver, launch.starts).Scan(&pending)
	return pending, err
}

func (r bindingRows) launchIntentFingerprint(intent ports.LaunchIntent, binding core.Binding) (string, error) {
	if intent.Resume == nil {
		return launchPreferencesFingerprint(r.records, binding.ID)
	}
	if err := r.verifyResumeLaunch(intent); err != nil {
		return "", err
	}
	// Native stores one preferences fingerprint for every launch row; the
	// resume checks above run in process before it is used.
	return launchPreferencesFingerprint(r.records, binding.ID)
}

func (r bindingRows) matchingResumeObservation(id core.IdentityID, driver core.DriverName, mode core.ResumeRuntimeMode, session, storedDigest string, starts uint64, allowPending bool) (bool, error) {
	identity, err := (identityRows{r.records}).FindByID(id)
	if err != nil || identity == nil {
		return false, err
	}
	snapshot, err := r.readResumePreferences(*identity)
	if err != nil {
		return false, err
	}
	selected := snapshot.Selected
	if selected == nil || selected.Driver != driver || selected.ProviderSession != session {
		return false, nil
	}
	// A resume confirms a pending remembered session. Native does not tie the
	// pending mark to the row's created_at (a native launcher writes them at
	// different instants); the fingerprint below already covers
	// resume_pending_at_ms, so only that row's launch can match it.
	if selected.PendingAtMs == nil || !allowPending {
		return false, nil
	}
	binding, err := r.FindByIdentity(id)
	if err != nil || binding == nil {
		return false, err
	}
	// Native preferences_match: the stored fingerprint is the current one.
	digest, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil || digest != storedDigest {
		return false, err
	}
	// The launch's channel policy is the preference row's channel.
	return matchesResumeObservationMode(driver, selected.Mode, mode, core.ResumePlan{Channel: snapshot.PreferredChannel}), nil
}

func matchesResumeObservationMode(driver core.DriverName, remembered, observed core.ResumeRuntimeMode, plan core.ResumePlan) bool {
	if driver != core.DriverCodex || plan.Channel == nil {
		return remembered == observed
	}
	if *plan.Channel {
		return observed == core.ResumeRuntimeShared
	}
	return observed == core.ResumeRuntimeEmbedded
}

func (r bindingRows) verifyResumeLaunch(intent ports.LaunchIntent) error {
	current, err := r.exactResumePreferences(intent)
	if err != nil {
		return err
	}
	if pending := intent.Resume.PendingAtMs; pending != nil {
		if current.Selected.PendingAtMs == nil || *current.Selected.PendingAtMs != *pending ||
			*pending != intent.CreatedAtMs {
			return resumeDrift()
		}
		return resumeRefusal(current, true, intent.Resume.ResumePlan)
	}
	return resumeRefusal(current, false, core.ResumePlan{})
}

func (r bindingRows) exactResumePreferences(intent ports.LaunchIntent) (*core.ResumeSnapshot, error) {
	expected := intent.Resume
	identity, err := (identityRows{r.records}).FindByID(intent.Expected.IdentityID)
	if err != nil {
		return nil, err
	}
	if identity == nil || identity.ID != expected.IdentityID || intent.Driver != expected.Driver {
		return nil, resumeDrift()
	}
	current, err := r.readResumePreferences(*identity)
	if err != nil {
		return nil, err
	}
	selected := current.Selected
	if current.Fence != expected.Fence || selected == nil || selected.Driver != expected.Driver ||
		selected.ProviderSession != expected.ProviderSession {
		return nil, resumeDrift()
	}
	return current, nil
}

// ResumeChanged is the refusal of a resume whose member changed after it was
// checked. Mostly another command starts it at the same moment (#8875).
const ResumeChanged = "Another command changed this member at the same moment, probably by starting it. No new agent was launched here. See where it runs with: " + flavor.Binary + " ls"

func resumeDrift() *core.RequestFailure {
	return &core.RequestFailure{
		Code: "RUNTIME_CONFLICT", Status: 5, Reason: "resume_drift",
		Message: ResumeChanged,
	}
}

func resumeRefusal(snapshot *core.ResumeSnapshot, allowPending bool, plan core.ResumePlan) error {
	name, selected := snapshot.Identity.Name, snapshot.Selected
	if selected == nil {
		return &core.RequestFailure{
			Code: "RESUME_UNAVAILABLE", Status: 1, Reason: "no_remembered_session",
			Message: fmt.Sprintf("%s has no remembered session to resume. Start fresh with: tmt run %s", name, name),
		}
	}
	result := core.RequestFailure{Code: "RESUME_UNSUPPORTED", Status: 1}
	// Native resumes every channel choice: run.rs resume_mode requires a
	// remembered channel unless a flag overrides it, for Claude, Codex and Pi
	// alike. plan.Channel records the selected policy and fences drift through
	// the resume digest, so no channel case is refused here.
	switch {
	case selected.StaleAtMs != nil && !plan.Retry:
		result.Code = "RESUME_UNAVAILABLE"
		result.Reason = "session_stale"
		result.Message = fmt.Sprintf("%s's remembered %s session looked gone when it was last resumed. "+
			"Forget it with: tmt resume --forget %s; try it once more with: tmt resume --retry %s. "+
			"Start fresh from its notes: tmt resume --new -- %s", name, selected.Driver, name, name, core.CommandWord(string(name)))
	case selected.PendingAtMs != nil && !allowPending:
		result.Code = "RESUME_UNAVAILABLE"
		result.Reason = "session_pending"
		result.Message = "The remembered session has an unconfirmed resume."
	case selected.Driver != core.DriverClaude && selected.Driver != core.DriverCodex && selected.Driver != "pi" && selected.Driver != agyDriver:
		result.Reason = "unsupported_driver"
		result.Message = fmt.Sprintf("The %s driver cannot resume %s's remembered session. Start fresh with: tmt run %s", selected.Driver, name, name)
	case !supportsResumeMode(*selected):
		result.Reason = "unsupported_mode"
		result.Message = fmt.Sprintf("The %s mode cannot resume %s's remembered session.", selected.Mode, name)
	case !core.ValidUUID(strings.ToLower(selected.ProviderSession)):
		result.Code = "RESUME_UNAVAILABLE"
		result.Reason = "invalid_session"
		result.Message = fmt.Sprintf("%s's remembered %s session is not one its driver can resume. Start fresh with: tmt run %s",
			name, selected.Driver, name)
	default:
		return nil
	}
	return &result
}

func supportsResumeMode(session core.ResumeSession) bool {
	switch session.Driver {
	case core.DriverClaude:
		return session.Mode == "default"
	case core.DriverCodex:
		return session.Mode == core.ResumeRuntimeShared || session.Mode == core.ResumeRuntimeEmbedded
	case "pi", agyDriver:
		// Native Pi and Agy resume pass only MODE_DEFAULT.
		return session.Mode == "default"
	default:
		return false
	}
}
