//go:build darwin || linux

package claude

import (
	"context"
	"encoding/json/v2"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ProveAwaitingPromptRuntime proves the same live process for a launch-owned
// prompt that may name a conversation after a lifecycle end.
func ProveAwaitingPromptRuntime(ctx context.Context, capture StartupCapture, observer runtime.Observer) (core.ProcessIncarnation, error) {
	recorded := recordedIncarnation(capture.Binding.Session.Runtime)
	if !recorded.Valid() {
		return core.ProcessIncarnation{}, nil
	}
	reported, present := os.LookupEnv("CLAUDE_PID")
	main, err := proveManagedHook(ctx, capture.Identity, capture.Binding, capture.Probe,
		recordedIncarnation(&capture.Owner), observer, os.Getpid(), reported, present)
	if err != nil || !main.Same(recorded) {
		return core.ProcessIncarnation{}, err
	}
	return *capture.Binding.Session.Runtime, nil
}

// PromptSession recognizes the main prompt envelope without retaining the
// prompt text or reading the transcript path.
func PromptSession(payload []byte) string {
	if len(payload) > hookInputLimit || !utf8.Valid(payload) {
		return ""
	}
	var event struct {
		Name    string `json:"hook_event_name"`
		Session string `json:"session_id"`
	}
	if json.Unmarshal(payload, &event) != nil || event.Name != "UserPromptSubmit" ||
		len(event.Session) > 256 || strings.TrimSpace(event.Session) == "" ||
		strings.ContainsFunc(event.Session, unicode.IsControl) {
		return ""
	}
	return event.Session
}

// PromptText is native hook_protocol::decode_prompt_text. Its absence
// still allows a verified prompt to begin a batch without input text.
func PromptText(payload []byte) *string {
	if len(payload) > hookInputLimit || !utf8.Valid(payload) {
		return nil
	}
	var event struct {
		Name string  `json:"hook_event_name"`
		Text *string `json:"prompt"`
	}
	if json.Unmarshal(payload, &event) != nil || event.Name != "UserPromptSubmit" || event.Text == nil || *event.Text == "" {
		return nil
	}
	return event.Text
}

// ProveDigestPrompt returns the exact managed prompt observation before any write.
func ProveDigestPrompt(ctx context.Context, payload []byte, capture StartupCapture, observer runtime.Observer) (*ports.DigestPromptObservation, error) {
	reportedPID, present := os.LookupEnv("CLAUDE_PID")
	return proveDigestPrompt(ctx, payload, capture, observer, os.Getpid(), reportedPID, present)
}

func proveDigestPrompt(ctx context.Context, payload []byte, capture StartupCapture, observer readinessObserver,
	hookPID int, reportedPID string, hasReportedPID bool,
) (*ports.DigestPromptObservation, error) {
	session := PromptSession(payload)
	if capture.ObservedAtMs == 0 || capture.ObservedAtMs > 9007199254740991 {
		return nil, nil
	}
	main, err := proveAdmittedHook(ctx, session, capture, observer, hookPID, reportedPID, hasReportedPID)
	if err != nil || main.PID == 0 {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &ports.DigestPromptObservation{
		Expected: capture.Binding, Owner: capture.Owner, Runtime: main,
		ProviderSession: session, ObservedAtMs: capture.ObservedAtMs,
	}, nil
}
