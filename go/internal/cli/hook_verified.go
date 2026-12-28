//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Only main events accepted by the driver can teach a session. End names
// the departing key and must never roll a successor back to its predecessor.
func hookSession(driver core.DriverName, body []byte) (string, bool) {
	// A nested agent cannot rename the main process’s session.
	if driver == core.DriverClaude || driver == core.DriverCodex {
		var fields map[string]jsontext.Value
		if json.Unmarshal(body, &fields) != nil || fields["agent_id"] != nil || fields["agent_type"] != nil {
			return "", false
		}
	}
	switch driver {
	case core.DriverClaude:
		if e, ok := claude.DecodeLifecycle(body); ok && e.Starting {
			return e.Session, true
		}
		if e, ok := claude.DecodeStop(body); ok {
			return e.Session, false
		}
		if e, ok := claude.DecodeActivity(body); ok {
			if e.Kind == ports.ClaudeIdlePrompt {
				return "", false
			}
			return e.Session, false
		}
		return claude.PromptSession(body), false
	case core.DriverCodex:
		if e, ok := codex.DecodeLifecycleHook(body); ok && e.Transition != codex.HookEnded {
			return e.Session, true
		}
		if e, ok := codex.DecodeActivityHook(body); ok {
			return e.Session, false
		}
		if e, ok := codex.DecodeIndependentPrompt(body); ok {
			return e.Session, false
		}
		if session, _, ok := codex.DecodeTurnlessStop(body); ok {
			return session, false
		}
	case core.DriverAgy:
		if e, ok := agy.DecodePreInvocation(body); ok {
			return e.Session, false
		}
		if e, ok := agy.DecodeToolActivity(body); ok {
			return e.Session, false
		}
		if e, ok := agy.DecodeStopCapture(body); ok {
			return e.Session, false
		}
		if e, ok := agy.DecodeStartup(body); ok {
			return e.Session, true
		}
	}
	return "", false
}

// learnHookSession resolves a launch hint against the pane before dispatch.
// The normal handler still proves and commits the event on a fresh snapshot.
// No caller gets launch privileges by supplying a session or stale token.
func (app *application) learnHookSession(ctx context.Context, root home.Root, provider string, body []byte,
	session string, start bool, hint hookCoordinates, scoped bool,
) (hookCoordinates, bool) {
	driver := core.DriverName(provider)
	if session == "" {
		return hint, scoped
	}
	// A start on another host than tmux has its own single-use caller and marker
	// proof. If that failed, a later turn still records the session (#8844), but
	// it only fills in what is missing: see below.
	offTmux := app.hookOffTmux(ctx, root)
	if offTmux && start {
		return hint, scoped
	}
	store := app.store
	if store == nil {
		s, err := openExistingHookStore(ctx, root)
		if err != nil || s == nil {
			return hint, scoped
		}
		defer s.Close()
		store = s
	}
	var claim callerClaim
	var probe core.EndpointProbe
	var failure *output.Failure
	if offTmux {
		claim, probe, failure, _ = app.observeVerifiedHookCaller(ctx, root)
	} else {
		claim, probe, failure, _ = app.caller.observeHookCaller(ctx)
	}
	if failure != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 || probe.Panes[0].Marker == nil {
		return hint, scoped
	}
	turnEnd := hookTurnEnd(provider, body)
	var snap *core.ResumeSnapshot
	key := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		b, err := tx.Bindings().FindByEndpoint(key)
		if err != nil || b == nil {
			return err
		}
		// A late Stop can come from the same live process. Do not displace
		// a positively attributed turn or accept contradictory transcript
		// evidence. Missing activity can still be repaired on a turn end.
		if turnEnd && b.Session.RuntimeState == "running" && b.Session.ProviderSessionID != nil && *b.Session.ProviderSessionID != session {
			previous := *b.Session.ProviderSessionID
			if namesPreviousTranscript(body, previous) {
				return nil
			}
			display, err := tx.Bindings().ReadRuntimeDisplay(b.IdentityID)
			if err != nil {
				return err
			}
			if display != nil && display.Driver == driver && display.Session == previous && display.Activity != nil &&
				display.Activity.Session == previous && b.Session.Runtime != nil && display.Activity.Runtime == *b.Session.Runtime {
				return nil
			}
		}
		snap, err = tx.Bindings().ReadResume(b.IdentityID)
		return err
	})
	if err != nil || snap == nil || snap.PriorBinding == nil {
		return hint, scoped
	}
	b := snap.PriorBinding
	status, pane := core.EvaluateBinding(snap.Identity, b, probe)
	if status != core.BindingActive || pane == nil || pane.Incarnation == nil || b.EndpointKey() != key || b.Session.PlainProgram != nil {
		return hint, scoped
	}
	state := b.Session
	if offTmux && (state.ProviderSessionID != nil || snap.Selected != nil && snap.Selected.ProviderSession == session) {
		// Recorded or remembered already. The event's own handler decides
		// whether another session or a runtime may take its place.
		return hint, scoped
	}
	owner := state.LaunchOwner
	exact := state.ProviderSessionID != nil && *state.ProviderSessionID == session && state.RuntimeState == "running" && snap.Selected != nil && snap.Selected.Driver == driver && snap.Selected.ProviderSession == session
	aligned := !scoped && owner == nil || scoped && owner != nil && hint.BindingID == b.ID && hint.IdentityID == b.IdentityID && hint.Owner == *owner
	// The first SessionStart has its own staging protocol across AdmitLaunch.
	// An independent lifecycle already waiting for the matching start
	// must preserve the preceding clear/resume transition.
	firstStart := start && (state.ProviderSessionID == nil || owner == nil && state.RuntimeState == "unknown")
	if aligned && (exact && owner != nil || firstStart || owner == nil && state.Runtime == nil && snap.Selected == nil) {
		return hint, scoped
	}
	observer := runtime.Observer{Process: process.Runner{}}
	main, err := observer.MainInPane(ctx, os.Getpid(), int(pane.PID), provider)
	if err != nil || !main.Valid() || driver == core.DriverClaude && !claudeHookPIDMatches(app.caller.lookup, main.PID) {
		return hint, scoped
	}
	incarnation := core.ProcessIncarnation{PID: uint64(main.PID), StartIdentity: main.Start}
	if driver == core.DriverCodex {
		host, err := observer.ObserveCodexDigestHost(ctx, os.Getpid())
		if err != nil || host.Kind != runtime.CodexDigestHostIndependent || host.PID != main.PID {
			return hint, scoped
		}
	}
	if owner != nil {
		// A competing owner on this very binding cannot use our admission.
		if scoped && hint.BindingID == b.ID && !aligned {
			return hint, scoped
		}
		if state.Runtime == nil || *state.Runtime != incarnation || !proveHookOwner(ctx, observer, *owner, main, int(pane.PID)) {
			return hint, scoped
		}
	} else if state.Runtime != nil && *state.Runtime != incarnation && storedRuntimeLiveness(ctx, *state.Runtime) != livenessGone {
		return hint, scoped
	}
	if owner == nil && start && (state.Runtime == nil || *state.Runtime != incarnation) && !scoped {
		// Independent process replacement is already owned by startup.
		return hint, scoped
	}
	if !exact || state.Runtime == nil || *state.Runtime != incarnation {
		if owner == nil {
			candidate := *b
			candidate.Session.Runtime = &incarnation
			candidate.Session.RuntimeState = "running"
			live, err := observer.ProveBoundMain(ctx, snap.Identity, candidate, probe)
			if err != nil || live.Name != provider || !live.Incarnation.Same(main) {
				return hint, scoped
			}
		}
		event := ports.InitialSessionAdoption{Expected: *b, Fence: snap.Fence, Driver: driver, Runtime: incarnation, ProviderSession: session, ObservedAtMs: hookNowMs()}
		learned, err := commitVerifiedHookSession(ctx, store, event)
		if err != nil || !learned {
			return hint, scoped
		}
	}
	if owner != nil {
		return hookCoordinates{BindingID: b.ID, IdentityID: b.IdentityID, Owner: *owner, StartupInput: aligned && hint.StartupInput}, true
	}
	if scoped {
		lookup := app.caller.lookup
		app.caller.lookup = func(name string) (string, bool) {
			if name == "TMT_LAUNCH_OBSERVATION" || name == "TMT_GO_HOOK_LAUNCH" {
				return "", false
			}
			return lookup(name)
		}
	}
	return hookCoordinates{}, false
}

// After SessionEnd the binding must be running again before a resume can
// pass lifecycle admission. Both transactions draw on the same work deadline.
// The event itself is refused while its session is not known, and a prompt or a
// start has no second chance, so this waits for another writer as long as it can.
func commitVerifiedHookSession(ctx context.Context, store ports.Store, event ports.InitialSessionAdoption) (bool, error) {
	ctx = storage.WithHookWriterReserve(ctx, hookCommitReserve)
	var learned bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		learned, err = tx.Bindings().LearnVerifiedSession(event)
		return err
	})
	return learned, err
}

func proveHookOwner(ctx context.Context, observer runtime.Observer, owner core.ProcessIncarnation, child runtime.Incarnation, panePID int) bool {
	if !validHookIncarnation(owner) || owner.PID == uint64(child.PID) {
		return false
	}
	inTree, err := observer.InProcessTree(ctx, child.PID, int(owner.PID), panePID)
	if err != nil || !inTree {
		return false
	}
	liveOwner, err := observer.Observe(ctx, int(owner.PID))
	if err != nil || liveOwner.Match(runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}) != runtime.Alive {
		return false
	}
	fresh, err := observer.Observe(ctx, child.PID)
	return err == nil && fresh.Match(child) == runtime.Alive
}

// Compare only the reported locator. Learning must never open a transcript
// or treat the name as proof that its caller owns a session.
func namesPreviousTranscript(body []byte, previous string) bool {
	var fields struct {
		Transcript    string `json:"transcript_path"`
		AgyTranscript string `json:"transcriptPath"`
	}
	if json.Unmarshal(body, &fields) != nil {
		return false
	}
	for _, path := range []string{fields.Transcript, fields.AgyTranscript} {
		if path == "" {
			continue
		}
		base := filepath.Base(path)
		if base == previous+".jsonl" || strings.HasSuffix(base, "-"+previous+".jsonl") || strings.Contains(path, "/brain/"+previous+"/") {
			return true
		}
	}
	return false
}
