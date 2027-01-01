//go:build darwin || linux

package cli

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/exthooks"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Agy children share the main PID and can omit parentConversationId. Use
// the same positive child evidence as caller discovery before any learning,
// prompt dispatch or Stop capture. An absent index says nothing about role.
func (app application) indexedAgyChild(ctx context.Context, session string) bool {
	if session == "" {
		return false
	}
	candidate := callerSessionCandidate{harness: core.DriverAgy, session: core.CallerSession{Session: session}}
	deadline, _ := ctx.Deadline()
	return verifyCallerSessionProof(ctx, candidate, app.caller.lookup, deadline) == string(core.CallerSessionNotRoot)
}

func (app application) runAgyHook(ctx context.Context, root home.Root, body []byte, launch *hookCoordinates, activityOnly bool) (report output.Report) {
	// Native Agy always returns a provider object when no context was produced.
	defer func() {
		if plain, ok := report.(hookReport); ok && plain.context == "" {
			report = hookReport{context: "{}"}
		}
	}()
	if launch != nil {
		app.recordAgyInputStage(ctx, root, *launch, body)
	}
	stop, isStop := agy.DecodeStopCapture(body)
	var prompt agy.PreInvocation
	var tool agy.ToolActivity
	var isPrompt, isTool bool
	var startup agy.Startup
	if !isStop {
		prompt, isPrompt = agy.DecodePreInvocation(body)
		if !isPrompt {
			tool, isTool = agy.DecodeToolActivity(body)
			if !isTool {
				var ok bool
				startup, ok = agy.DecodeStartup(body)
				if !ok {
					// Native observe: an activity event without decodable
					// activity stops quietly; any other payload no decoder
					// accepts is the hook's Err.
					name := agy.HookEventName(body)
					activity := name == "PreToolUse" || name == "PostToolUse"
					if launch != nil {
						recordUndecodedAgyEvent(ctx, root, *launch, name, activity)
					}
					if !activity {
						return app.hookFailed("agy", body, false)
					}
					return hookReport{}
				}
				if startup.Transition != agy.StartupStarted {
					return hookReport{}
				}
			}
		}
	}
	// Like native observe_activity_event, this shortcut only rules out
	// completion when there is no sole matching Waiting provider session.
	if isTool && tool.Form == nil && !storage.HasWaitingAgyToolSession(ctx, root, tool.Session) {
		if launch != nil && proveAgyCallbackOwner(ctx, launch.Owner) {
			recordAgyToolNotWaiting(ctx, root, *launch, tool.Session)
		}
		return hookReport{}
	}
	if isStop && activityOnly && agy.HasSetupStopObserver() {
		if launch != nil {
			app.recordAgyStopNote(ctx, root, *launch, stop.Named, "observer_owns_stop")
		}
		return hookReport{}
	}
	independentStart := launch == nil && !isPrompt && !isStop && !isTool
	independentActivity := launch == nil && (isPrompt || isTool || isStop)
	managedStop := launch != nil && isStop && !stop.Interrupted && !activityOnly
	// A managed callback may come from an approved external pane too; its
	// launch scope still proves the exact owner downstream.
	caller, probe, failure := app.observeAgyCaller(ctx, root, independentStart, independentActivity || launch != nil, launch == nil)
	if failure != nil {
		if launch != nil && (managedStop || isPrompt) && caller.unobservedTmux &&
			proveAgyCallbackOwner(ctx, launch.Owner) {
			if managedStop {
				app.recordAgyStopNote(ctx, root, *launch, stop.Named, "unbound_session")
			} else {
				recordAgyMainEventNote(ctx, root, *launch, true)
			}
		}
		return hookReport{}
	}
	independentPTY := launch == nil && probe.Server.Host == "pty"
	store, opened := app.store.(agyPromptStore)
	if !opened {
		current, err := openExistingHookStore(ctx, root)
		if err != nil || current == nil {
			return hookReport{}
		}
		defer current.Close()
		store = current
	}
	if !isStop {
		app.drainProviderSnapshot(ctx, root, store)
	}

	endpoint := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: caller.pane.PaneID}
	target, identity, err := readAgyHookTarget(ctx, store, endpoint)
	if err != nil {
		return app.agyCallerReadFailure(ctx, root, body, launch, isPrompt, err)
	}
	observer := runtime.Observer{Process: process.Runner{}}
	callerPID := os.Getpid()
	if target == nil && launch != nil && (managedStop || isPrompt) {
		var pane core.ProcessIncarnation
		if probe.Server.Host == "pty" && caller.member != nil {
			// Native's recorded host lookup must succeed even when no
			// binding exists at the verified supervisor and socket.
			recorded, err := storage.ReadExternalDiscovery(ctx, root, probe.Server)
			if err != nil || recorded.ServerID == nil || *recorded.ServerID != probe.Server.ID {
				return hookReport{}
			}
			pane = caller.member.Program
		} else if observed := bindingPane(probe, caller.pane); observed != nil {
			pane = core.ProcessIncarnation{PID: observed.PID, StartIdentity: *observed.Incarnation}
		}
		if proveAgyUnboundCaller(ctx, observer, launch.Owner, pane, callerPID) {
			if managedStop {
				app.recordAgyStopNote(ctx, root, *launch, stop.Named, "unbound_session")
			} else {
				recordAgyMainEventNote(ctx, root, *launch, true)
			}
		}
		return hookReport{}
	}
	var original runtime.Incarnation
	if target == nil && independentStart {
		pane := bindingPane(probe, caller.pane)
		if (caller.member != nil || caller.external != nil) && len(probe.Panes) == 1 {
			pane = &probe.Panes[0]
		}
		if pane == nil || pane.Marker != nil {
			return hookReport{}
		}
		original, err = observer.MainInPane(ctx, callerPID, int(pane.PID), "agy")
		if err != nil || !original.Valid() {
			return hookReport{}
		}
		bound := app.bindRememberedStart(ctx, root, store, rememberedHookCaller{caller.callerClaim, caller.member, caller.external}, probe, *pane, core.DriverAgy, startup.Session)
		if bound == nil {
			text := unboundContextHint + "\n"
			return hookReport{context: encodeAgyContext("systemMessage", map[string]string{"systemMessage": text}, text)}
		}
		probe = *bound
		target, identity, err = readAgyHookTarget(ctx, store, endpoint)
	}
	if err != nil || target == nil || identity == nil {
		return hookReport{}
	}
	binding := target.Binding
	// The approved external caller pins the live pane start against its
	// ancestry. Native EvaluateBinding allows a missing recorded start there.
	state, pane := core.EvaluateBinding(*identity, &binding, probe)
	if state != core.BindingActive || pane == nil || pane.Incarnation == nil ||
		binding.PaneIncarnation == nil && caller.external == nil {
		return hookReport{}
	}
	refuse := func(session string, reason ports.StartRefusalReason) output.Report {
		recordAgyStartRefusal(ctx, store, *target, session, reason)
		return app.hookFailed("agy", body, false)
	}
	if independentPTY && !independentStart {
		session := binding.Session
		empty := session == (core.BindingSessionState{RuntimeState: "unknown"})
		switch {
		case empty:
			if isTool || isStop && stop.Interrupted {
				return hookReport{}
			}
		default:
			eventSession := prompt.Session
			if isTool {
				eventSession = tool.Session
			} else if isStop {
				eventSession = stop.Session
			}
			if session.RuntimeState != "running" || session.LaunchOwner != nil || session.PlainProgram != nil ||
				session.Runtime == nil || session.ProviderSessionID == nil || *session.ProviderSessionID != eventSession {
				return hookReport{}
			}
		}
	}
	proved, err := observer.MainInPane(ctx, callerPID, int(binding.PanePID), "agy")
	if err != nil || !proved.Valid() {
		if independentStart && binding.Session.PlainProgram == nil && (!independentPTY || binding.Session.Runtime == nil) {
			return refuse(startup.Session, ports.StartRefusalProcessUnverified)
		}
		if launch == nil && isPrompt {
			return app.hookFailed("agy", body, false)
		}
		return hookReport{}
	}
	if original.Valid() && !proved.Same(original) {
		return hookReport{}
	}
	allowPaneProcess := independentStart || launch == nil &&
		(isPrompt || isStop || isTool && (independentPTY || caller.external != nil))
	if uint64(proved.PID) == binding.PanePID &&
		(!allowPaneProcess || proved.Start != *pane.Incarnation) {
		return hookReport{}
	}
	if !independentStart {
		current, err := observer.MainInPane(ctx, proved.PID, int(binding.PanePID), "agy")
		if err != nil || !current.Same(proved) {
			if launch == nil && isPrompt {
				return app.hookFailed("agy", body, false)
			}
			return hookReport{}
		}
	}
	incarnation := core.ProcessIncarnation{PID: uint64(proved.PID), StartIdentity: proved.Start}
	if independentPTY {
		session := binding.Session
		if independentStart {
			session.StartRefusal = nil
			empty := session == (core.BindingSessionState{RuntimeState: "unknown"})
			if !empty && (session.Runtime == nil || *session.Runtime == incarnation &&
				!binding.MatchesSessionlessPlainRuntime(incarnation) &&
				(session.LaunchOwner != nil || session.PlainProgram != nil || session.ProviderSessionID == nil)) {
				return hookReport{}
			}
		} else if session.Runtime != nil && *session.Runtime != incarnation {
			return hookReport{}
		}
	}
	if independentActivity && caller.externalLocators {
		session := binding.Session
		eventSession := prompt.Session
		if isTool {
			eventSession = tool.Session
		} else if isStop {
			eventSession = stop.Session
		}
		// Native observe_bound_main_event_with never compares launch_owner:
		// an unscoped callback is admitted on the exact runtime and session
		// whether or not the launch owner is retained.
		if session.RuntimeState != "running" || session.PlainProgram != nil ||
			session.Runtime == nil || *session.Runtime != incarnation ||
			session.ProviderSessionID == nil || *session.ProviderSessionID != eventSession {
			return hookReport{}
		}
		if isPrompt {
			return publishAgyPrompt(ctx, root, store, *target, probe, nil, incarnation, prompt)
		}
		if isStop {
			app.captureAgyStop(ctx, root, store, *target, nil, incarnation, stop, activityOnly)
		} else {
			recordAgyToolActivity(ctx, store, *target, nil, incarnation, tool)
		}
		return hookReport{}
	}
	var owner *core.ProcessIncarnation
	if launch != nil {
		if launch.IdentityID != binding.IdentityID || launch.BindingID != binding.ID ||
			!proveHookOwner(ctx, observer, launch.Owner, proved, int(binding.PanePID)) {
			return hookReport{}
		}
		owner = &launch.Owner
	}
	if isStop {
		if managedAgySessionMismatch(binding.Session, owner, incarnation, stop.Session) {
			// Native observe_turn reports NotCurrent before reading usage
			// or capturing a final for a different provider session.
			app.recordAgyStopNote(ctx, root, *launch, stop.Named, "not_current")
			return hookReport{}
		}
		switch {
		case owner != nil && hookAwaitingNextSession(binding.Session):
			target = continueAgyHookSession(ctx, store, *target, probe, *owner, incarnation, stop.Session)
		case owner == nil && !stop.Interrupted && binding.Session == (core.BindingSessionState{RuntimeState: "unknown"}):
			target = adoptAgySession(ctx, store, *target, incarnation, stop.Session)
		}
		if target == nil {
			return hookReport{}
		}
		app.captureAgyStop(ctx, root, store, *target, owner, incarnation, stop, activityOnly)
		return hookReport{}
	}
	if owner != nil && (isPrompt || isTool) && hookAwaitingNextSession(binding.Session) {
		session := prompt.Session
		if isTool {
			session = tool.Session
		}
		target = continueAgyHookSession(promptWriter(ctx), store, *target, probe, *owner, incarnation, session)
		if target == nil {
			return hookReport{}
		}
		binding = target.Binding
	}
	if isPrompt {
		if managedAgySessionMismatch(binding.Session, owner, incarnation, prompt.Session) {
			recordAgyMainEventNote(ctx, root, *launch, false)
			return hookReport{}
		}
		if owner != nil && binding.Session.ProviderSessionID == nil {
			if prompt.Invocation != 1 {
				return hookReport{}
			}
			return startAgyPrompt(ctx, root, store, *target, probe, owner, incarnation, ports.RuntimeIncumbentUnproved, prompt)
		}
		if owner == nil && binding.Session == (core.BindingSessionState{RuntimeState: "unknown"}) {
			if adopted := adoptAgySession(ctx, store, *target, incarnation, prompt.Session); adopted != nil {
				return publishAgyPrompt(ctx, root, store, *adopted, probe, nil, incarnation, prompt)
			}
			if independentPTY {
				return hookReport{}
			}
		}
		if owner == nil && prompt.Invocation == 1 && !independentPTY {
			attempt, evidence, reason := classifyAgyStart(ctx, store, observer, *target, incarnation, prompt.Session, true)
			if reason.Valid() {
				return refuse(prompt.Session, reason)
			}
			if attempt {
				return startAgyPrompt(ctx, root, store, *target, probe, nil, incarnation, evidence, prompt)
			}
		}
		return publishAgyPrompt(ctx, root, store, *target, probe, launch, incarnation, prompt)
	}
	if isTool {
		if tool.Form != nil && managedAgySessionMismatch(binding.Session, owner, incarnation, tool.Session) {
			recordAgyMainEventNote(ctx, root, *launch, false)
			return hookReport{}
		}
		recordAgyToolActivity(ctx, store, *target, owner, incarnation, tool)
		return hookReport{}
	}
	evidence := ports.RuntimeIncumbentUnproved
	if owner == nil {
		var attempt bool
		var reason ports.StartRefusalReason
		attempt, evidence, reason = classifyAgyStart(ctx, store, observer, *target, incarnation, startup.Session, false)
		if reason.Valid() {
			return refuse(startup.Session, reason)
		}
		if !attempt {
			return hookReport{}
		}
	}
	admitted := commitAgyStartup(ctx, store, ports.AgyStartupObservation{
		Target: *target, Owner: owner, Runtime: incarnation, IncumbentEvidence: evidence,
		Session: startup.Session, Model: startup.Model, ObservedAtMs: hookNowMs(),
	})
	if !admitted || owner != nil && binding.Session.RuntimeState != "running" {
		return hookReport{}
	}
	replacedPlain := owner == nil && binding.MatchesSessionlessPlainRuntime(incarnation)
	if replacedPlain {
		owner = binding.Session.LaunchOwner
	}
	expected := core.BindingSessionState{RuntimeState: "running", Runtime: &incarnation, LaunchOwner: owner,
		ProviderSessionID: &startup.Session, LastTransition: new(string(core.LaunchTransitionStarted))}
	if replacedPlain && associateStartedPreset(ctx, store, binding, expected) != nil {
		return app.hookFailed("agy", body, false)
	}
	text, ok := hookStartContextTextWithSession(ctx, root, binding, startup.Session, probe, false, &expected)
	if !ok {
		return hookReport{}
	}
	return hookReport{context: encodeAgyContext("systemMessage", map[string]string{"systemMessage": text}, text)}
}

type agyCaller struct {
	callerClaim
	member           *pty.MemberCallerEvidence
	external         *host.ExternalHookCaller
	externalLocators bool
	unobservedTmux   bool
}

// observeAgyCaller mirrors native observed_hook_pane for a supported PTY
// callback. A mixed locator may select only a conclusively proved owner.
func (app application) observeAgyCaller(ctx context.Context, root home.Root, allowUnmarked, allowExternalActivity, requireRecorded bool) (agyCaller, core.EndpointProbe, *output.Failure) {
	if app.caller.lookup == nil {
		return agyCaller{}, core.EndpointProbe{}, identityRequired()
	}
	id, idSet := app.caller.lookup("TMT_PTY_PANE")
	socket, socketSet := app.caller.lookup("TMT_PTY_SOCKET")
	tmuxSocket, _ := app.caller.lookup("TMUX")
	tmuxPane, _ := app.caller.lookup("TMUX_PANE")
	approvals := host.ReadExternalApprovals(root)
	name, unambiguous := app.hookHostName(ctx, approvals, app.caller.ancestry)
	if !unambiguous || name != "" && (id != "" || socket != "" || !allowUnmarked && !allowExternalActivity) {
		return agyCaller{}, core.EndpointProbe{}, callerPaneMissing()
	}
	if name != "" {
		caller, probe, failure := app.observeExternalAgyCaller(ctx, root, approvals, name, tmuxSocket, tmuxPane)
		caller.externalLocators = true
		return caller, probe, failure
	}
	if !idSet && !socketSet {
		if app.caller.probe == nil {
			return agyCaller{}, core.EndpointProbe{}, identityRequired()
		}
		claim, failure, err := resolveCallerClaimDiscovery(ctx, app.caller.lookup, app.caller.discover)
		if failure != nil {
			return agyCaller{unobservedTmux: errors.Is(err, tmux.ErrCallerUnobserved)}, core.EndpointProbe{}, failure
		}
		if failure, _, _ := app.caller.checkHookClaim(ctx, claim); failure != nil {
			return agyCaller{}, core.EndpointProbe{}, failure
		}
		probe, failure := app.caller.observeHookPane(ctx, claim)
		if failure == nil && probe.Server.Host != "tmux" {
			return agyCaller{}, core.EndpointProbe{}, callerPaneMissing()
		}
		return agyCaller{callerClaim: claim}, probe, failure
	}
	if id == "" || socket == "" {
		return agyCaller{}, core.EndpointProbe{}, callerPaneMissing()
	}
	if tmuxSocket != "" || tmuxPane != "" {
		if !allowUnmarked {
			return agyCaller{}, core.EndpointProbe{}, callerPaneMissing()
		}
		claim, probe, failure := app.observeNestedAgyStartup(ctx, root, id, socket, tmuxSocket, tmuxPane, pty.ObservePane)
		return agyCaller{callerClaim: claim}, probe, failure
	}
	member, err := pty.ObserveMemberCaller(ctx, root, id, socket, os.Getpid())
	if err != nil || member == nil || member.Relaunching || member.Shell || member.Marker == nil && !allowUnmarked {
		return agyCaller{}, core.EndpointProbe{}, callerPaneMissing()
	}
	claim, probe, failure := agyPTYCallerProbe(ctx, root, pty.PaneEvidence{
		Socket: member.Socket, PaneID: member.PaneID, Supervisor: member.Supervisor,
		Pane: member.Program, Running: true, Marker: member.Marker,
	}, requireRecorded)
	return agyCaller{callerClaim: claim, member: member}, probe, failure
}

// observeNestedAgyStartup implements native host/nested.rs for a bound
// independent startup. Both hosts must answer before either can win.
func (app application) observeNestedAgyStartup(ctx context.Context, root home.Root, id, socket, tmuxSocket, tmuxPane string,
	observePTY func(context.Context, home.Root, string) (pty.PaneEvidence, error),
) (callerClaim, core.EndpointProbe, *output.Failure) {
	refused := func() (callerClaim, core.EndpointProbe, *output.Failure) {
		return callerClaim{}, core.EndpointProbe{}, callerPaneMissing()
	}
	claim, ok := parseCallerClaim(tmuxSocket, tmuxPane)
	if !ok || app.caller.discover == nil || app.caller.probe == nil ||
		socket != filepath.Join(root.Dir, "pty", id+".sock") {
		return refused()
	}
	discovery, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	observer := runtime.Observer{Process: app.caller.ancestry}
	chain, err := observer.PinnedCallerAncestry(discovery, os.Getpid())
	if err != nil {
		return refused()
	}
	builtin, err := observePTY(discovery, root, id)
	if err != nil {
		return refused()
	}
	claim, ok = app.pinNestedAgyTmux(discovery, claim)
	if !ok {
		return refused()
	}
	ptyWins, depth, ok := nestedAgyPaneOwner(chain, builtin.Pane, claim.process)
	if !ok || !recheckAgyAncestryPrefix(discovery, observer, chain[:depth+1]) {
		return refused()
	}
	if ptyWins {
		fresh, err := observePTY(ctx, root, id)
		if err != nil || !fresh.Running || fresh.Socket != builtin.Socket || fresh.Pane != builtin.Pane ||
			fresh.Supervisor != builtin.Supervisor || fresh.Marker == nil {
			return refused()
		}
		return agyPTYCallerProbe(ctx, root, fresh, true)
	}
	return app.probeNestedAgyTmux(ctx, claim)
}

// observeExternalAgyCaller is observeExternalHookCaller packed as an Agy
// caller.
func (app application) observeExternalAgyCaller(ctx context.Context, root home.Root, approvals host.ExternalApprovals,
	name, tmuxSocket, tmuxPane string,
) (agyCaller, core.EndpointProbe, *output.Failure) {
	claim, external, probe, failure := app.observeExternalHookCaller(ctx, root, approvals, name, tmuxSocket, tmuxPane)
	return agyCaller{callerClaim: claim, external: external}, probe, failure
}

func (app application) pinNestedAgyTmux(ctx context.Context, claim callerClaim) (callerClaim, bool) {
	tmux, err := app.caller.discover(ctx, claim.pane.Server, claim.serverPID, claim.pane.PaneID, os.Getpid())
	if err != nil || tmux.Pane != claim.pane || tmux.Server.Host != "tmux" ||
		tmux.Server.Socket != claim.pane.Server || tmux.Server.PID != claim.serverPID ||
		tmux.Process.PID == 0 || tmux.Process.StartIdentity == "" {
		return callerClaim{}, false
	}
	claim.server, claim.process = tmux.Server, tmux.Process
	return claim, true
}

func recheckAgyAncestryPrefix(ctx context.Context, observer runtime.Observer, chain []runtime.Incarnation) bool {
	prefix := make([]int, len(chain))
	for i, link := range chain {
		prefix[i] = link.PID
	}
	fresh, err := observer.ObserveStarts(ctx, prefix)
	if err != nil || ctx.Err() != nil {
		return false
	}
	for _, link := range chain {
		if !fresh[link.PID].Same(link) {
			return false
		}
	}
	return true
}

func (app application) probeNestedAgyTmux(ctx context.Context, claim callerClaim) (callerClaim, core.EndpointProbe, *output.Failure) {
	probe, err := app.caller.probe(ctx, claim.pane)
	pane := bindingPane(probe, claim.pane)
	if err != nil || ctx.Err() != nil || !claim.matchesProbe(probe) || !core.ValidUUID(probe.Server.ID) ||
		pane == nil || pane.Marker == nil {
		return callerClaim{}, core.EndpointProbe{}, callerPaneMissing()
	}
	return claim, probe, nil
}

// A valid pane off the chain is conclusively absent. The same PID with
// a different start, or the two hosts naming one process, is inconclusive.
func nestedAgyPaneOwner(chain []runtime.Incarnation, otherPane, tmuxPane core.ProcessIncarnation) (otherWins bool, depth int, ok bool) {
	otherDepth, tmuxDepth := -1, -1
	for i, link := range chain {
		if uint64(link.PID) == otherPane.PID {
			if link.Start != otherPane.StartIdentity {
				return false, 0, false
			}
			otherDepth = i
		}
		if uint64(link.PID) == tmuxPane.PID {
			if link.Start != tmuxPane.StartIdentity {
				return false, 0, false
			}
			tmuxDepth = i
		}
	}
	switch {
	case otherDepth == tmuxDepth:
		return false, 0, false
	case otherDepth >= 0 && (tmuxDepth < 0 || otherDepth < tmuxDepth):
		return true, otherDepth, true
	default:
		return false, tmuxDepth, true
	}
}

func agyPTYCallerProbe(ctx context.Context, root home.Root, pane pty.PaneEvidence, requireRecorded bool) (callerClaim, core.EndpointProbe, *output.Failure) {
	server := core.ServerEvidence{Host: "pty", Socket: pane.Socket,
		PID: pane.Supervisor.PID, StartTime: pane.Supervisor.StartIdentity}
	if marker := pane.Marker; marker != nil {
		if marker.PanePID != pane.Pane.PID || !core.ValidUUID(marker.ServerID) {
			return callerClaim{}, core.EndpointProbe{}, callerPaneMissing()
		}
		server.ID = marker.ServerID
	}
	if requireRecorded {
		// Native host/pty.rs::resolve uses the recorded supervisor UUID
		// even when the marker already advertises one.
		discovery, err := storage.ReadExternalDiscovery(ctx, root, server)
		if err != nil || discovery.ServerID == nil || !core.ValidUUID(*discovery.ServerID) ||
			server.ID != "" && server.ID != *discovery.ServerID {
			return callerClaim{}, core.EndpointProbe{}, callerPaneMissing()
		}
		server.ID = *discovery.ServerID
	}
	claim := callerClaim{pane: ports.PaneRef{Server: pane.Socket, PaneID: pane.PaneID}}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: pane.PaneID, PID: pane.Pane.PID, Incarnation: &pane.Pane.StartIdentity, Marker: pane.Marker,
	}}}
	return claim, probe, nil
}

func hookAwaitingNextSession(state core.BindingSessionState) bool {
	if state.RuntimeState != "unknown" || state.Runtime == nil || state.LastTransition == nil {
		return false
	}
	switch *state.LastTransition {
	case "cleared", "resumed", "ended":
		return true
	default:
		return false
	}
}

func continueAgyHookSession(ctx context.Context, store ports.Store, target ports.AgyHookTarget, probe core.EndpointProbe,
	owner, runtime core.ProcessIncarnation, session string,
) *ports.AgyHookTarget {
	expected, changed, err := commitAgyHookContinuation(ctx, store, target, owner, runtime, session)
	if err != nil || !changed {
		return nil
	}
	fresh, identity, err := readAgyHookTarget(ctx, store, expected.EndpointKey())
	if err != nil || fresh == nil || identity == nil || !reflect.DeepEqual(fresh.Binding, expected) {
		return nil
	}
	if state, _ := core.EvaluateBinding(*identity, &fresh.Binding, probe); state != core.BindingActive {
		return nil
	}
	return fresh
}

func commitAgyHookContinuation(ctx context.Context, store ports.Store, target ports.AgyHookTarget,
	owner, runtime core.ProcessIncarnation, session string,
) (core.Binding, bool, error) {
	var changed bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		changed, err = tx.Bindings().ContinueAgySession(ports.AgySessionContinuation{
			Target: target, Owner: owner, Runtime: runtime, Session: session, ObservedAtMs: hookNowMs(),
		})
		return err
	})
	if err != nil || !changed {
		return core.Binding{}, changed, err
	}
	noteHookWorkspace(ctx, target.Binding.Server)
	expected := target.Binding
	expected.Session.RuntimeState = "running"
	expected.Session.ProviderSessionID = &session
	expected.Session.PlainProgram, expected.Session.StartRefusal = nil, nil
	return expected, true, nil
}

// classifyAgyStart mirrors refused_start for the supported independent
// lifecycle paths. A failed or out-of-scope attempt is not a native refusal.
func classifyAgyStart(ctx context.Context, store ports.Store, observer runtime.Observer, target ports.AgyHookTarget,
	candidate core.ProcessIncarnation, session string, firstPrompt bool,
) (attempt bool, evidence ports.RuntimeIncumbentEvidence, reason ports.StartRefusalReason) {
	binding := target.Binding
	old := binding.Session
	plain := old.PlainProgram != nil
	samePlain := !firstPrompt && binding.MatchesSessionlessPlainRuntime(candidate)
	plainExecPrompt := firstPrompt && binding.Server.Host == "tmux" && old.RuntimeState == "running" &&
		old.LaunchOwner == nil && candidate.PID == binding.PanePID && binding.MatchesSessionlessPlainRuntime(candidate)
	if plain && !plainExecPrompt && (firstPrompt || old.Runtime == nil || *old.Runtime == candidate && !samePlain) {
		return
	}
	var preferences *core.ResumeSnapshot
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		current, err := repo.ReadAgyHookTarget(binding.EndpointKey())
		if err != nil || current == nil || !reflect.DeepEqual(*current, target) {
			return err
		}
		preferences, err = repo.ReadResume(binding.IdentityID)
		return err
	})
	if err != nil || preferences == nil {
		return
	}
	remembered := preferences.Selected
	if firstPrompt && (remembered == nil || remembered.Driver != core.DriverAgy || remembered.ProviderSession != session) {
		return
	}
	if plainExecPrompt {
		// Native tries the Resumed lifecycle fallback for the remembered
		// first prompt, but the plain runtime has no owner to name a session.
		return false, evidence, ports.StartRefusalAdmissionRefused
	}
	sameProcess := old.Runtime != nil && *old.Runtime == candidate
	if firstPrompt && sameProcess && old.RuntimeState == "running" &&
		old.ProviderSessionID != nil && *old.ProviderSessionID == session {
		return // This prompt goes through ordinary activity, not lifecycle.
	}
	if old.Runtime != nil && !sameProcess && validHookIncarnation(*old.Runtime) {
		expected := runtime.Incarnation{PID: int(old.Runtime.PID), Start: old.Runtime.StartIdentity}
		observed, err := observer.Observe(ctx, expected.PID)
		if err != nil {
			return
		}
		// Observe folds unreaped zombies into Gone, like native
		// observe_runtime_process for recorded incumbents.
		switch observed.Match(expected) {
		case runtime.Gone:
			evidence = ports.RuntimeIncumbentGone
		case runtime.Alive:
			evidence = ports.RuntimeIncumbentAlive
		}
	}
	recorded := preferences.PreferredDriver
	if remembered != nil {
		recorded = &remembered.Driver
	}
	if !plain && recorded != nil && *recorded != core.DriverAgy {
		return false, evidence, ports.StartRefusalDriverMismatch
	}
	samePTYStart := binding.Server.Host == "pty" && sameProcess && !firstPrompt && !samePlain
	if samePTYStart && (old.LaunchOwner != nil || old.ProviderSessionID == nil || remembered == nil ||
		remembered.Mode != "default" || remembered.ProviderSession != *old.ProviderSessionID) {
		return
	}
	// Native refused_start reaches the pane-process check only for a new
	// runtime. Here the admitted same-process exception is scoped to PTY.
	if candidate.PID == binding.PanePID && !samePlain && !samePTYStart && (!firstPrompt || !sameProcess) {
		return false, evidence, ports.StartRefusalPaneProcess
	}
	if sameProcess {
		if old.RuntimeState == "ended" {
			return false, evidence, ports.StartRefusalAdmissionRefused
		}
		if samePlain {
			return true, evidence, ""
		}
		if old.LaunchOwner != nil || old.ProviderSessionID == nil || remembered == nil || remembered.Mode != "default" {
			return
		}
		if !firstPrompt && remembered.ProviderSession != *old.ProviderSessionID {
			return
		}
		unknown := old.RuntimeState == "unknown"
		turnover := unknown && old.LastTransition != nil && (*old.LastTransition == "ended" ||
			firstPrompt && *old.LastTransition == "resumed")
		if *old.ProviderSessionID != session && !turnover {
			return false, evidence, ports.StartRefusalAdmissionRefused
		}
		return true, evidence, ""
	}
	ended := old.LastTransition != nil && *old.LastTransition == "ended"
	if !plain && old.Runtime != nil {
		if evidence == ports.RuntimeIncumbentUnproved {
			return false, evidence, ports.StartRefusalPreviousUnknown
		}
		if evidence == ports.RuntimeIncumbentAlive && !ended && old.RuntimeState != "ended" {
			return false, evidence, ports.StartRefusalPreviousLive
		}
	}
	// Native rechecks the movable candidate after inspecting the incumbent.
	current, err := observer.MainInPane(ctx, int(candidate.PID), int(binding.PanePID), "agy")
	if err != nil || (core.ProcessIncarnation{PID: uint64(current.PID), StartIdentity: current.Start}) != candidate {
		return false, evidence, ports.StartRefusalProcessUnverified
	}
	if old.Runtime != nil && (evidence == ports.RuntimeIncumbentUnproved ||
		evidence == ports.RuntimeIncumbentAlive && !ended) {
		return false, evidence, ports.StartRefusalAdmissionRefused
	}
	if remembered != nil && remembered.Driver == core.DriverAgy && remembered.Mode != "default" {
		return
	}
	return true, evidence, ""
}

func recordAgyStartRefusal(ctx context.Context, store ports.Store, target ports.AgyHookTarget, session string, reason ports.StartRefusalReason) {
	_ = hookCommit(ctx, store, func(tx ports.StoreTx) error {
		_, err := tx.Bindings().RecordAgyStartRefusal(ports.AgyStartRefusalObservation{
			Target: target, Session: session, Reason: reason, ObservedAtMs: hookNowMs(),
		})
		return err
	})
}

func commitAgyStartup(ctx context.Context, store ports.Store, event ports.AgyStartupObservation) bool {
	// A flusher or talk settlement can still hold the WAL writer; wait only
	// within the remaining work budget less the commit reserve.
	ctx = storage.WithHookWriterReserve(ctx, hookCommitReserve)
	var admitted bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		admitted, err = tx.Bindings().ObserveAgyStartup(event)
		return oweStartText(tx, event.Target.Binding.ID, event.Runtime, admitted && !event.InitialAdoption, err)
	})
	if err == nil && admitted {
		noteHookWorkspace(ctx, event.Target.Binding.Server)
	}
	return err == nil && admitted
}

// Native observe_bound_main_event_with admits the session as Resumed, then
// commits the prompt against the new snapshot in a separate transaction.
func startAgyPrompt(ctx context.Context, root home.Root, store agyPromptStore, target ports.AgyHookTarget,
	probe core.EndpointProbe, owner *core.ProcessIncarnation, runtime core.ProcessIncarnation,
	evidence ports.RuntimeIncumbentEvidence, event agy.PreInvocation,
) output.Report {
	if !commitAgyStartup(ctx, store, ports.AgyStartupObservation{
		Target: target, Owner: owner, Runtime: runtime, FirstPreInvocation: true, IncumbentEvidence: evidence,
		Session: event.Session, Model: event.Model, ObservedAtMs: hookNowMs(),
	}) {
		return hookReport{}
	}
	binding := target.Binding
	expected := binding.Session
	if owner == nil {
		expected.RuntimeState = "running"
		expected.Runtime = &runtime
		expected.LaunchOwner = nil
	}
	expected.ProviderSessionID = &event.Session
	expected.LastTransition = new(string(core.LaunchTransitionResumed))
	expected.StartRefusal = nil
	fresh, identity, err := readAgyHookTarget(ctx, store, binding.EndpointKey())
	if err != nil || fresh == nil || identity == nil || fresh.Binding.ID != binding.ID ||
		!reflect.DeepEqual(fresh.Binding.Session, expected) {
		return hookReport{}
	}
	if state, _ := core.EvaluateBinding(*identity, &fresh.Binding, probe); state != core.BindingActive {
		return hookReport{}
	}
	admitted, err := commitAgyPrompt(ctx, root, store, *fresh, owner, runtime, event)
	if err != nil || !admitted {
		if owner == nil {
			return hookBudgetReport{empty: "{}"}
		}
		if err != nil && ctx.Err() == nil && !errors.Is(err, errHookCommitBudget) {
			recordAgyPromptWorkerFailure(ctx, root, fresh.Binding, *owner)
		}
		return hookReport{}
	}
	text, ok := hookStartContextTextWithSession(ctx, root, fresh.Binding, event.Session, probe, false, &expected)
	if !ok {
		return hookReport{}
	}
	return hookReport{context: encodeAgyContext("systemMessage", map[string]string{"systemMessage": text}, text)}
}

func managedAgySessionMismatch(session core.BindingSessionState, owner *core.ProcessIncarnation, runtime core.ProcessIncarnation, reported string) bool {
	return owner != nil && session.RuntimeState == "running" && session.PlainProgram == nil &&
		session.LaunchOwner != nil && *session.LaunchOwner == *owner &&
		session.Runtime != nil && *session.Runtime == runtime &&
		session.ProviderSessionID != nil && *session.ProviderSessionID != "" && *session.ProviderSessionID != reported
}

// Native verified_caller proves an Agy process in the observed pane before
// returning Unbound. The retained launch gives only diagnostic authority.
func proveAgyUnboundCaller(ctx context.Context, observer runtime.Observer, owner, pane core.ProcessIncarnation, callerPID int) bool {
	if !validHookIncarnation(pane) {
		return false
	}
	panePID := int(pane.PID)
	livePane, err := observer.Observe(ctx, panePID)
	if err != nil || livePane.Match(runtime.Incarnation{PID: panePID, Start: pane.StartIdentity}) != runtime.Alive {
		return false
	}
	child, err := observer.MainInPane(ctx, callerPID, panePID, "agy")
	return err == nil && child.Valid() && child.PID != panePID && proveHookOwner(ctx, observer, owner, child, panePID)
}

// Without pane admission, prove the exact live owner on the callback's
// ancestry before giving the retained launch diagnostic authority.
func proveAgyCallbackOwner(ctx context.Context, owner core.ProcessIncarnation) bool {
	if !validHookIncarnation(owner) {
		return false
	}
	observer := runtime.Observer{Process: process.Runner{}}
	chain, err := observer.PinnedCallerAncestry(ctx, os.Getpid())
	if err != nil {
		return false
	}
	for i, link := range chain {
		if i > 0 && link.PID == int(owner.PID) && link.Start == owner.StartIdentity {
			return recheckAgyAncestryPrefix(ctx, observer, chain[:i+1]) && proveHookLearningOwner(ctx, owner)
		}
	}
	return false
}

func recordAgyToolNotWaiting(ctx context.Context, root home.Root, launch hookCoordinates, session string) {
	writer, err := openExistingHookStore(ctx, root)
	if err != nil || writer == nil {
		return
	}
	defer writer.Close()
	_, _ = writer.RecordAgyToolNotWaiting(ctx, core.HookCaptureLaunch{
		IdentityID: launch.IdentityID, BindingID: launch.BindingID, OwnerPID: launch.Owner.PID, OwnerStart: launch.Owner.StartIdentity,
	}, session)
}

// recordUndecodedAgyEvent is native provider_hook_command.rs observe for an
// event no Agy decoder accepted. An activity event (PreToolUse, PostToolUse)
// without decodable activity stops with activity_missing (Run::stopped).
// Anything else notes refused:<event>, by name only, and the failed worker
// records worker_error. Only the live launch owner's existing row changes.
func recordUndecodedAgyEvent(ctx context.Context, root home.Root, launch hookCoordinates, name string, activity bool) {
	if !proveHookLearningOwner(ctx, launch.Owner) {
		return
	}
	event := core.HookLearningEvent(name)
	coordinates := core.HookCaptureLaunch{
		IdentityID: launch.IdentityID, BindingID: launch.BindingID, OwnerPID: launch.Owner.PID, OwnerStart: launch.Owner.StartIdentity,
	}
	writer, err := openExistingHookStore(ctx, root)
	if err != nil || writer == nil {
		return
	}
	if activity {
		_, _ = writer.RecordHookNote(ctx, coordinates, core.DriverAgy, "stopped:"+event+":activity_missing")
		_ = writer.Close()
		return
	}
	_, _ = writer.RecordHookNote(ctx, coordinates, core.DriverAgy, "refused:"+event)
	_ = writer.Close()
}

// recordAgyInputStage is native execute's learning.stage(Input) before any
// observation. A turn end defers its diagnostics to the Stop capture, so it
// stages nothing. Only the live launch owner's existing row changes.
func (app application) recordAgyInputStage(ctx context.Context, root home.Root, launch hookCoordinates, body []byte) {
	name := agy.HookEventName(body)
	if hookTurnEnd("agy", body) || name == "Stop" || name == "Interrupt" || !proveHookLearningOwner(ctx, launch.Owner) {
		return
	}
	writer, shared := app.store.(*storage.Storage)
	if !shared {
		opened, err := openExistingHookStore(ctx, root)
		if err != nil || opened == nil {
			return
		}
		defer opened.Close()
		writer = opened
	}
	// The diagnostic never waits into the time a commit needs.
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-hookCommitReserve))
		defer cancel()
	}
	_, _ = writer.RecordHookInputStage(ctx, core.HookCaptureLaunch{
		IdentityID: launch.IdentityID, BindingID: launch.BindingID, OwnerPID: launch.Owner.PID, OwnerStart: launch.Owner.StartIdentity,
	}, core.DriverAgy, agyBindingRole(body))
}

// agyBindingRole is native hook_role: only a lifecycle event that no
// observer decoder claims (a SessionStart, or a resumed first invocation)
// can bind the launch.
func agyBindingRole(body []byte) bool {
	switch name := agy.HookEventName(body); name {
	case "Stop", "Interrupt", "UserPromptSubmit", "Notification", "PostToolUse", "PostToolUseFailure", "PreToolUse":
		return false
	case "SessionStart", "SessionEnd":
		return true
	}
	if _, ok := agy.DecodeStopCapture(body); ok {
		return false
	}
	_, starting := agy.DecodeStartup(body)
	if _, ok := agy.DecodePreInvocation(body); ok && !starting {
		return false
	}
	return starting
}

// Native observe_main_event and observe_bound_main_event_with note Unbound or
// NotCurrent directly. Main-event diagnostics use the ordinary hook wait.
func recordAgyMainEventNote(ctx context.Context, root home.Root, launch hookCoordinates, unbound bool) {
	if !proveHookLearningOwner(ctx, launch.Owner) {
		return
	}
	writer, err := openExistingHookStore(ctx, root)
	if err != nil || writer == nil {
		return
	}
	defer writer.Close()
	record := writer.RecordHookNotCurrent
	if unbound {
		record = writer.RecordHookUnbound
	}
	_, _ = record(ctx, core.HookCaptureLaunch{
		IdentityID: launch.IdentityID, BindingID: launch.BindingID, OwnerPID: launch.Owner.PID, OwnerStart: launch.Owner.StartIdentity,
	}, core.DriverAgy)
}

// Native observe_main_event notes a caller storage failure and returns Err.
// The note is best effort and needs the same live callback owner as an
// unbound prompt. A failed read never supplies admission authority.
func (app application) agyCallerReadFailure(ctx context.Context, root home.Root, body []byte,
	launch *hookCoordinates, isPrompt bool, err error,
) output.Report {
	if launch == nil || !isPrompt {
		return hookReport{}
	}
	refusal := digestCallerStorageRefusal(ctx, err)
	if proveAgyCallbackOwner(ctx, launch.Owner) {
		writer, err := openExistingHookStore(ctx, root)
		if err == nil && writer != nil {
			defer writer.Close()
			_, _ = writer.RecordHookNote(ctx, core.HookCaptureLaunch{
				IdentityID: launch.IdentityID, BindingID: launch.BindingID,
				OwnerPID: launch.Owner.PID, OwnerStart: launch.Owner.StartIdentity,
			}, core.DriverAgy, "digest_stop:"+string(refusal))
		}
	}
	return app.hookFailed("agy", body, refusal == "launch:deadline")
}

func recordAgyPromptWorkerFailure(ctx context.Context, root home.Root, binding core.Binding, owner core.ProcessIncarnation) {
	if !proveHookLearningOwner(ctx, owner) {
		return
	}
	writer, err := storage.OpenExistingCapture(ctx, root, 0)
	if err != nil || writer == nil {
		return
	}
	defer writer.Close()
	_, _ = writer.RecordHookWorkerFailure(ctx, core.HookCaptureLaunch{
		IdentityID: binding.IdentityID, BindingID: binding.ID, OwnerPID: owner.PID, OwnerStart: owner.StartIdentity,
	}, core.DriverAgy)
}

// Native adopt_initial_session learns coordinates before processing the
// event. A fresh snapshot fences the separate prompt or capture path.
func adoptAgySession(ctx context.Context, store ports.Store, target ports.AgyHookTarget,
	runtime core.ProcessIncarnation, session string,
) *ports.AgyHookTarget {
	if !commitAgyStartup(ctx, store, ports.AgyStartupObservation{
		Target: target, Runtime: runtime, InitialAdoption: true,
		Session: session, ObservedAtMs: hookNowMs(),
	}) {
		return nil
	}
	binding := target.Binding
	binding.Session = core.BindingSessionState{RuntimeState: "running", Runtime: &runtime,
		ProviderSessionID: &session, LastTransition: new(string(core.LaunchTransitionStarted))}
	fresh, _, err := readAgyHookTarget(ctx, store, binding.EndpointKey())
	if err != nil || fresh == nil || !reflect.DeepEqual(fresh.Binding, binding) {
		return nil
	}
	return fresh
}

// recordAgyStopNote carries a native terminal diagnostic through the same
// durable publication and unavailable-queue fallback.
func (app application) recordAgyStopNote(ctx context.Context, root home.Root, launch hookCoordinates, named bool, reason string) {
	detail := "stopped:unknown:" + reason
	if named {
		detail = "stopped:turn:Stop:" + reason
	}
	event, err := storage.PrepareHookDiagnostic(ctx, root, core.HookCaptureLearning{
		Provider: "agy",
		Launch: core.HookCaptureLaunch{
			IdentityID: launch.IdentityID, BindingID: launch.BindingID,
			OwnerPID: launch.Owner.PID, OwnerStart: launch.Owner.StartIdentity, StartupInput: launch.StartupInput,
		},
		Detail: &detail,
	})
	if err != nil {
		return
	}
	publication, err := app.publishHookCapture(ctx, root, *event)
	if publication.Status != core.HookPublicationUnpublished || !errors.Is(err, storage.ErrHookQueueUnavailable) ||
		!proveHookLearningOwner(ctx, launch.Owner) {
		return
	}
	writer, err := openExistingHookStore(ctx, root)
	if err != nil || writer == nil {
		return
	}
	defer writer.Close()
	_, _ = writer.CommitHookDiagnostic(ctx, *event, launch.Owner)
}

func (app application) captureAgyStop(ctx context.Context, root home.Root, store ports.Store,
	target ports.AgyHookTarget, owner *core.ProcessIncarnation, incarnation core.ProcessIncarnation, stop agy.StopCapture, activityOnly bool,
) {
	capture, ok := store.(ports.CaptureStore)
	if !ok {
		return
	}
	input := ports.HookCapturePreparation{
		Expected: target.Binding, CaptureSelectionFingerprint: target.CaptureSelectionFingerprint,
		Driver: "agy", Runtime: incarnation, ProviderSession: stop.Session, Model: stop.Model,
		Continuation: stop.Continuation, Interrupted: stop.Interrupted, ObservedAtMs: hookNowMs(),
	}
	if owner != nil {
		input.Owner = *owner
	}
	if !stop.Interrupted && !activityOnly {
		input.Final = stop.Final
	}
	prepared, err := capture.PrepareHookCapture(ctx, input)
	if err != nil || prepared == nil {
		return
	}
	if !input.Interrupted && !activityOnly {
		if !hookCommitAllowed(ctx) {
			return
		}
		if agy.StopUsageConsented(root) {
			input.FollowUp = core.HookCaptureFollowUp{Usage: true, Transcript: stop.Transcript}
			// Native observe_turn reads a missing final only after proving
			// the current session. Recheck the selection after provider I/O.
			var transcript agy.StopTranscript
			if input.Final == nil {
				transcript, err = agy.ReadStopTranscript(ctx, root, stop, nil)
				input.Final = transcript.Final
				if err != nil {
					return
				}
			}
			initial := prepared.Capture
			prepared, err = capture.PrepareHookCapture(ctx, input)
			if err != nil || prepared == nil {
				return
			}
			if transcript.InputStep != nil && canAwaitAgyFinal(*prepared) {
				c := prepared.Capture
				if initial == nil || initial.Batch == nil || *initial.Batch != *c.Batch {
					return
				}
				deadline, ok := ctx.Deadline()
				if !ok {
					return
				}
				var marker *agyFinalAnchor
				prepared.ID, marker = agyFinalID(prepared.ID, &agyFinalAnchor{*transcript.InputStep, min(deadline.UnixMilli()-int64(c.NowMs), (hookBudget - hookParentReserve).Milliseconds())})
				if marker == nil {
					return
				}
			}
		}
	}
	if !hookCommitAllowed(ctx) {
		return
	}
	var openDirect directCaptureOpener
	if !activityOnly && !stop.Interrupted {
		openDirect = func(ctx context.Context) (ports.CaptureStore, func() error, error) {
			writer, err := openExistingHookStore(ctx, root)
			if err != nil || writer == nil {
				return nil, nil, err
			}
			return writer, writer.Close, nil
		}
	}
	// Native observe_turn: a committed or duplicate capture names its server;
	// an unpublished one is the turn end's silent Err.
	captured, err := app.publishPreparedProviderCaptureWithFailure(ctx, root, capture, *prepared, openDirect, func(publication core.HookPublication, cause error) {
		if prepared.Capture == nil || prepared.Capture.Interrupted || prepared.Capture.Response == nil {
			return
		}
		writer, err := openExistingHookStore(ctx, root)
		if err != nil || writer == nil {
			return
		}
		defer writer.Close()
		_ = writer.RecordUnpublishedCapture(ctx, *prepared, publication, cause)
	})
	if err != nil {
		noteHookFailure(ctx)
	} else if captured {
		noteHookWorkspace(ctx, target.Binding.Server)
	}
}

func recordAgyToolActivity(ctx context.Context, store ports.Store, target ports.AgyHookTarget,
	owner *core.ProcessIncarnation, runtime core.ProcessIncarnation, event agy.ToolActivity,
) {
	kind := ports.AgyToolFinished
	if event.Form != nil {
		kind = ports.AgyApprovalPrompt
	}
	var waitingSince *uint64
	var observed bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		waitingSince, observed, err = tx.Bindings().ObserveAgyToolActivity(ports.AgyToolActivityObservation{
			Target: target, Owner: owner, Runtime: runtime, Session: event.Session, Kind: kind,
			Model: event.Model, ObservedAtMs: hookNowMs(),
		})
		return err
	})
	if err == nil && observed {
		// Native returns the binding's server with every bound main event
		// that was verified and committed or needed no change
		// (provider_hook_command.rs :2755-2758, :2910-2937): the hook's
		// workspace note. A declined write, and a finished tool with no
		// waiting period (:2484-2507), name none.
		noteHookWorkspace(ctx, target.Binding.Server)
	}
	forms, canRecord := store.(ports.ProviderFormStore)
	if err != nil || waitingSince == nil || event.Form == nil || !canRecord || !commitWindowOpen(ctx, time.Now()) {
		return
	}
	// This observation is best-effort after activity committed. Antigravity
	// has no captured client key plan, so ProviderVersion remains nil.
	binding := target.Binding
	_, _ = forms.RecordProviderForm(ctx, ports.ProviderFormObservation{
		BindingID: binding.ID, IdentityID: binding.IdentityID, Session: event.Session,
		Form: *event.Form, ToolUseID: event.ToolUseID, WaitingSinceMs: *waitingSince, OpenedAtMs: hookNowMs(),
	})
}

func readAgyHookTarget(ctx context.Context, store ports.Store, endpoint core.EndpointKey) (*ports.AgyHookTarget, *core.Identity, error) {
	var target *ports.AgyHookTarget
	var identity *core.Identity
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		target, err = tx.Bindings().ReadAgyHookTarget(endpoint)
		if err == nil && target != nil {
			identity, err = tx.Identities().FindByID(target.Binding.IdentityID)
		}
		return err
	})
	return target, identity, err
}

func encodeAgyContext(kind string, value any, text string) string {
	if text == "" || len(text) > hookContextLimit {
		return ""
	}
	payload, err := json.Marshal(map[string]any{"injectSteps": []any{
		map[string]any{kind: value},
	}})
	if err != nil {
		return ""
	}
	return string(payload)
}

// agyPromptStore is the hook's open store, which also reads the prompt context
// within its own bounded wait.
type agyPromptStore interface {
	ports.Store
	ReadAgyPromptContext(context.Context, core.EndpointKey, uint64) (*core.CallerContextSnapshot, *core.ResumeSession, error)
}

func publishAgyPrompt(ctx context.Context, root home.Root, store agyPromptStore, target ports.AgyHookTarget,
	probe core.EndpointProbe, launch *hookCoordinates, runtime core.ProcessIncarnation, event agy.PreInvocation,
) hookReport {
	binding := target.Binding
	state := binding.Session
	var owner *core.ProcessIncarnation
	if launch != nil {
		owner = &launch.Owner
	}
	// An owner-scoped prompt needs its exact owner; an unscoped one is
	// admitted with a retained owner, as native.
	if state.RuntimeState != "running" || owner != nil && !reflect.DeepEqual(state.LaunchOwner, owner) || state.PlainProgram != nil ||
		state.Runtime == nil || *state.Runtime != runtime || state.ProviderSessionID == nil || *state.ProviderSessionID != event.Session {
		return hookReport{}
	}
	snapshot, remembered, err := store.ReadAgyPromptContext(ctx, binding.EndpointKey(), hookNowMs())
	if err != nil || snapshot == nil || !reflect.DeepEqual(snapshot.Binding, binding) {
		return hookReport{}
	}
	// Native observe_bound_main_event_with refuses mismatched remembered
	// harnesses and sessions before rendering or admitting activity.
	if remembered == nil || remembered.Driver != core.DriverAgy || remembered.ProviderSession != event.Session {
		if launch != nil && event.Invocation > 1 {
			recordAgyMainEventNote(ctx, root, *launch, false)
		}
		return hookReport{}
	}
	if current, _ := core.EvaluateBinding(snapshot.Identity, &snapshot.Binding, probe); current != core.BindingActive {
		return hookReport{}
	}
	noteOwedStartText(ctx, root, *snapshot, probe, event.Session)
	render, cancel := renderContext(ctx)
	contributions := exthooks.ContextContributions(render, root, process.Runner{}, snapshot.Identity.ID)
	text := boundedPromptContext(*snapshot, contributions)
	cancel()

	// A consented extension can run during rendering. Re-read the exact
	// binding and preferences after it returns before trying the writer CAS.
	current, identity, err := readAgyHookTarget(ctx, store, binding.EndpointKey())
	if err != nil || current == nil || identity == nil || !reflect.DeepEqual(*current, target) {
		return hookReport{}
	}
	if status, _ := core.EvaluateBinding(*identity, &current.Binding, probe); status != core.BindingActive {
		return hookReport{}
	}
	admitted, err := commitAgyPrompt(ctx, root, store, target, owner, runtime, event)
	if err != nil || !admitted || text == "" {
		return hookReport{}
	}
	return hookReport{context: encodeAgyContext("ephemeralMessage", text, text)}
}

func commitAgyPrompt(ctx context.Context, root home.Root, store ports.Store, target ports.AgyHookTarget,
	owner *core.ProcessIncarnation, runtime core.ProcessIncarnation, event agy.PreInvocation,
) (bool, error) {
	observation := ports.AgyPreInvocationObservation{
		Target: target, Owner: owner, Runtime: runtime, Session: event.Session, Invocation: event.Invocation, Model: event.Model,
		Prompt: event.Prompt, ObservedAtMs: hookNowMs(),
	}
	if event.Invocation > 1 {
		observation.Prompt = event.QueuedInput
	}
	if event.Prompt != nil && core.HasKeepPromptPrefix(*event.Prompt) {
		if setting, err := configuredUserNameResolver(root)(); err == nil {
			if person, err := api.ReadConfiguredPerson(ctx, store, setting); err == nil && person != nil {
				observation.KeepOwner = &person.ID
			}
		}
	}
	// A flusher or talk settlement can still hold the WAL writer; wait only
	// within the remaining work budget less the commit reserve.
	ctx = storage.WithHookWriterReserve(ctx, hookCommitReserve)
	var admitted bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		admitted, err = tx.Bindings().ObserveAgyPreInvocation(observation)
		if err == nil && !admitted && event.QueuedInput != nil {
			// A tool callback may repeat lastUserInput. Preserve its ordinary
			// activity and context checks without admitting that text.
			observation.Prompt = nil
			admitted, err = tx.Bindings().ObserveAgyPreInvocation(observation)
		}
		return err
	})
	if err == nil && admitted {
		noteHookWorkspace(ctx, target.Binding.Server)
	}
	return admitted, err
}
