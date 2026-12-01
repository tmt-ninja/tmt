package storage

import (
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (r bindingRows) ObservePiPrompt(event ports.PiPromptObservation) (bool, error) {
	if !safeTime(event.ObservedAtMs) || !safeTime(event.Runtime.PID) ||
		!validStart(event.Runtime.StartIdentity) || !validStart(event.Session) ||
		event.Prompt != nil && (len(*event.Prompt) == 0 || len(*event.Prompt) > 64*1024 || !utf8.ValidString(*event.Prompt)) {
		return false, nil
	}
	observation := ports.PiActivityObservation{
		Expected: event.Expected, PreferencesFingerprint: event.PreferencesFingerprint, Owner: event.Owner,
		Runtime: event.Runtime, Session: event.Session, Model: event.Model, ObservedAtMs: event.ObservedAtMs,
	}
	state, err := r.readPiActivityState(observation)
	if err != nil || state == nil {
		return false, err
	}
	// Pi has no provider turn ID. Its synchronous TurnStarted may replace an
	// earlier Working turn, but cannot overwrite newer activity.
	now := event.ObservedAtMs
	if previous := state.current(observation); previous != nil && now < previous.LastActivityMs {
		return false, nil
	}
	changed, err := r.writePiActivityState(observation, state, &launchActivity{
		Session: event.Session, PID: event.Runtime.PID, Start: event.Runtime.StartIdentity,
		State: "working", SinceMs: now, LastActivityMs: now,
	})
	if err != nil || !changed {
		return false, err
	}
	err = recordPromptBoundary(r.records, promptBoundary{
		binding: event.Expected, driver: piDriver, runtime: event.Runtime, session: event.Session, now: now,
	}, event.Prompt, event.KeepOwner)
	return err == nil, err
}
