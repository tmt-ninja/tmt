//go:build darwin || linux

package agy

import (
	"context"
	"errors"
	"math"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type digestProcessObserver interface {
	MainInPane(context.Context, int, int, string) (runtime.Incarnation, error)
	Observe(context.Context, int) (runtime.Observation, error)
}

// ProveDigestStop verifies an independent Antigravity caller in the exact
// admitted pane using its actual callback PID. Native Agy host evidence has
// no provider PID override. Remembered-session selection belongs to the caller.
func ProveDigestStop(ctx context.Context, observer digestProcessObserver, callerPID int, identity core.Identity,
	binding core.Binding, probe core.EndpointProbe, sessionID string, owner core.ProcessIncarnation,
) (core.ProcessIncarnation, error) {
	if !digestSessionMatches(binding.Session, sessionID) {
		return core.ProcessIncarnation{}, ctx.Err()
	}
	main, err := ProveDigestStopProcess(ctx, observer, callerPID, identity, binding, probe, sessionID, owner)
	if callerProbe, ok := err.(*DigestCallerProbeError); ok {
		return main, callerProbe.Unwrap()
	}
	if err == ErrDigestSessionMismatch {
		return core.ProcessIncarnation{}, nil
	}
	if err != nil || main.PID == 0 {
		return main, err
	}
	main, err = confirmDigestLiveOwner(ctx, observer, main, owner)
	if err == ErrDigestOwnerUnconfirmed {
		return core.ProcessIncarnation{}, nil
	}
	return main, err
}

// ProveDigestStopProcess verifies the running session, endpoint and callback
// process. It reports ErrDigestSessionMismatch for a proved session mismatch.
// A successful caller must still verify the recorded owner's liveness.
func ProveDigestStopProcess(ctx context.Context, observer digestProcessObserver, callerPID int, identity core.Identity,
	binding core.Binding, probe core.EndpointProbe, sessionID string, owner core.ProcessIncarnation,
) (core.ProcessIncarnation, error) {
	if err := ctx.Err(); err != nil {
		return core.ProcessIncarnation{}, err
	}
	session := binding.Session
	if sessionID == "" || session.RuntimeState != "running" || session.PlainProgram != nil {
		return core.ProcessIncarnation{}, nil
	}
	main, err := proveDigestProcess(ctx, observer, callerPID, identity, binding, probe, owner)
	if err != nil || main.PID == 0 {
		return main, err
	}
	if !digestSessionMatches(session, sessionID) {
		return core.ProcessIncarnation{}, ErrDigestSessionMismatch
	}
	return main, nil
}

func digestSessionMatches(session core.BindingSessionState, sessionID string) bool {
	return session.ProviderSessionID != nil && *session.ProviderSessionID == sessionID
}

// ProveDigestOwner verifies the processes and endpoint before the Digest
// caller continues its bound session. An observed owner that cannot be
// confirmed live returns ErrDigestOwnerUnconfirmed.
func ProveDigestOwner(ctx context.Context, observer digestProcessObserver, callerPID int, identity core.Identity,
	binding core.Binding, probe core.EndpointProbe, owner core.ProcessIncarnation,
) (core.ProcessIncarnation, error) {
	main, err := proveDigestProcess(ctx, observer, callerPID, identity, binding, probe, owner)
	if err == ErrDigestSessionMismatch {
		return core.ProcessIncarnation{}, nil
	}
	if err != nil || main.PID == 0 {
		return main, err
	}
	return confirmDigestLiveOwner(ctx, observer, main, owner)
}

func proveDigestProcess(ctx context.Context, observer digestProcessObserver, callerPID int, identity core.Identity,
	binding core.Binding, probe core.EndpointProbe, owner core.ProcessIncarnation,
) (core.ProcessIncarnation, error) {
	if err := ctx.Err(); err != nil {
		return core.ProcessIncarnation{}, err
	}
	session := binding.Session
	if observer == nil || callerPID <= 0 || callerPID > math.MaxInt32 ||
		binding.ID == "" || binding.PaneID == "" || binding.PanePID == 0 || binding.PanePID > math.MaxInt32 ||
		identity.ID == "" || binding.IdentityID != identity.ID || binding.Server.ID == "" ||
		binding.Server.PID == 0 || binding.Server.StartTime == "" || binding.Server.Host == "" || binding.Server.Socket == "" ||
		session.Runtime == nil || session.LaunchOwner == nil || *session.LaunchOwner != owner {
		return core.ProcessIncarnation{}, nil
	}
	expected := digestIncarnation(*session.Runtime)
	originalOwner := digestIncarnation(owner)
	if !expected.Valid() || !originalOwner.Valid() {
		return core.ProcessIncarnation{}, nil
	}
	state, pane := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingActive || pane == nil || pane.Incarnation == nil || binding.PaneIncarnation == nil ||
		*pane.Incarnation == "" || *pane.Incarnation != *binding.PaneIncarnation {
		return core.ProcessIncarnation{}, nil
	}
	main, err := observer.MainInPane(ctx, callerPID, int(binding.PanePID), "agy")
	if err != nil {
		return core.ProcessIncarnation{}, &DigestCallerProbeError{err: err}
	}
	if main == expected {
		return *session.Runtime, nil
	}
	if main.Valid() {
		return core.ProcessIncarnation{}, ErrDigestSessionMismatch
	}
	return core.ProcessIncarnation{}, nil
}

// ErrDigestSessionMismatch reports a proved mismatch with the recorded running session.
var ErrDigestSessionMismatch = errors.New("Agy Digest caller differs from recorded session")

// DigestCallerProbeError reports a failed observation of the caller in its pane.
type DigestCallerProbeError struct {
	err error
}

func (e *DigestCallerProbeError) Error() string { return e.err.Error() }
func (e *DigestCallerProbeError) Unwrap() error { return e.err }

// ErrDigestOwnerUnconfirmed means the launcher observation found no exact live owner.
var ErrDigestOwnerUnconfirmed = errors.New("Agy Digest launcher was not confirmed live")

// DigestOwnerProbeError reports a failed observation of the recorded launcher.
type DigestOwnerProbeError struct {
	err error
}

func (e *DigestOwnerProbeError) Error() string { return e.err.Error() }
func (e *DigestOwnerProbeError) Unwrap() error { return e.err }

func confirmDigestLiveOwner(ctx context.Context, observer digestProcessObserver, main, owner core.ProcessIncarnation) (core.ProcessIncarnation, error) {
	originalOwner := digestIncarnation(owner)
	liveOwner, err := observer.Observe(ctx, originalOwner.PID)
	if err != nil {
		return core.ProcessIncarnation{}, &DigestOwnerProbeError{err: err}
	}
	if liveOwner.Match(originalOwner) != runtime.Alive {
		return core.ProcessIncarnation{}, ErrDigestOwnerUnconfirmed
	}
	if err := ctx.Err(); err != nil {
		return core.ProcessIncarnation{}, err
	}
	return main, nil
}

func digestIncarnation(process core.ProcessIncarnation) runtime.Incarnation {
	if process.PID == 0 || process.PID > math.MaxInt32 {
		return runtime.Incarnation{}
	}
	return runtime.Incarnation{PID: int(process.PID), Start: process.StartIdentity}
}
