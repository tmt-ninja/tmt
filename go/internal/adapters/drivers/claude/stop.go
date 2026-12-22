//go:build darwin || linux

package claude

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	stopFinalLimit  = 16 * 1024
	StopDigestLimit = 32 * 1024
)

// Stop is the main-turn boundary and the supplied final text, if any.
type Stop struct {
	Session        string
	Model          *string
	Continuation   bool
	CanOfferDigest bool
	Final          *core.HookFinalText
	// Transcript is the payload's transcript_path, the source the consented
	// usage follow-up reads (native observe_turn, provider_hook_command.rs
	// :537-541). It is only ever read.
	Transcript *string
}

// DecodeStop takes the final supplied by Claude before its transcript catches
// up. A continued Stop completes a continuation and cannot offer another.
func DecodeStop(payload []byte) (Stop, bool) {
	if len(payload) > hookInputLimit || !utf8.Valid(payload) {
		return Stop{}, false
	}
	var wire struct {
		Event   string         `json:"hook_event_name"`
		Session string         `json:"session_id"`
		Model   *string        `json:"model"`
		Active  jsontext.Value `json:"stop_hook_active"`
		Answer  jsontext.Value `json:"last_assistant_message"`
		Source  jsontext.Value `json:"transcript_path"`
	}
	if json.Unmarshal(payload, &wire) != nil || wire.Event != "Stop" ||
		len(wire.Session) > 256 || strings.TrimSpace(wire.Session) == "" ||
		strings.ContainsFunc(wire.Session, unicode.IsControl) {
		return Stop{}, false
	}
	stop := Stop{Session: wire.Session, Model: wire.Model}
	var source string
	if len(wire.Source) != 0 && json.Unmarshal(wire.Source, &source) == nil && source != "" {
		stop.Transcript = &source
	}
	switch string(wire.Active) {
	case "false":
		stop.CanOfferDigest = true
	case "true":
		stop.Continuation = true
	case "":
	default:
		return Stop{}, false
	}
	var answer string
	if len(wire.Answer) != 0 && json.Unmarshal(wire.Answer, &answer) == nil && answer != "" {
		end := min(stopFinalLimit, len(answer))
		for end < len(answer) && !utf8.RuneStart(answer[end]) {
			end--
		}
		stop.Final = &core.HookFinalText{Text: answer[:end], OriginalBytes: uint64(len(answer))}
	}
	return stop, true
}

// ProveStop binds a Stop to the exact admitted foreground and provider session.
func ProveStop(ctx context.Context, stop Stop, capture StartupCapture, observer runtime.Observer) (core.ProcessIncarnation, error) {
	reportedPID, present := os.LookupEnv("CLAUDE_PID")
	return proveAdmittedHook(ctx, stop.Session, capture, observer, os.Getpid(), reportedPID, present)
}

// ProveDigestStop verifies an admitted Stop against the validated caller PID, if nonzero.
func ProveDigestStop(ctx context.Context, stop Stop, capture StartupCapture, observer runtime.Observer,
	reportedPID uint32, rememberedMismatch, inactiveMarker bool, checkOwner func(context.Context, runtime.Observation, error) error,
) (core.ProcessIncarnation, error) {
	if stop.Session == "" {
		return core.ProcessIncarnation{}, nil
	}
	recorded := capture.Binding.Session
	observer.ReportCallerProbeFailure = true
	caller := digestCallerObserver{
		readinessObserver:  observer,
		reportedPID:        reportedPID,
		expectedRuntime:    admittedRuntime(capture),
		sessionMismatch:    recorded.ProviderSessionID == nil || *recorded.ProviderSessionID != stop.Session,
		rememberedMismatch: rememberedMismatch,
		checkOwner:         checkOwner,
	}
	if inactiveMarker {
		// A positively observed inactive marker admits only a refusal on this pane.
		if !caller.expectedRuntime.Valid() || !recordedIncarnation(&capture.Owner).Valid() {
			return core.ProcessIncarnation{}, nil
		}
		main, err := caller.MainInPane(ctx, os.Getpid(), int(capture.Binding.PanePID), "claude")
		if err != nil || !main.Valid() {
			return core.ProcessIncarnation{}, err
		}
		return core.ProcessIncarnation{}, ErrDigestEndpointMismatch
	}
	return proveAdmittedRuntime(ctx, capture, caller, os.Getpid(), "", false)
}

type digestCallerObserver struct {
	readinessObserver
	reportedPID        uint32
	expectedRuntime    runtime.Incarnation
	sessionMismatch    bool
	rememberedMismatch bool
	checkOwner         func(context.Context, runtime.Observation, error) error
}

func (o digestCallerObserver) MainInPane(ctx context.Context, caller, pane int, provider string) (runtime.Incarnation, error) {
	main, err := o.readinessObserver.MainInPane(ctx, caller, pane, provider)
	if err != nil {
		return runtime.Incarnation{}, &DigestCallerProbeError{err: err}
	}
	if !main.Valid() {
		return runtime.Incarnation{}, nil
	}
	if o.reportedPID != 0 && uint64(main.PID) != uint64(o.reportedPID) {
		return runtime.Incarnation{}, &DigestCallerProbeError{err: errors.New("reported Claude PID differs from the observed caller")}
	}
	if !main.Same(o.expectedRuntime) || o.sessionMismatch {
		return runtime.Incarnation{}, ErrDigestSessionMismatch
	}
	if o.rememberedMismatch {
		return runtime.Incarnation{}, ErrDigestRememberedMismatch
	}
	return main, nil
}

func (o digestCallerObserver) Observe(ctx context.Context, pid int) (runtime.Observation, error) {
	observed, err := o.readinessObserver.Observe(ctx, pid)
	if o.checkOwner != nil {
		err = o.checkOwner(ctx, observed, err)
	}
	return observed, err
}

// ErrDigestSessionMismatch reports a proved caller or provider session that differs from the recorded session key.
var ErrDigestSessionMismatch = errors.New("Claude Digest caller or session differs from the recorded session key")

// ErrDigestRememberedMismatch reports a different current remembered driver or session.
var ErrDigestRememberedMismatch = errors.New("Claude Digest session differs from the remembered selection")

// ErrDigestEndpointMismatch reports a confirmed inactive marker after caller proof.
var ErrDigestEndpointMismatch = errors.New("Claude Digest caller pane marker is inactive")

// DigestCallerProbeError identifies an error observing the caller, before the launcher probe.
type DigestCallerProbeError struct {
	err error
}

func (e *DigestCallerProbeError) Error() string { return e.err.Error() }
func (e *DigestCallerProbeError) Unwrap() error { return e.err }

// EncodeStopContinuation builds Claude's blocking reason for an exact
// checklist. Empty and oversize content cannot veto the Stop.
func EncodeStopContinuation(reason string) []byte {
	if len(reason) == 0 || len(reason) > StopDigestLimit || !utf8.ValidString(reason) {
		return nil
	}
	payload, err := json.Marshal(struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}{Decision: "block", Reason: reason})
	if err != nil {
		return nil
	}
	return payload
}
