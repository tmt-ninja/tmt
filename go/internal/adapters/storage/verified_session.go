package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// LearnVerifiedSession runs only after a main caller has proved the pane and
// incarnation. A provider session is a mutable observation of that process.
// Never promote another launcher or change an in-flight launch's selection.
func (r bindingRows) LearnVerifiedSession(e ports.InitialSessionAdoption) (bool, error) {
	b := e.Expected
	state := b.Session
	if !safeTime(e.ObservedAtMs) || !safeTime(e.Runtime.PID) || !validStart(e.Runtime.StartIdentity) || !validStart(e.ProviderSession) || state.PlainProgram != nil || state.RuntimeState == "ended" {
		return false, nil
	}
	mode := core.ResumeRuntimeDefault
	switch e.Driver {
	case core.DriverCodex:
		mode = core.ResumeRuntimeEmbedded
	case core.DriverClaude, core.DriverAgy:
	default:
		return false, nil
	}
	snapshot, err := r.ReadResume(b.IdentityID)
	if err != nil || snapshot == nil || snapshot.Fence != e.Fence || !matchBinding(snapshot.PriorBinding, &b, false) {
		return false, err
	}
	var preparing bool
	err = r.one(`SELECT EXISTS(SELECT 1 FROM launch_observations WHERE binding_id=? AND status IN ('intent','pending') AND expires_at_ms>?)`, b.ID, e.ObservedAtMs).Scan(&preparing)
	if err != nil || preparing {
		return false, err
	}
	selected := snapshot.Selected
	if selected != nil && (selected.Driver != e.Driver || selected.Mode != mode || selected.StaleAtMs != nil) {
		return false, nil
	}
	if owner := state.LaunchOwner; owner != nil {
		if state.Runtime == nil || *state.Runtime != e.Runtime {
			return false, nil
		}
		launch, err := r.findLaunchIntent(ports.LaunchIntent{Expected: b, Owner: *owner})
		if err != nil || launch == nil || launch.driver != e.Driver || launch.status != "admitted" || e.ObservedAtMs < launch.starts ||
			selected != nil && selected.PendingAtMs != nil && *selected.PendingAtMs > launch.starts {
			return false, err
		}
	} else if selected != nil && selected.PendingAtMs != nil {
		return false, nil
	}
	if state.Runtime == nil || *state.Runtime != e.Runtime {
		next := core.BindingSessionState{RuntimeState: "running", LastTransition: new("started"), Runtime: &e.Runtime, ProviderSessionID: &e.ProviderSession}
		if ok, err := r.replaceObservedSession(b.ID, state, next, e.ObservedAtMs); err != nil || !ok {
			return false, err
		}
	}
	ok, err := r.continueOwnedSession(b, e.Driver, mode, e.ProviderSession, e.ObservedAtMs, "verified session changed")
	if err != nil || !ok || state.LaunchOwner == nil {
		return ok, err
	}
	digest, err := launchPreferencesFingerprint(r.records, b.ID)
	if err != nil {
		return false, err
	}
	owner := state.LaunchOwner
	ok, err = affectedOne(r.exec(`UPDATE launch_observations SET preferences_fingerprint=?,step=NULL,reason=NULL,detail=NULL
 WHERE binding_id=? AND owner_pid=? AND owner_start=? AND status='admitted' AND driver=?`, digest, b.ID, owner.PID, owner.StartIdentity, e.Driver))
	return ok, requiredMutation(ok, err, "launch changed during verified session learning")
}
