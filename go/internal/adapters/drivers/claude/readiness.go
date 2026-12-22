//go:build darwin || linux

package claude

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const hookInputLimit = 64 * 1024

// CheckInitialIdle obtains startup readiness for a hook from the recorded,
// running managed Claude launch. The caller supplies the scoped host probe and
// the managed launch's selection of an interactive command with no prompt.
// Persistence must CAS that same binding and launch and preserve newer activity.
func CheckInitialIdle(ctx context.Context, payload []byte, startupInput bool, identity core.Identity,
	binding core.Binding, probe core.EndpointProbe, observer runtime.Observer,
) (bool, error) {
	reportedPID, present := os.LookupEnv("CLAUDE_PID")
	return checkInitialIdle(ctx, payload, startupInput, identity, binding, probe, observer, os.Getpid(), reportedPID, present)
}

type readinessObserver interface {
	MainInPane(context.Context, int, int, string) (runtime.Incarnation, error)
	Observe(context.Context, int) (runtime.Observation, error)
}

func checkInitialIdle(ctx context.Context, payload []byte, startupInput bool, identity core.Identity,
	binding core.Binding, probe core.EndpointProbe, observer readinessObserver, hookPID int, reportedPID string, hasReportedPID bool,
) (bool, error) {
	event := decodeStartup(payload)
	if !startupInput || !event.idle || binding.Session.RuntimeState != "running" ||
		binding.Session.ProviderSessionID == nil || *binding.Session.ProviderSessionID != event.session {
		return false, nil
	}
	expected := recordedIncarnation(binding.Session.Runtime)
	if !expected.Valid() {
		return false, nil
	}
	main, err := proveManagedHook(ctx, identity, binding, probe, recordedIncarnation(binding.Session.LaunchOwner),
		observer, hookPID, reportedPID, hasReportedPID)
	return err == nil && main.Same(expected), err
}

func proveManagedHook(ctx context.Context, identity core.Identity, binding core.Binding, probe core.EndpointProbe,
	owner runtime.Incarnation, observer readinessObserver, hookPID int, reportedPID string, hasReportedPID bool,
) (runtime.Incarnation, error) {
	owned, pane := core.EvaluateBinding(identity, &binding, probe)
	if owned != core.BindingActive || pane.Incarnation == nil || binding.PaneIncarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation || binding.PanePID > math.MaxInt32 || !owner.Valid() {
		return runtime.Incarnation{}, nil
	}
	main, err := observer.MainInPane(ctx, hookPID, int(binding.PanePID), "claude")
	if err != nil || !main.Valid() {
		return runtime.Incarnation{}, err
	}
	if hasReportedPID {
		pid, err := strconv.ParseUint(reportedPID, 10, 31)
		if err != nil || pid != uint64(main.PID) {
			return runtime.Incarnation{}, nil
		}
	}
	liveOwner, err := observer.Observe(ctx, owner.PID)
	if err != nil || liveOwner.Match(owner) != runtime.Alive {
		return runtime.Incarnation{}, err
	}
	if err := ctx.Err(); err != nil {
		return runtime.Incarnation{}, err
	}
	return main, nil
}

type startup struct {
	session    string
	transition core.LaunchTransition
	idle       bool
	// model is the provider-reported active model, unvalidated (native
	// ClaudeObservation.model); storage keeps only a valid one.
	model *string
	// contextTokens is the documented resumed-start usage; any other shape
	// is ignored (native serde_json::Value::as_u64).
	contextTokens *uint64
}

// IsStartupHook recognizes the primary startup or resume envelope before the
// caller opens binding storage. It grants no authority.
func IsStartupHook(input []byte) bool {
	return decodeStartup(input).session != ""
}

// StartupSession is the provider session an admitted SessionStart names.
func StartupSession(input []byte) string {
	return decodeStartup(input).session
}

// IndependentStartup decodes the same-key startup fields used by an ownerless hook.
func IndependentStartup(input []byte) (string, *string) {
	event := decodeStartup(input)
	if event.transition != core.LaunchTransitionStarted {
		return "", nil
	}
	return event.session, event.model
}

// StartupModel is the model a SessionStart of any source reports.
func StartupModel(input []byte) *string { return decodeStartup(input).model }

func decodeStartup(input []byte) startup {
	if len(input) > hookInputLimit || !utf8.Valid(input) {
		return startup{}
	}
	var event struct {
		Name    string          `json:"hook_event_name"`
		Session string          `json:"session_id"`
		Source  string          `json:"source"`
		Model   *string         `json:"model"`
		Tokens  json.RawMessage `json:"context_tokens"`
		Prompt  json.RawMessage `json:"prompt_id"`
		Agent   json.RawMessage `json:"agent_id"`
	}
	if json.Unmarshal(input, &event) != nil || event.Name != "SessionStart" || event.Agent != nil ||
		len(event.Session) > 256 || strings.TrimSpace(event.Session) == "" || strings.ContainsFunc(event.Session, unicode.IsControl) {
		return startup{}
	}
	var transition core.LaunchTransition
	switch event.Source {
	case "startup":
		transition = core.LaunchTransitionStarted
	case "resume":
		transition = core.LaunchTransitionResumed
	case "compact":
		transition = core.LaunchTransitionCompacted
	case "clear":
		transition = core.LaunchTransitionCleared
	case "fork":
		transition = core.LaunchTransitionForked
	default:
		return startup{}
	}
	// Native decode_hook: only a startup or resume start is startup-ready.
	ready := (transition == core.LaunchTransitionStarted || transition == core.LaunchTransitionResumed) && event.Prompt == nil
	result := startup{session: event.Session, transition: transition, idle: ready, model: event.Model}
	var tokens uint64
	if event.Tokens != nil && json.Unmarshal(event.Tokens, &tokens) == nil {
		result.contextTokens = &tokens
	}
	return result
}

func recordedIncarnation(value *core.ProcessIncarnation) runtime.Incarnation {
	if value == nil || value.PID > math.MaxInt32 {
		return runtime.Incarnation{}
	}
	return runtime.Incarnation{PID: int(value.PID), Start: value.StartIdentity}
}

func proveAdmittedHook(ctx context.Context, session string, capture StartupCapture, observer readinessObserver,
	hookPID int, reportedPID string, hasReportedPID bool,
) (core.ProcessIncarnation, error) {
	recorded := capture.Binding.Session.ProviderSessionID
	if session == "" || recorded == nil || *recorded != session {
		return core.ProcessIncarnation{}, nil
	}
	return proveAdmittedRuntime(ctx, capture, observer, hookPID, reportedPID, hasReportedPID)
}

func proveAdmittedRuntime(ctx context.Context, capture StartupCapture, observer readinessObserver,
	hookPID int, reportedPID string, hasReportedPID bool,
) (core.ProcessIncarnation, error) {
	expected := admittedRuntime(capture)
	if !expected.Valid() {
		return core.ProcessIncarnation{}, nil
	}
	main, err := proveManagedHook(ctx, capture.Identity, capture.Binding, capture.Probe,
		recordedIncarnation(&capture.Owner), observer, hookPID, reportedPID, hasReportedPID)
	if err != nil || !main.Same(expected) {
		return core.ProcessIncarnation{}, err
	}
	return *capture.Binding.Session.Runtime, nil
}

func admittedRuntime(capture StartupCapture) runtime.Incarnation {
	recorded := capture.Binding.Session
	if recorded.RuntimeState != "running" || recorded.PlainProgram != nil ||
		recorded.LaunchOwner == nil || *recorded.LaunchOwner != capture.Owner {
		return runtime.Incarnation{}
	}
	return recordedIncarnation(recorded.Runtime)
}
