//go:build darwin || linux

package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type bindingLocationDocument struct {
	Host    string `json:"host"`
	Session string `json:"session,omitempty"`
	Window  string `json:"window,omitempty"`
}

type bindingPaneDocument struct {
	ID      string `json:"id"`
	Command string `json:"command"`
	// Native presentation.rs pane_document order (serde_json preserve_order).
	Target   string                   `json:"target,omitempty"`
	CWD      string                   `json:"cwd,omitempty"`
	Location *bindingLocationDocument `json:"location,omitempty"`
	// Absent, never null, when the host reports no agent name.
	AgentName *string `json:"agentName,omitempty"`
}

func bindingPaneJSON(id string, evidence *ports.PaneEvidence) *bindingPaneDocument {
	value := &bindingPaneDocument{ID: id}
	if evidence != nil {
		value.Command, value.CWD = evidence.Command, evidence.CurrentDir
		value.Location = &bindingLocationDocument{Host: "tmux", Session: evidence.Session, Window: evidence.Window}
		if evidence.Session != "" && evidence.Window != "" && evidence.PaneIndex != "" {
			value.Target = evidence.Session + ":" + evidence.Window + "." + evidence.PaneIndex
		}
	}
	return value
}

type bindingActivityDocument struct {
	State          string         `json:"state"`
	SinceMs        *uint64        `json:"sinceMs"`
	LastActivityMs *uint64        `json:"lastActivityMs"`
	Providers      map[string]any `json:"providers"`
	// HoldsTerminal: a signal from outside stopped the agent, so no shell reads
	// what is typed in its pane, and fg does nothing there.
	HoldsTerminal bool `json:"holdsTerminal,omitzero"`
}

type bindingSessionDocument struct {
	Activity     bindingActivityDocument  `json:"activity"`
	Unbound      any                      `json:"unbound"`
	Learning     *bindingLearningDocument `json:"learning"`
	StartRefusal *string                  `json:"startRefusal"`
}

const learningNoAdmittedStart = "stopped:turn:Stop:no_admitted_start"

type bindingLearningDocument struct {
	Step     string  `json:"step"`
	Reason   string  `json:"reason"`
	NextStep string  `json:"nextStep"`
	Detail   *string `json:"detail,omitempty"`
	unbound  bool
	// sessionless is a running provider whose session no hook has recorded.
	sessionless bool
}

func readBindingLearning(repo ports.BindingRepo, binding *core.Binding, now uint64) (*core.SessionLearningDisplay, error) {
	if binding == nil {
		return nil, nil
	}
	return repo.ReadSessionLearning(binding.ID, now)
}

func projectBindingLearning(observation *core.SessionLearningDisplay, identity core.Identity, display *core.RuntimeDisplay) *bindingLearningDocument {
	if observation == nil {
		return nil
	}
	detail := ""
	if observation.Detail != nil {
		detail = *observation.Detail
	}
	admitted := observation.Status == "admitted"
	doc := &bindingLearningDocument{Step: observation.Step, Reason: observation.Reason, Detail: observation.Detail, unbound: !admitted}
	driver := observation.Driver
	switch {
	case admitted && detail == learningNoAdmittedStart:
		doc.NextStep = "Check the provider's start/stop hook ordering."
	case admitted && strings.HasPrefix(detail, "digest_stop:"):
		doc.NextStep = "Nothing to do now; the next turn end tries the Digest again."
	case admitted:
		return nil
	case observation.Status == "intent" && observation.Step == "input" && observation.Reason == "not_admitted" && observation.Detail == nil:
		if driver == "pi" {
			doc.NextStep = fmt.Sprintf("No %s hook has arrived yet. Launch with `%s run <name> %s` for hooks, then send the agent a prompt in its pane.", driver, flavor.Binary, driver)
		} else {
			doc.NextStep = fmt.Sprintf("No %s hook has arrived yet. Install its hooks, then send the agent a prompt in its pane. Install with: %s setup %s", driver, flavor.Binary, driver)
		}
	case display != nil && display.Driver == driver:
		doc.NextStep = fmt.Sprintf("Exit the agent in its pane, then run: %s resume -- %s", flavor.Binary, identity.ID)
	default:
		doc.NextStep = "Exit the agent in its pane, then start it again with " + flavor.Binary + " run in that pane."
		if nativeDriverSupport(driver) != "" {
			action := fmt.Sprintf("Exit the agent in its pane, then run: %s run -- %s %s", flavor.Binary, core.CommandWord(string(identity.Name)), driver)
			if len(action) <= 256 {
				doc.NextStep = action
			}
		}
	}
	return doc
}

func (doc *bindingLearningDocument) writeWarning(w io.Writer, term clistyle.Terminal, name core.Name) error {
	if doc == nil {
		return nil
	}
	whose, cause := "", doc.Step+": "+doc.Reason
	if name != "" {
		whose = fmt.Sprintf(" for '%s'", name)
	}
	if doc.Detail != nil {
		cause += ", " + *doc.Detail
	}
	message, hint := "", doc.NextStep
	switch {
	case doc.sessionless:
		message = fmt.Sprintf("The session%s is not recorded yet. Until then, neither a restore nor tmt resume can continue it.", whose)
		hint = "Its next turn records it. Send it a message."
	case doc.Step == "input" && doc.Reason == "in_progress" && !doc.unbound:
		message = fmt.Sprintf("Provider activity%s is unknown.", whose)
	case doc.unbound:
		message = fmt.Sprintf("The provider session%s was not recorded (%s). Resume may be unavailable.", whose, cause)
	case doc.Detail != nil && *doc.Detail == learningNoAdmittedStart:
		message = fmt.Sprintf("The last Stop%s had no admitted start (%s).", whose, cause)
	default:
		message = fmt.Sprintf("The last Digest Stop%s ended without the Digest (%s).", whose, cause)
	}
	return clistyle.WriteWarning(w, term, message, hint)
}

type bindingPresence struct {
	wait          *headless.Wait
	identity      *core.Identity
	binding       *core.Binding
	presence      string
	pane          *bindingPaneDocument
	program       *string
	driver        *string
	address       *string
	session       bindingSessionDocument
	resume        *bindingResumeDocument
	runningDriver *core.DriverName
	driverSupport string
	person        bool
	beside        *core.StartedBeside
	// starting says that a launch lives in the pane whose agent is not recorded
	// yet. It may run already, so nobody should start the member again.
	starting     bool
	operation    *memberOperationDocument
	conflict     *bindingConflictDocument
	headless     bool
	questionLost bool
	marked       *bindingMarkedDocument
}

// bindingMarkedDocument names the pane that still carries the exact mark of a
// member TMT has no pane for, and the command that binds it there again (#9319).
type bindingMarkedDocument struct {
	Pane     string `json:"pane"`
	NextStep string `json:"nextStep"`
}

func (m *bindingMarkedDocument) writeWarning(w io.Writer, term clistyle.Terminal, name core.Name) error {
	if m == nil {
		return nil
	}
	return clistyle.WriteWarning(w, term, fmt.Sprintf("%s has no pane in %s, but pane %s still carries its mark, so it may run there. Messages wait in its inbox.",
		name, flavor.Binary, m.Pane), "If it is "+string(name)+"'s pane, run: "+m.NextStep)
}

// findMarked looks for saved members without a pane in the panes of the tmux
// servers that this listing knows. It only names them: a person decides.
func (b bindingCLI) findMarked(ctx context.Context, rows []bindingPresence) {
	finder, ok := b.host.(interface {
		MarkedMembers(context.Context, string) (map[core.IdentityID]string, error)
	})
	lost := func(row bindingPresence) bool {
		return row.binding == nil && !row.person && row.identity.Lifetime == core.LifetimeSaved
	}
	if !ok || !slices.ContainsFunc(rows, lost) {
		return
	}
	own := b.socket("")
	sockets := []string{own}
	for _, row := range rows {
		if row.binding != nil && row.binding.Server.Host == "tmux" && !slices.Contains(sockets, row.binding.Server.Socket) {
			sockets = append(sockets, row.binding.Server.Socket)
		}
	}
	for _, socket := range sockets {
		if _, err := os.Lstat(socket); err != nil {
			continue // No server: tmux need not even be installed.
		}
		marked, err := finder.MarkedMembers(ctx, socket)
		if err != nil {
			continue
		}
		for i := range rows {
			pane, found := marked[rows[i].identity.ID]
			if !found || !lost(rows[i]) || rows[i].marked != nil {
				continue
			}
			elsewhere := ""
			if socket != own {
				elsewhere = "--socket " + core.CommandWord(socket) + " "
			}
			rows[i].marked = &bindingMarkedDocument{Pane: pane, NextStep: flavor.Binary + " add --save " + elsewhere + pane + " " + core.CommandWord(string(rows[i].identity.Name))}
		}
	}
}

// bindingConflictDocument names the pane that TMT recorded for a member and
// that no longer proves it, and the command that settles it there.
type bindingConflictDocument struct {
	Pane     string `json:"pane"`
	NextStep string `json:"nextStep"`
}

func newBindingConflict(identity core.Identity, binding core.Binding) *bindingConflictDocument {
	save := ""
	if identity.Lifetime == core.LifetimeSaved {
		save = "--save "
	}
	return &bindingConflictDocument{Pane: binding.PaneID, NextStep: flavor.Binary + " name " + save + core.CommandWord(string(identity.Name))}
}

func (b bindingCLI) presence(ctx context.Context, entry bindingEntry) bindingPresence {
	if entry.binding == nil {
		return listedBindingPresence(entry, core.BindingUnknown, nil)
	}
	binding := *entry.binding
	probe := b.probePriorBinding(ctx, b.root, binding)
	state, _ := core.EvaluateBinding(*entry.identity, &binding, probe)
	var pane *ports.PaneEvidence
	if state == core.BindingActive && binding.Server.Host == "tmux" {
		pane = b.paneDetails(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
	}
	return listedBindingPresence(entry, state, pane)
}

func listedBindingPresence(entry bindingEntry, state core.BindingEvidence, pane *ports.PaneEvidence) bindingPresence {
	row := bindingPresence{identity: entry.identity, binding: entry.binding, presence: "offline"}
	if entry.binding == nil {
		return row
	}
	binding := entry.binding
	switch state {
	case core.BindingActive:
		row.session.StartRefusal = binding.Session.StartRefusal
		row.presence, row.pane = "active", bindingPaneJSON(binding.PaneID, pane)
		if binding.Server.Host == "pty" {
			// Native pane_document of a built-in member: no command or target,
			// the program's directory when running, and the host alone.
			row.pane = &bindingPaneDocument{ID: binding.PaneID, Location: &bindingLocationDocument{Host: "pty"}}
			if pane != nil {
				row.pane.CWD = pane.CurrentDir
			}
		}
		driver, address := binding.Server.Host, binding.Server.Host+":"+binding.PaneID
		row.driver, row.address = &driver, &address
		row.program = binding.Session.PlainProgram
	case core.BindingEndpointLost:
	case core.BindingMarkerMismatch:
		row.presence, row.conflict = "unknown", newBindingConflict(*entry.identity, *binding)
	default:
		row.presence = "unknown"
	}
	return row
}

type bindingResumeDocument struct {
	Driver        core.DriverName          `json:"driver"`
	Mode          core.ResumeRuntimeMode   `json:"mode"`
	Session       string                   `json:"session"`
	Model         *string                  `json:"model"`
	StaleAtMs     *uint64                  `json:"staleAtMs"`
	ObservedModel *bindingObservedModel    `json:"observedModel,omitempty"`
	Usage         *bindingRuntimeUsage     `json:"usage,omitempty"`
	Consumption   *core.ConsumptionReading `json:"consumption,omitempty"`
}

type bindingObservedModel struct {
	Model        string `json:"model"`
	ObservedAtMs uint64 `json:"observedAtMs"`
}

type bindingRuntimeUsage struct {
	Tokens       uint64  `json:"tokens"`
	WindowTokens *uint64 `json:"windowTokens,omitempty"`
	ObservedAtMs uint64  `json:"observedAtMs"`
}

func bindingResumeJSON(display *core.RuntimeDisplay) *bindingResumeDocument {
	if display == nil {
		return nil
	}
	doc := &bindingResumeDocument{
		Driver: display.Driver, Mode: display.Mode, Session: display.Session, Model: display.StartingModel,
		StaleAtMs: display.StaleAtMs, Consumption: display.Consumption,
	}
	if model := display.ObservedModel; model != nil {
		doc.ObservedModel = &bindingObservedModel{Model: model.Model, ObservedAtMs: model.ObservedAtMs}
	}
	if usage := display.Usage; usage != nil {
		doc.Usage = &bindingRuntimeUsage{Tokens: usage.Tokens, WindowTokens: usage.WindowTokens, ObservedAtMs: usage.ObservedAtMs}
	}
	return doc
}

func (b bindingCLI) withRuntimeDisplay(ctx context.Context, row bindingPresence, display *core.RuntimeDisplay) bindingPresence {
	row = projectBindingRuntime(row, display, b.observeListedRuntime(ctx, row))
	if row.session.Activity.State == "paused" && row.binding.Server.Host != "pty" {
		row.session.Activity.HoldsTerminal = runtime.HoldsTerminal(row.binding.Session.Runtime.PID)
	}
	return row
}

func (b bindingCLI) launcherLives(ctx context.Context, owner *core.ProcessIncarnation) bool {
	if owner == nil || owner.PID == 0 || owner.PID > math.MaxInt32 || b.process == nil {
		return false
	}
	observed, err := b.process(ctx, int(owner.PID))
	return err == nil && observed.Match(runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}) == runtime.Alive
}

func (b bindingCLI) observeListedRuntime(ctx context.Context, row bindingPresence) runtime.State {
	binding := row.binding
	if row.presence != "active" || binding == nil || binding.Session.Runtime == nil || b.process == nil {
		return runtime.Unknown
	}
	recorded := *binding.Session.Runtime
	if recorded.PID == 0 || recorded.PID > math.MaxInt32 {
		return runtime.Unknown
	}
	pid := int(recorded.PID)
	observed, err := b.process(ctx, pid)
	if err != nil {
		return runtime.Unknown
	}
	expected := runtime.Incarnation{PID: pid, Start: recorded.StartIdentity}
	if observed.State == runtime.Suspended && expected.Valid() && observed.Incarnation.Same(expected) {
		return runtime.Suspended
	}
	state := observed.Match(expected)
	if state != runtime.Alive || binding.Session.RuntimeState == "running" {
		return state
	}
	// A provider session can end before the same pane runtime exits. Its
	// surviving process counts as live only if it still descends from the pane.
	if binding.Session.LastTransition != nil && *binding.Session.LastTransition == "ended" &&
		b.ancestry != nil && binding.PanePID > 0 && binding.PanePID <= math.MaxInt32 {
		pane := int(binding.PanePID)
		if within, err := b.ancestry(ctx, pid, pane, pane); err == nil && within {
			return runtime.Alive
		}
	}
	return runtime.Unknown
}

func waitingForProviderEvent(row bindingPresence) bool {
	if row.presence != "active" || row.binding == nil || row.session.StartRefusal != nil || row.session.Activity.State != "unknown" {
		return false
	}
	state := row.binding.Session
	return state.RuntimeState == "running" && state.PlainProgram == nil && state.Runtime != nil
}

func projectBindingRuntime(row bindingPresence, display *core.RuntimeDisplay, state runtime.State) bindingPresence {
	row.session.Activity = bindingActivityDocument{State: "unknown", Providers: map[string]any{}}
	switch state {
	case runtime.Gone:
		row.session.Activity.State = "ended"
	case runtime.Suspended:
		row.session.Activity.State = "paused"
	}
	row.resume = bindingResumeJSON(display)
	if row.session.StartRefusal != nil {
		row.session.Unbound = true
	}
	if display == nil {
		return row
	}
	binding := row.binding
	active := row.presence == "active" && row.pane != nil && binding != nil
	sessionMatches := active && binding.Session.ProviderSessionID != nil && *binding.Session.ProviderSessionID == display.Session
	currentSession := sessionMatches && binding.Session.RuntimeState == "running"
	if row.session.StartRefusal == nil && currentSession {
		row.session.Unbound = false
	}
	if !active || currentSession {
		driver, address := string(display.Driver), string(display.Driver)+":"+display.Session
		row.driver, row.address = &driver, &address
	}
	if !sessionMatches || !display.Driver.HasNativeResumeRuntime() {
		return row
	}
	if state == runtime.Alive {
		driver := display.Driver
		row.runningDriver = &driver
	}
	activity := display.Activity
	if activity == nil || activity.Session != display.Session || binding.Session.Runtime == nil || *binding.Session.Runtime != activity.Runtime {
		return row
	}
	row.session.Activity.LastActivityMs = &activity.LastActivityMs
	if state == runtime.Alive {
		row.session.Activity.State, row.session.Activity.SinceMs = string(activity.Phase), &activity.SinceMs
	}
	return row
}

// Match the native built-in descriptors. Stored harnesses are validated
// lowercase tokens; foreground commands must match a full basename.
func listingDriverSupport(row bindingPresence, remembered *core.RuntimeDisplay, preferred *core.DriverName) string {
	var driver core.DriverName
	switch {
	case remembered != nil:
		driver = remembered.Driver
	case preferred != nil:
		driver = *preferred
	case row.presence == "active" && row.pane != nil:
		command := row.pane.Command
		driver = core.DriverName(command[strings.LastIndexByte(command, '/')+1:])
	}
	return nativeDriverSupport(driver)
}

func nativeDriverSupport(driver core.DriverName) string {
	if driver.HasNativeResumeRuntime() {
		return "full"
	}
	switch driver {
	case core.DriverGemini, "opencode", "muse", "cursor-agent":
		return "basic"
	default:
		return ""
	}
}

type bindingListDocument struct {
	Wait *headless.Wait `json:"wait,omitempty"`
	identityDocument
	Presence string                   `json:"presence"`
	Pane     *string                  `json:"pane"`
	Command  string                   `json:"command"`
	Target   string                   `json:"target,omitempty"`
	CWD      string                   `json:"cwd,omitempty"`
	Location *bindingLocationDocument `json:"location,omitempty"`
	// Native presence_document copies the pane's agent name after location.
	AgentName *string                `json:"agentName,omitempty"`
	Session   bindingSessionDocument `json:"session"`
	// Native Report::Listed adds these after session in this order, then
	// with_address appends address and driver.
	Resume        *bindingResumeDocument `json:"resume,omitempty"`
	RunningDriver *core.DriverName       `json:"runningDriver,omitempty"`
	Hue           core.DriverHue         `json:"hue,omitempty"`
	DriverSupport string                 `json:"driverSupport,omitempty"`
	PlainProgram  *string                `json:"plainProgram,omitempty"`
	Address       *string                `json:"address"`
	Driver        *string                `json:"driver"`
	// Operation is what Core is doing to this member, absent when nothing.
	Operation *memberOperationDocument `json:"operation,omitempty"`
	// Conflict is set while the recorded pane does not prove the member.
	Conflict *bindingConflictDocument `json:"conflict,omitempty"`
	// Headless: its agent has no screen, now or, for one that is stopped, when
	// it starts again.
	Headless     bool `json:"headless,omitzero"`
	QuestionLost bool `json:"questionLost,omitzero"`
	// Marked is set when a member without a pane still has its mark on one.
	Marked *bindingMarkedDocument `json:"marked,omitempty"`
	// Starting is set while a launch lives in the pane and its agent, which may
	// run already, is not recorded.
	Starting bool `json:"starting,omitzero"`
	// Person marks the person's own identity; absent for every other row.
	Person bool `json:"person,omitzero"`
	// StartedBeside is a start in another member's extra terminal that no board
	// has decided about.
	StartedBeside *core.StartedBeside `json:"startedBeside,omitempty"`
}

func (p bindingPresence) listed() bindingListDocument {
	row := bindingListDocument{
		QuestionLost:     p.questionLost,
		identityDocument: identityJSON(p.identity), Presence: p.presence, Session: p.session,
		PlainProgram: p.program, Address: p.address, Driver: p.driver, Resume: p.resume, RunningDriver: p.runningDriver, DriverSupport: p.driverSupport,
		Operation: p.operation, Conflict: p.conflict, Marked: p.marked, Wait: p.wait, Headless: p.headless, Person: p.person, Starting: p.starting, StartedBeside: p.beside,
	}
	if row.RunningDriver != nil {
		row.Hue, _ = core.BuiltinDriverHue(string(*row.RunningDriver))
	}
	if p.pane != nil {
		row.Pane, row.Command, row.Target, row.CWD, row.Location = &p.pane.ID, p.pane.Command, p.pane.Target, p.pane.CWD, p.pane.Location
		row.AgentName = p.pane.AgentName
	}
	return row
}

type bindingCallerSession struct {
	Unbound any `json:"unbound"`
}

// Discovery and the later snapshot both need the caller's pane. Share
// one required-caller budget across the snapshot's reads.
func (b bindingCLI) whoamiSnapshot(ctx context.Context, claim callerClaim) (core.EndpointProbe, *output.Failure) {
	if client, ok := b.host.(tmux.Client); ok {
		client.Budget = tmux.RequiredCallerTimeout
		b.host = client
	}
	read, cancel := context.WithTimeout(ctx, tmux.RequiredCallerTimeout)
	defer cancel()
	probe, err := b.host.SnapshotPane(read, claim.pane)
	if err == nil && probe.State == core.EndpointProbeLive && claim.matchesProbe(probe) && bindingPane(probe, claim.pane) != nil {
		return probe, nil
	}
	if err == nil && probe.State != core.EndpointProbeLive && b.callerPaneExists(read, claim.pane, claim) {
		return probe, nil
	}
	if ctx.Err() == nil && !errors.Is(err, process.ErrChildCleanupUnconfirmed) &&
		(errors.Is(err, context.DeadlineExceeded) || errors.Is(read.Err(), context.DeadlineExceeded)) {
		return core.EndpointProbe{}, callerBudgetFailure()
	}
	return core.EndpointProbe{}, callerPaneMissing()
}

func (b bindingCLI) whoami(ctx context.Context) output.Report {
	var claim callerClaim
	var probe core.EndpointProbe
	var err error
	if b.ptyCaller != nil {
		// Native whoami on the built-in host: its supervisor's report of the
		// caller's own pane.
		var failure *output.Failure
		claim.pane, probe, failure = ptyCallerProbe(*b.ptyCaller)
		if failure != nil {
			return failure
		}
	} else if b.externalCaller != nil {
		// Native whoami on the caller's approved external host: the same
		// pane_presence through that host's own observation of the pane.
		server, observed, err := observeExternalCaller(ctx, b.root, b.externalCaller)
		if err != nil || observed == nil {
			return callerPaneMissing()
		}
		claim.pane = ports.PaneRef{Server: server.Socket, PaneID: b.externalCaller.PaneID}
		probe = core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{*observed}}
	} else {
		var failure *output.Failure
		claim, failure = b.callerClaim(ctx)
		if failure != nil {
			return failure
		}
		if b.host == nil {
			return bindingPaneMissing(claim.pane.PaneID)
		}
		probe, failure = b.whoamiSnapshot(ctx, claim)
		if failure != nil {
			return failure
		}
	}
	var identity *core.Identity
	var bound *core.Binding
	state := "unknown"
	if probe.State == core.EndpointProbeLive {
		err = reconciled(b.store, identitySelection{claim: claim, probe: probe}).Read(ctx, func(tx ports.StoreTx) error {
			var err error
			identity, err = verifiedCaller(tx, claim, probe)
			if err != nil || identity == nil {
				return err
			}
			bound, err = tx.Bindings().FindByIdentity(identity.ID)
			return err
		})
		if err != nil {
			return bindingRejected(err)
		}
		if bound != nil {
			state = callerRuntimeState(ctx, *bound, b.process, b.ancestry)
		}
	}
	var session *bindingCallerSession
	if identity != nil {
		session = &bindingCallerSession{}
	}
	return bindingReport{document: struct {
		boundIdentityDocument
		Session       *bindingCallerSession `json:"session,omitempty"`
		InterfaceKind string                `json:"interfaceKind"`
		SessionState  string                `json:"sessionState"`
		CallerKind    string                `json:"callerKind,omitempty"`
	}{boundIdentityJSON(identity, claim.pane.PaneID), session, "container", state, b.callerKind}, render: func(w io.Writer) error {
		if identity != nil {
			_, err := fmt.Fprintf(w, "%s (%s) on pane %s\n", identity.Name, identity.Lifetime, claim.pane.PaneID)
			return err
		}
		if _, err := fmt.Fprintf(w, "Pane %s is unbound\n", claim.pane.PaneID); err != nil {
			return err
		}
		return clistyle.WriteHint(w, outputTerminal(w), flavor.Binary+" name <name>")
	}}
}

// listHereExternal is native labeled_caller_pane for ls --here on an
// approved external host: the caller pane's session, the part of its target
// before ':' (binding_command.rs:693-703), or empty when it has none.
func listHereExternal(ctx context.Context, root home.Root, caller *host.ExternalFocusCaller) (string, *output.Failure) {
	observe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	endpoint, err := host.ReadExternalApprovals(root).OpenAdoption(observe, process.Runner{}, caller.PaneID)
	if err == nil && endpoint != nil && endpoint.Name() == caller.Server.Host {
		if observed, failure := observeGuardedExternal(observe, endpoint, caller.Server.Socket, caller.PaneID); failure == nil {
			if observed.row.Target == nil {
				return "", nil
			}
			session, _, found := strings.Cut(*observed.row.Target, ":")
			if !found {
				return "", nil
			}
			return session, nil
		}
	}
	failure := bindingFailure("PANE_NOT_FOUND", "`"+flavor.Binary+" ls --here` needs a tmux pane, and this is not one.", 3)
	failure.Suggestion = "Run it inside tmux, or drop --here to list every agent."
	return "", failure
}

// paneTargetSession is native's row session: the pane target before ':'.
func paneTargetSession(pane *bindingPaneDocument) string {
	if pane == nil {
		return ""
	}
	session, _, found := strings.Cut(pane.Target, ":")
	if !found {
		return ""
	}
	return session
}

func (b bindingCLI) listHere(ctx context.Context) (*tmux.PaneSnapshot, *output.Failure) {
	claim, failure := b.callerClaim(ctx)
	host, ok := b.host.(markedHost)
	if failure == nil && ok {
		seen, err := host.Discover(ctx, claim.pane.Server, claim.pane.PaneID)
		if err == nil && !seen.Truncated && len(seen.Candidates) == 1 {
			pane := seen.Candidates[0]
			if pane.Pane == claim.pane && pane.Server.PID == claim.serverPID &&
				(claim.process.PID == 0 || pane.Process == claim.process && claim.matchesServer(pane.Server)) &&
				!pane.Linked && pane.Session != "" && pane.Process.StartIdentity != "" {
				return &pane, nil
			}
		}
	}
	failure = bindingFailure("PANE_NOT_FOUND", "`"+flavor.Binary+" ls --here` needs a tmux pane, and this is not one.", 3)
	failure.Suggestion = "Run it inside tmux, or drop --here to list every agent."
	return nil, failure
}

type listingProbe func(context.Context, core.ServerEvidence, []string) (core.EndpointProbe, error)

type reconciledBinding struct {
	entry bindingEntry
	state core.BindingEvidence
}

// Listing shares one host deadline and one probe per exact server. Incomplete
// evidence remains unknown when the shared budget ends.
func observeListedBindings(ctx context.Context, entries []bindingEntry, selectedSocket string, probe listingProbe) (map[core.ServerEvidence]core.EndpointProbe, error) {
	groups := make(map[core.ServerEvidence][]string)
	for _, entry := range entries {
		// Native list_presence observes every recorded server, whatever host.
		if binding := entry.binding; binding != nil && binding.Server.Host != "" {
			groups[binding.Server] = append(groups[binding.Server], binding.PaneID)
		}
	}
	servers := make([]core.ServerEvidence, 0, len(groups))
	for server := range groups {
		servers = append(servers, server)
	}
	slices.SortFunc(servers, func(a, b core.ServerEvidence) int {
		if (a.Socket == selectedSocket) != (b.Socket == selectedSocket) {
			if a.Socket == selectedSocket {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Socket, b.Socket), cmp.Compare(a.ID, b.ID),
			cmp.Compare(a.PID, b.PID), cmp.Compare(a.StartTime, b.StartTime))
	})

	observed := make(map[core.ServerEvidence]core.EndpointProbe, len(servers))
	if probe == nil {
		return observed, nil
	}
	budget, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, server := range servers {
		if budget.Err() != nil {
			break
		}
		paneIDs := groups[server]
		slices.Sort(paneIDs)
		snapshot, err := probe(budget, server, slices.Compact(paneIDs))
		if budget.Err() != nil {
			break
		}
		if err != nil {
			return nil, err
		}
		observed[server] = snapshot
	}
	return observed, ctx.Err()
}

func reconcileListedBinding(tx ports.StoreTx, previous bindingEntry, probe core.EndpointProbe, now uint64, mode listMode) (reconciledBinding, error) {
	current, err := currentListEntry(tx, previous.identity.ID)
	if err != nil {
		return reconciledBinding{}, err
	}
	return mode.listedBinding(tx, previous, current, probe, now)
}

func currentListEntry(tx ports.StoreTx, id core.IdentityID) (bindingEntry, error) {
	current := bindingEntry{}
	var err error
	current.identity, err = tx.Identities().FindByID(id)
	if err != nil || current.identity == nil {
		return bindingEntry{}, err
	}
	bindings := tx.Bindings()
	current.binding, err = bindings.FindByIdentity(current.identity.ID)
	if err != nil {
		return bindingEntry{}, err
	}
	return current, nil
}

func observeListedBinding(previous, current bindingEntry, probe core.EndpointProbe) reconciledBinding {
	if current.binding == nil {
		return reconciledBinding{entry: current}
	}
	state, _ := core.EvaluateBinding(*current.identity, current.binding, probe)
	// Loss observed for an older row cannot detach its replacement.
	if state != core.BindingActive && !sameBindingEntryForCLI(previous, current) {
		return reconciledBinding{entry: current}
	}

	return reconciledBinding{entry: current, state: state}
}

func reconcileBindingEntry(tx ports.StoreTx, current bindingEntry, state core.BindingEvidence, now uint64) (reconciledBinding, error) {
	bindings := tx.Bindings()
	var changed bool
	var err error
	switch {
	case state == core.BindingActive:
		changed, err = bindings.Touch(*current.binding, now)
	case state == core.BindingEndpointLost && current.identity.Lifetime == core.LifetimeTemporary:
		changed, err = tx.Identities().Retire(*current.identity, current.binding, false, now)
		if changed && err == nil {
			return reconciledBinding{}, nil
		}
	case state == core.BindingMarkerMismatch:
		// The recorded process still runs in the recorded pane. A mark that is
		// gone, or that another TMT store wrote, is no proof that the member
		// left: only a lost pane or a person's command ends the binding.
		return reconciledBinding{entry: current, state: state}, nil
	case state == core.BindingEndpointLost:
		changed, err = bindings.Detach(*current.binding, now)
		if changed && err == nil {
			current.binding = nil
		}
	}
	if err != nil {
		return reconciledBinding{}, err
	}
	if !changed {
		state = core.BindingUnknown
	}
	return reconciledBinding{entry: current, state: state}, nil
}

func (b bindingCLI) list(ctx context.Context, inv invocation) output.Report {
	if len(inv.operands) > 0 {
		return b.listTarget(ctx, inv.operands[0], b.socket(inv.options["socket"]))
	}
	room, entries, err := b.readListEntries(ctx, inv)
	if err != nil {
		return bindingRejected(err)
	}
	rows, err := b.listRows(ctx, inv, room, entries, listWithSupport)
	if err != nil {
		return bindingRejected(err)
	}
	userHome, _ := b.lookup("HOME")
	report := bindingListReport{rows: rows, all: inv.has("all"), home: userHome}
	if inv.has("detected") {
		report.bound = make(map[discoveryLocation]struct{})
		if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
			bindings, err := tx.Bindings().List()
			if err != nil {
				return err
			}
			for _, binding := range bindings {
				report.bound[discoveryLocation{binding.Server.Host, binding.Server.Socket, binding.PaneID}] = struct{}{}
			}
			return nil
		}); err != nil {
			return bindingRejected(err)
		}
	}
	return report
}

func (b bindingCLI) readListEntries(ctx context.Context, inv invocation) (room *core.MeetingRoom, entries []bindingEntry, err error) {
	err = b.store.Read(ctx, func(tx ports.StoreTx) error {
		if inv.has("room") {
			var err error
			room, err = resolveRoom(tx.Rooms(), inv.options["room"], false)
			if err != nil {
				return roomFailure(err)
			}
		}
		entries, err = readBindingEntries(tx)
		return err
	})
	return room, entries, err
}

func readBindingEntries(tx ports.StoreTx) ([]bindingEntry, error) {
	identities, err := tx.Identities().List()
	if err != nil {
		return nil, err
	}
	bindings, err := tx.Bindings().List()
	if err != nil {
		return nil, err
	}
	operations, err := readOperations(tx)
	if err != nil {
		return nil, bindingFailure("IDENTITY_ERROR", "Could not read member operations.", 1)
	}
	byIdentity := make(map[core.IdentityID]*core.Binding, len(bindings))
	for _, binding := range bindings {
		byIdentity[binding.IdentityID] = &binding
	}
	entries := make([]bindingEntry, 0, len(identities))
	for _, identity := range identities {
		entry := bindingEntry{identity: &identity, binding: byIdentity[identity.ID]}
		if operation, ok := operations[identity.ID]; ok {
			entry.operation = &operation
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

type listedBinding struct {
	reconciledBinding
	display   *core.RuntimeDisplay
	learning  *core.SessionLearningDisplay
	preferred *core.DriverName
	operation *core.MemberOperation
	// unseen: bound to another place since the terminals were looked at.
	unseen       bool
	headless     bool
	questionLost bool
	starting     *core.ProcessIncarnation
	person       bool
	beside       *core.StartedBeside
}

func readStartedBeside(tx ports.StoreTx) (map[core.IdentityID]*core.StartedBeside, error) {
	started, err := tx.Identities().ListMatchingMetadata([]core.MetadataFilter{{Key: core.StartedBesideKey}})
	if err != nil {
		return nil, err
	}
	beside := make(map[core.IdentityID]*core.StartedBeside, len(started))
	for _, identity := range started {
		metadata, err := tx.Identities().ReadMetadata(identity.ID)
		if err != nil {
			return nil, err
		}
		beside[identity.ID] = core.ReadStartedBeside(metadata[core.StartedBesideKey])
	}
	return beside, nil
}

type listMode uint8

const (
	listTargetOnly listMode = iota
	listWithSupport
	listBoardSnapshot
)

func (mode listMode) listedBinding(tx ports.StoreTx, prior, current bindingEntry, probe core.EndpointProbe, now uint64) (reconciledBinding, error) {
	row := observeListedBinding(prior, current, probe)
	if row.entry.binding == nil || row.state == core.BindingUnknown {
		return row, nil
	}
	if mode != listBoardSnapshot {
		return reconcileBindingEntry(tx, current, row.state, now)
	}
	// Mirror the visible result of ls without touching active rows,
	// detaching saved members or retiring temporary identities.
	if row.state == core.BindingEndpointLost && row.entry.identity.Lifetime == core.LifetimeTemporary {
		return reconciledBinding{}, nil
	}
	if row.state == core.BindingEndpointLost {
		row.entry.binding = nil
	}
	return row, nil
}

// keepNamesOfLost writes into the saved workspace whom the bindings of a lost
// tmux pane's server connect to unnamed saved panes, before that pane's binding
// is detached. After an error the binding must stay (#8927).
func keepNamesOfLost(ctx context.Context, root home.Root, entry bindingEntry, probe core.EndpointProbe) error {
	if entry.binding == nil || entry.binding.Server.Host != "tmux" {
		return nil
	}
	if state, _ := core.EvaluateBinding(*entry.identity, entry.binding, probe); state != core.BindingEndpointLost {
		return nil
	}
	return workspace.KeepRecordedNames(ctx, root, entry.binding.Server.Socket)
}

// keepSavedNames does that once per socket for a listing. It answers the sockets
// where it failed: nothing is detached there in this round.
func (b bindingCLI) keepSavedNames(ctx context.Context, entries []bindingEntry, observations map[core.ServerEvidence]core.EndpointProbe) map[string]bool {
	unkept := make(map[string]bool)
	seen := make(map[string]bool)
	for _, entry := range entries {
		binding := entry.binding
		if binding == nil || binding.Server.Host != "tmux" || seen[binding.Server.Socket] {
			continue
		}
		if state, _ := core.EvaluateBinding(*entry.identity, binding, observations[binding.Server]); state != core.BindingEndpointLost {
			continue
		}
		seen[binding.Server.Socket] = true
		if keepNamesOfLost(ctx, b.root, entry, observations[binding.Server]) != nil {
			unkept[binding.Server.Socket] = true
		}
	}
	return unkept
}

func (b bindingCLI) listRows(ctx context.Context, inv invocation, room *core.MeetingRoom, entries []bindingEntry, mode listMode) ([]bindingPresence, error) {
	withSupport := mode != listTargetOnly
	var observations map[core.ServerEvidence]core.EndpointProbe
	panes := make(map[core.ServerEvidence]map[string]ports.PaneEvidence)
	// A built-in member is its own supervisor: one recorded binding per server.
	members := make(map[core.ServerEvidence]core.Binding)
	for _, entry := range entries {
		if entry.binding != nil && entry.binding.Server.Host == "pty" {
			members[entry.binding.Server] = *entry.binding
		}
	}
	external := make(map[core.ServerEvidence]map[string]host.ExternalPane)
	var err error
	observations, err = observeListedBindings(ctx, entries, b.socket(""),
		func(ctx context.Context, server core.ServerEvidence, ids []string) (core.EndpointProbe, error) {
			if server.Host != "tmux" && server.Host != "pty" {
				// Native ExternalDriver::probe through the approved driver,
				// with a returned pane kept when its process start could not
				// be sampled: the listing reconciles on this answer.
				probe, rows, err := host.ProbeExternalServerPanes(ctx, b.root, process.Runner{}, server, ids)
				if err == nil && probe.State == core.EndpointProbeLive {
					external[server] = make(map[string]host.ExternalPane, len(rows))
					for _, row := range rows {
						external[server][row.ID] = row
					}
				}
				return probe, err
			}
			if server.Host == "pty" {
				// Native PtyDriver::probe through the member's supervisor.
				probe, cwd, err := pty.ProbeMember(ctx, b.root, members[server])
				if err == nil && probe.State == core.EndpointProbeLive {
					binding := members[server]
					// The probed pane's process, which paneDetails fences on.
					for _, observed := range probe.Panes {
						if observed.ID == binding.PaneID {
							panes[server] = map[string]ports.PaneEvidence{binding.PaneID: {
								Pane: ports.PaneRef{Server: server.Socket, PaneID: binding.PaneID}, PID: int(observed.PID), CurrentDir: cwd}}
						}
					}
				}
				return probe, err
			}
			if b.host == nil {
				return core.EndpointProbe{}, nil
			}
			// One scoped list-panes per server, like native list_presence.
			probe, details, err := b.host.ProbeBindingsWithPanes(ctx, server, ids)
			if tmux.ProbeFailureIsUnknown(ctx, server.Socket, err) {
				// Native list_presence: an unknown observation preserves
				// its rows; it never fails the listing. A cancelled
				// caller still fails it: observeListedBindings returns
				// the caller's own context error after the probes.
				return core.EndpointProbe{}, nil
			}
			if err == nil && probe.State == core.EndpointProbeLive && probe.Server == server {
				panes[server] = details
			}
			return probe, err
		})
	if err != nil {
		return nil, err
	}

	unkept := make(map[string]bool)
	if mode != listBoardSnapshot {
		unkept = b.keepSavedNames(ctx, entries, observations)
	}
	prepare := b.store.Read
	if mode != listBoardSnapshot && len(observations) != 0 {
		prepare = b.store.Write
	}
	var visible []listedBinding
	now := b.now()
	err = prepare(ctx, func(tx ports.StoreTx) error {
		operations, err := readOperations(tx)
		if err != nil {
			return bindingFailure("IDENTITY_ERROR", "Could not read member operations.", 1)
		}
		headless := map[core.IdentityID]bool{}
		marked, err := tx.Identities().ListMatchingMetadata([]core.MetadataFilter{{Key: core.MemberHeadlessKey}})
		if err != nil {
			return err
		}
		for _, identity := range marked {
			headless[identity.ID] = true
		}
		lost := map[core.IdentityID]bool{}
		previous, err := tx.Identities().ListMatchingMetadata([]core.MetadataFilter{{Key: questionMark, Value: new("lost")}})
		if err != nil {
			return err
		}
		for _, identity := range previous {
			lost[identity.ID] = true
		}
		// One query names the person for every row; a target lookup reports no mark.
		people := map[core.IdentityID]bool{}
		beside := map[core.IdentityID]*core.StartedBeside{}
		if mode != listTargetOnly {
			mark := "true"
			marked, err := tx.Identities().ListMatchingMetadata([]core.MetadataFilter{{Key: core.UserMark, Value: &mark}})
			if err != nil {
				return err
			}
			for _, identity := range marked {
				people[identity.ID] = true
			}
			if beside, err = readStartedBeside(tx); err != nil {
				return err
			}
		}
		// Re-read after probing. Keep the original membership and compare
		// against the current binding before any touch, detach or retirement.
		var current map[core.IdentityID]bindingEntry
		if len(entries) > 1 {
			fresh, err := readBindingEntries(tx)
			if err != nil {
				return err
			}
			current = make(map[core.IdentityID]bindingEntry, len(fresh))
			for _, entry := range fresh {
				current[entry.identity.ID] = entry
			}
		}
		for _, prior := range entries {
			var probe core.EndpointProbe
			if prior.binding != nil {
				probe = observations[prior.binding.Server]
			}
			entry := current[prior.identity.ID]
			if current == nil {
				var err error
				entry, err = currentListEntry(tx, prior.identity.ID)
				if err != nil {
					return err
				}
			}
			entryMode := mode
			if prior.binding != nil && unkept[prior.binding.Server.Socket] {
				entryMode = listBoardSnapshot // The same answer, but the record stays.
			}
			row, err := entryMode.listedBinding(tx, prior, entry, probe, now)
			if err != nil {
				return err
			}
			if !inBindingListScope(row.entry, room, inv) {
				continue
			}
			display, err := tx.Bindings().ReadRuntimeDisplay(row.entry.identity.ID)
			if err != nil {
				return rememberedDisplayFailure()
			}
			listed := listedBinding{reconciledBinding: row, display: display, person: people[row.entry.identity.ID],
				questionLost: lost[row.entry.identity.ID],
				beside:       beside[row.entry.identity.ID], headless: headless[row.entry.identity.ID]}
			if operation, ok := operations[row.entry.identity.ID]; ok {
				listed.operation = &operation
			}
			if row.entry.binding != nil && row.state == core.BindingUnknown && !sameBindingEntryForCLI(prior, entry) {
				// This row cannot show the new place, so it does not say that the
				// operation which led there is done (#9620).
				listed.unseen, listed.operation = true, prior.operation
			}
			if row.state == core.BindingActive {
				listed.learning, err = readBindingLearning(tx.Bindings(), row.entry.binding, now)
				if err != nil {
					return bindingFailure("IDENTITY_ERROR", "Could not read session learning diagnostics.", 1)
				}
				if row.entry.binding.Session.RuntimeState != "running" {
					if listed.starting, err = tx.Bindings().FindStartingLaunch(row.entry.binding.ID, now); err != nil {
						return bindingFailure("IDENTITY_ERROR", "Could not read the start of a member.", 1)
					}
				}
			}
			if withSupport && display == nil {
				listed.preferred, err = tx.Bindings().ReadPreferredDriver(row.entry.identity.ID)
				if err != nil {
					return rememberedDisplayFailure()
				}
			}
			visible = append(visible, listed)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	rows := make([]bindingPresence, 0, len(visible))
	for _, entry := range visible {
		row := listedBindingPresence(entry.entry, entry.state, entry.paneDetails(panes))
		if binding := entry.entry.binding; row.pane != nil && binding != nil {
			if observed, ok := external[binding.Server][binding.PaneID]; ok {
				row.pane = externalPaneDocument(binding.Server.Host, observed)
				// Native HostKind::pane_address: an external pane's target.
				if observed.Target != nil && row.address != nil {
					address := binding.Server.Host + ":" + *observed.Target
					row.address = &address
				}
			}
		}
		if b.hereExternal != nil && (*b.hereExternal == "" || paneTargetSession(row.pane) != *b.hereExternal) {
			continue
		}
		if b.here != nil && (row.pane == nil || row.pane.Location == nil || row.pane.Location.Session != b.here.Session ||
			row.binding.Server.Socket != b.here.Pane.Server || row.binding.Server.PID != b.here.Server.PID) {
			continue
		}
		row.person, row.beside = entry.person, entry.beside
		row = b.withRuntimeDisplay(ctx, row, entry.display)
		row.starting = b.launcherLives(ctx, entry.starting)
		row.session.Learning = projectBindingLearning(entry.learning, *row.identity, entry.display)
		if row.starting {
			// Nothing about its session is settled, and no resume may be advised.
			row.session.Learning = nil
		}
		if row.session.Learning == nil && waitingForProviderEvent(row) {
			row.session.Learning = &bindingLearningDocument{Step: "input", Reason: "in_progress", NextStep: "Waiting for the first verified provider event.",
				sessionless: row.binding.Session.ProviderSessionID == nil}
		}
		if row.session.Learning != nil && row.session.Learning.unbound {
			row.session.Unbound = true
		}
		if withSupport {
			row.driverSupport = listingDriverSupport(row, entry.display, entry.preferred)
		}
		row.headless = entry.headless
		row.questionLost = entry.questionLost
		if entry.unseen && entry.operation != nil {
			row.operation = projectOperation(*entry.operation)
		} else {
			row.operation = settledOperation(ctx, b.store, restartView{identity: *entry.entry.identity, binding: entry.entry.binding,
				display: entry.display, operation: entry.operation})
		}
		rows = append(rows, row)
	}
	b.runnerActivity(ctx, rows)
	slices.SortFunc(rows, func(a, b bindingPresence) int {
		return strings.Compare(a.identity.CanonicalName, b.identity.CanonicalName)
	})
	if mode != listBoardSnapshot { // A board asks again and again.
		b.findMarked(ctx, rows)
	}
	return rows, nil
}

// runnerActivity uses one bounded fan-out after the store read. A hook may
// arrive late or never arrive for an interrupted turn.
func (b bindingCLI) runnerActivity(ctx context.Context, rows []bindingPresence) {
	var panes []string
	var members []*bindingPresence
	for i := range rows {
		row := &rows[i]
		if row.headless && row.binding != nil && row.binding.Server.Host == core.BuiltinHost && row.binding.Session.RuntimeState == "running" && row.presence == "active" {
			panes = append(panes, row.binding.PaneID)
			members = append(members, row)
		}
	}
	for i, state := range headless.QuestionsOf(ctx, b.root, panes) {
		if !state.Answered {
			continue
		}
		row := members[i]
		row.wait = state.Wait
		phase := "idle"
		if state.Working {
			phase = "working"
		}
		if len(state.Questions) > 0 {
			phase = "waiting"
		}
		if row.session.Activity.State != phase {
			row.session.Activity.SinceMs = nil
		}
		row.session.Activity.State = phase
		row.session.Learning = nil
		row.runningDriver = new(core.DriverCodex)
	}
}

func inBindingListScope(entry bindingEntry, room *core.MeetingRoom, inv invocation) bool {
	identity := entry.identity
	if identity == nil || room != nil && !slices.Contains(room.MemberIDs, identity.ID) {
		return false
	}
	if (inv.has("saved") && identity.Lifetime != core.LifetimeSaved) ||
		(inv.has("temp") && identity.Lifetime != core.LifetimeTemporary) {
		return false
	}
	return !inv.has("socket") || entry.binding == nil || entry.binding.Server.Socket == inv.options["socket"]
}

func (row listedBinding) paneDetails(inventory map[core.ServerEvidence]map[string]ports.PaneEvidence) *ports.PaneEvidence {
	binding := row.entry.binding
	if binding == nil || row.state != core.BindingActive {
		return nil
	}
	pane, ok := inventory[binding.Server][binding.PaneID]
	if !ok || pane.PID <= 0 || uint64(pane.PID) != binding.PanePID {
		return nil
	}
	return &pane
}

type bindingListReport struct {
	rows     []bindingPresence
	all      bool
	home     string
	bound    map[discoveryLocation]struct{}
	detected *discoveryReport
	failure  *output.Failure
}

func (r bindingListReport) withDetected(observed output.Report, inv invocation) output.Report {
	var scan discoveryReport
	switch discovered := observed.(type) {
	case discoveryReport:
		scan = discovered
	case discoveryScanFailure:
		scan = discovered.scan
		r.failure = discovered.Failure
	default:
		// Selection doubt is an observation. Only cleanup changes the exit status.
		scan = discoveryReport{Version: 1, ObservedAtMs: uint64(wallClock{}.NowMs()), Truncated: true,
			Sources: []discoverySource{{Host: inv.options["host"], Socket: discoveryOptional(inv.options["socket"]),
				Status: "unknown", Reason: discoveryOptional("selection_unavailable")}}}
	}
	rows := make([]discoveryRow, 0, len(scan.Candidates))
	for _, row := range scan.Candidates {
		_, bound := r.bound[row.location]
		driver := row.Runtime.Driver
		if !bound && row.Identity == nil && (row.Display.AgentName != nil || driver != nil && nativeRunProvider(*driver)) {
			rows = append(rows, row)
		}
	}
	scan.Candidates = rows
	r.detected = &scan
	return r
}

func detectedListSection(scan discoveryReport, userHome string) (clistyle.ListSection, []string) {
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnDetail)
	var adds, failed []string
	for _, row := range scan.Candidates {
		target := row.Pane
		if row.Target != nil {
			target = *row.Target
		}
		agent := ""
		if row.Display.AgentName != nil {
			agent = *row.Display.AgentName
		}
		cells := []clistyle.Cell{{Text: "?", Token: clistyle.TokenDim}, {Text: target},
			{Text: agent, Token: clistyle.TokenDim}, {Text: clistyle.HomePath(row.Display.CWD, userHome)}}
		switch {
		case row.Adoptable && row.Expect != nil && row.Socket != nil:
			table.AddRow(cells...)
			adds = append(adds, fmt.Sprintf("%s add %s <name> --expect %s --socket %s",
				flavor.Binary, core.CommandWord(row.Pane), *row.Expect, core.CommandWord(*row.Socket)))
		case row.Reason != nil:
			table.AddNote(*row.Reason, cells...)
		default:
			table.AddRow(cells...)
		}
	}
	for _, source := range scan.Sources {
		if source.Status == "ok" {
			continue
		}
		host := source.Host
		if host == "" {
			host = "scan"
		}
		note := host + ": " + source.Status
		if source.Reason != nil {
			note += " (" + *source.Reason + ")"
		}
		failed = append(failed, note)
	}
	count := len(scan.Candidates)
	return clistyle.ListSection{Title: "detected", Count: &count, Rows: table, Note: strings.Join(failed, " · ")}, adds
}

func (r bindingListReport) JSON() any {
	rows := make([]bindingListDocument, 0, len(r.rows))
	for _, row := range r.rows {
		rows = append(rows, row.listed())
	}
	// Native binding_command/presentation.rs :150-164: a partial list is the
	// error envelope first, then status, then the members and the scan.
	if r.failure != nil {
		return struct {
			Error      map[string]string     `json:"error"`
			Status     string                `json:"status"`
			Identities []bindingListDocument `json:"identities"`
			Detected   *discoveryReport      `json:"detected,omitempty"`
		}{map[string]string{"code": r.failure.Code, "message": r.failure.Message}, "partial", rows, r.detected}
	}
	return struct {
		Identities []bindingListDocument `json:"identities"`
		Detected   *discoveryReport      `json:"detected,omitempty"`
	}{rows, r.detected}
}

func (r bindingListReport) HumanStream() output.Stream { return output.Stdout }

func (r bindingListReport) ExitStatus() int {
	if r.failure != nil {
		return r.failure.Status
	}
	return 0
}

func (r bindingListReport) Human(w io.Writer) error {
	term := outputTerminal(w)
	if len(r.rows) == 0 {
		if _, err := fmt.Fprintln(w, "No identities found."); err != nil {
			return err
		}
		if err := clistyle.WriteHint(w, term, flavor.Binary+" name <name>"); err != nil || r.detected == nil {
			return err
		}
		if _, err := io.WriteString(w, "\n"); err != nil {
			return err
		}
	}
	var sections []clistyle.ListSection
	for _, lifetime := range []core.Lifetime{core.LifetimeSaved, core.LifetimeTemporary} {
		table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnDetail)
		var offline []string
		count := 0
		for _, row := range r.rows {
			if row.identity.Lifetime != lifetime {
				continue
			}
			count++
			if row.pane == nil && row.resume == nil && !r.all {
				offline = append(offline, string(row.identity.Name))
				continue
			}
			row.writeListRow(table, r.home)
		}
		if count > 0 {
			section := clistyle.ListSection{Title: string(lifetime), Count: &count, Rows: table}
			if len(offline) > 0 {
				section.Note = "offline: " + strings.Join(offline, " · ")
			}
			sections = append(sections, section)
		}
	}
	var adds []string
	if r.detected != nil {
		var section clistyle.ListSection
		section, adds = detectedListSection(*r.detected, r.home)
		sections = append(sections, section)
	}
	if err := clistyle.WriteList(w, term, sections); err != nil {
		return err
	}
	for _, add := range adds {
		if err := clistyle.WriteHint(w, term, add); err != nil {
			return err
		}
	}
	if len(adds) != 0 {
		if err := clistyle.WriteHint(w, term, "a changed pane refuses with PANE_CHANGED; run: "+flavor.Binary+" ls --detected"); err != nil {
			return err
		}
	}
	for _, row := range r.rows {
		if row.questionLost {
			if err := clistyle.WriteHint(w, term, string(row.identity.Name)+": a question was lost on restart. Ask the member to repeat it."); err != nil {
				return err
			}
		}
		if err := row.session.Learning.writeWarning(w, term, row.identity.Name); err != nil {
			return err
		}
		if err := row.conflict.writeWarning(w, term, row.identity.Name); err != nil {
			return err
		}
		if err := row.marked.writeWarning(w, term, row.identity.Name); err != nil {
			return err
		}
		if err := row.writeFailedOperation(w, term); err != nil {
			return err
		}
	}
	return nil
}

func (c *bindingConflictDocument) writeWarning(w io.Writer, term clistyle.Terminal, name core.Name) error {
	if c == nil {
		return nil
	}
	return clistyle.WriteWarning(w, term, fmt.Sprintf("Pane %s runs on, but no longer carries the mark of %s: another TMT data directory took it, or it was cleared. %s stays recorded there.",
		c.Pane, name, name), "If it is still "+string(name)+"'s pane, run in it: "+c.NextStep+". If not, run in it: "+flavor.Binary+" unbind")
}

// writeFailedOperation says what did not happen to the member, and how to try
// it again. It stands until the next operation replaces it.
func (p bindingPresence) writeFailedOperation(w io.Writer, term clistyle.Terminal) error {
	o := p.operation
	if o == nil || o.State != core.OperationFailed {
		return nil
	}
	next := ""
	if !o.recovering {
		next = "Try again: " + o.command(p.identity.Name)
	}
	return clistyle.WriteWarning(w, term, fmt.Sprintf("%s: the last %s failed. %s", p.identity.Name, o.Kind, o.Reason), next)
}

func (p bindingPresence) writeListRow(table *clistyle.Table, userHome string) {
	mark := p.mark()
	// Native binding_command/presentation.rs:418-422: a present address takes
	// its driver's token, a missing one stays a dimmed "-".
	address, cwd, addressToken := "-", "", clistyle.TokenDim
	if p.address != nil && p.driver != nil {
		_, id, _ := strings.Cut(*p.address, ":")
		address, addressToken = clistyle.Address(*p.driver, id), driverToken(string(*p.driver))
	}
	if p.pane != nil {
		cwd = clistyle.HomePath(p.pane.CWD, userHome)
	}
	cells := []clistyle.Cell{
		{Text: mark.Glyph(clistyle.CurrentGlyphs()), Token: mark.Token()},
		{Text: string(p.identity.Name)},
		{Text: address, Token: addressToken},
		{Text: cwd},
	}
	switch {
	case p.starting:
		table.AddNote("starting, agent not recorded yet", cells...)
	case p.resume != nil && p.resume.StaleAtMs != nil:
		note := "stale"
		if p.headless {
			note = "headless, stale"
		}
		table.AddAction(note, cells...)
	case p.resume != nil && mark != clistyle.MarkRunning || mark == clistyle.MarkPaused:
		name := string(p.identity.Name)
		word := core.CommandWord(name)
		if strings.HasPrefix(name, "-") {
			word = "-- " + word
		}
		action := clistyle.MarkResumable.Glyph(clistyle.CurrentGlyphs()) + " " + flavor.Binary + " resume " + word
		if mark == clistyle.MarkPaused && p.binding != nil && p.binding.Server.Host != "pty" {
			// Its shell has the terminal, so only the person can let it go on.
			action = flavor.Binary + " focus " + word + ", then fg"
			if p.session.Activity.HoldsTerminal {
				action = flavor.Binary + " restart " + word
			}
		}
		table.AddAction(action, cells...)
	case mark == clistyle.MarkIdle:
		table.AddAction("shell", cells...)
	case mark == clistyle.MarkRunning && p.headless:
		table.AddNote("headless"+p.waitNote(), cells...)
	case mark == clistyle.MarkRunning && p.driverSupport == "basic":
		table.AddNote(strings.TrimSuffix("basic, "+p.otherHost(), ", "), cells...)
	case mark == clistyle.MarkRunning && p.otherHost() != "":
		table.AddNote(p.otherHost(), cells...)
	default:
		table.AddRow(cells...)
	}
}

// otherHost names the host of a member that is not in tmux, or answers "".
func (p bindingPresence) otherHost() string {
	if p.binding == nil || p.binding.Server.Host == "tmux" {
		return ""
	}
	return p.binding.Server.Host
}

func (b bindingCLI) listTarget(ctx context.Context, target, socket string) output.Report {
	var entry bindingEntry
	var asPane bool
	// Native main registers every approved host's grammar before any command.
	approvals := host.ReadExternalApprovals(b.root)
	targets := approvals.Targets()
	err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		asPane, err = targets.AddressesPane(tx.Identities(), target)
		if err != nil || asPane {
			return err
		}
		if entry, err = readBindingEntry(tx, target, targets); err != nil || entry.identity == nil {
			return err
		}
		entry.operation, err = readOperation(tx, entry.identity.ID)
		return err
	})
	if err != nil {
		return bindingRejected(err)
	}
	if name := approvals.TargetHost(core.TargetText(target)); asPane && name != "" {
		return b.listExternalTarget(ctx, approvals, name, target)
	}
	if asPane {
		return b.listPaneTarget(ctx, target, socket)
	}
	if entry.identity == nil {
		return identityMissing(target)
	}
	rows, err := b.listRows(ctx, invocation{}, nil, []bindingEntry{entry}, listTargetOnly)
	if err != nil {
		return bindingRejected(err)
	}
	if len(rows) == 0 {
		return identityMissing(target)
	}
	row := rows[0]
	return bindingReport{document: struct {
		Target       string                   `json:"target"`
		Identity     identityDocument         `json:"identity"`
		Presence     string                   `json:"presence"`
		Pane         *bindingPaneDocument     `json:"pane"`
		Session      bindingSessionDocument   `json:"session"`
		Address      *string                  `json:"address"`
		Driver       *string                  `json:"driver"`
		Operation    *memberOperationDocument `json:"operation,omitempty"`
		Conflict     *bindingConflictDocument `json:"conflict,omitempty"`
		Marked       *bindingMarkedDocument   `json:"marked,omitempty"`
		Headless     bool                     `json:"headless,omitzero"`
		Wait         *headless.Wait           `json:"wait,omitempty"`
		QuestionLost bool                     `json:"questionLost,omitzero"`
	}{target, identityJSON(row.identity), row.presence, row.pane, row.session, row.address, row.driver, row.operation, row.conflict, row.marked, row.headless, row.wait, row.questionLost},
		render: row.writeDetail}
}

func rememberedDisplayFailure() *output.Failure {
	return bindingFailure("IDENTITY_ERROR", "Could not read remembered sessions.", 1)
}

func (p bindingPresence) mark() clistyle.Mark {
	if p.pane == nil {
		return clistyle.MarkOffline
	}
	if p.session.Activity.State == "paused" {
		return clistyle.MarkPaused
	}
	if p.starting || (p.binding != nil && p.binding.Session.RuntimeState == "running") || !core.ShellCommand(p.pane.Command) {
		return clistyle.MarkRunning
	}
	return clistyle.MarkIdle
}

func (p bindingPresence) waitNote() string {
	if p.wait == nil {
		return ""
	}
	return " · " + clistyle.Escape(p.wait.Line) + " (since " + time.UnixMilli(int64(p.wait.SinceMs)).Local().Format("Jan 2 15:04:05") + ")"
}

func (p bindingPresence) writeDetail(w io.Writer) error {
	address, pane, target, cwd, command := "-", "-", "-", "-", "-"
	if p.address != nil {
		address = *p.address
	}
	if p.pane != nil {
		pane, target, cwd, command = p.pane.ID, detailValue(p.pane.Target), detailValue(p.pane.CWD), p.pane.Command
	}
	state := p.mark().Glyph(clistyle.CurrentGlyphs()) + " " + p.presence
	if p.headless {
		state += ", headless" + p.waitNote()
	}
	if p.questionLost {
		state += ", a question was lost on restart"
	}
	fields := []clistyle.DetailField{
		{Label: "lifetime", Value: string(p.identity.Lifetime)},
		{Label: "state", Value: state},
		{Label: "address", Value: address},
		{Label: "pane", Value: pane},
		{Label: "target", Value: target},
		{Label: "cwd", Value: cwd},
		{Label: "command", Value: command},
	}
	term := outputTerminal(w)
	if err := clistyle.WriteDetail(w, term, string(p.identity.Name), fields); err != nil {
		return err
	}
	if err := p.conflict.writeWarning(w, term, p.identity.Name); err != nil {
		return err
	}
	if err := p.marked.writeWarning(w, term, p.identity.Name); err != nil {
		return err
	}
	if err := p.session.Learning.writeWarning(w, term, ""); err != nil {
		return err
	}
	if o := p.operation; o != nil && o.State == core.OperationDone && o.Reason != "" {
		// The member came back in another place.
		return clistyle.WriteWarning(w, term, fmt.Sprintf("The last %s is done. %s", o.Kind, o.Reason), "")
	}
	return p.writeFailedOperation(w, term)
}

func detailValue(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

func (b bindingCLI) listPaneTarget(ctx context.Context, target, socket string) output.Report {
	ref, failure := b.resolve(ctx, socket, target)
	if failure != nil {
		return failure
	}
	details := b.paneDetails(ctx, ref)
	if details == nil {
		return bindingPaneMissing(target)
	}
	var identity *identityDocument
	probe, err := b.host.ProbeBinding(ctx, ref)
	if err == nil && bindingPane(probe, ref) != nil {
		err := reconciled(b.store, identitySelection{claim: callerClaim{pane: ref}, probe: probe}).Read(ctx, func(tx ports.StoreTx) error {
			found, err := verifiedCaller(tx, callerClaim{pane: ref}, probe)
			if err == nil && found != nil {
				document := identityJSON(found)
				identity = &document
			}
			return err
		})
		if err != nil {
			return bindingRejected(err)
		}
	}
	return paneTargetReport(target, identity, bindingPaneJSON(ref.PaneID, details))
}

// listExternalTarget is native binding list for a target in an approved
// external host's syntax: preflight resolve_target, then pane_presence
// (shared resolveExternalTarget), reported as Report::Pane with the host's
// pane observation (an external host's location names only the host).
// It leaves out the remembered session that native reads for the human view of
// an identified pane.
func (b bindingCLI) listExternalTarget(ctx context.Context, approvals host.ExternalApprovals, name, target string) output.Report {
	presence, failure := resolveExternalTarget(ctx, b.root, b.store, approvals, name, target)
	if failure != nil {
		return failure
	}
	pane := externalPaneDocument(name, presence.pane)
	var identity *identityDocument
	if presence.active.identity != nil {
		document := identityJSON(presence.active.identity)
		identity = &document
	}
	return paneTargetReport(target, identity, pane)
}

// externalPaneDocument is native pane_document for an external host's pane
// observation: only the host as its location.
func externalPaneDocument(name string, observed host.ExternalPane) *bindingPaneDocument {
	pane := &bindingPaneDocument{ID: observed.ID, Command: observed.Command, CWD: observed.CWD,
		Location: &bindingLocationDocument{Host: name}, AgentName: observed.AgentName}
	if observed.Target != nil {
		pane.Target = *observed.Target
	}
	return pane
}

func paneTargetReport(target string, identity *identityDocument, pane *bindingPaneDocument) output.Report {
	return bindingReport{document: struct {
		Target   string               `json:"target"`
		Identity *identityDocument    `json:"identity"`
		Pane     *bindingPaneDocument `json:"pane"`
	}{target, identity, pane}, render: func(w io.Writer) error {
		if identity != nil {
			member := &core.Identity{ID: identity.ID, Name: identity.Name, CanonicalName: identity.CanonicalName, Lifetime: identity.Lifetime}
			return (bindingPresence{identity: member, pane: pane, presence: "active"}).writeDetail(w)
		}
		term := outputTerminal(w)
		fields := []clistyle.DetailField{
			{Label: "target", Value: detailValue(pane.Target)},
			{Label: "cwd", Value: detailValue(pane.CWD)},
			{Label: "command", Value: pane.Command},
		}
		if err := clistyle.WriteDetail(w, term, pane.ID, fields); err != nil {
			return err
		}
		return clistyle.WriteHint(w, term, fmt.Sprintf(flavor.Binary+" add %s <name>", pane.ID))
	}}
}

// callerRuntimeState is whoami's sessionState for the caller's binding:
// native process/runtime.rs binding_runtime (:253-297), the observed runtime
// of the recorded key, which never repairs the stored session.
func callerRuntimeState(ctx context.Context, bound core.Binding,
	process func(context.Context, int) (runtime.Observation, error), ancestry func(context.Context, int, int, int) (bool, error),
) string {
	session := bound.Session
	state := session.RuntimeState
	if state != "running" && state != "ended" {
		state = "unknown"
	}
	if session.Runtime == nil {
		if state == "running" {
			return "unknown"
		}
		return state
	}
	if process == nil {
		return "unknown"
	}
	observe := func(recorded core.ProcessIncarnation) runtime.State {
		if recorded.PID == 0 || recorded.PID > math.MaxInt32 {
			return runtime.Unknown
		}
		observed, err := process(ctx, int(recorded.PID))
		if err != nil {
			return runtime.Unknown
		}
		return observed.Match(runtime.Incarnation{PID: int(recorded.PID), Start: recorded.StartIdentity})
	}
	afterEnd := state == "ended" || state == "unknown" && session.LastTransition != nil && *session.LastTransition == "ended"
	switch observe(*session.Runtime) {
	case runtime.Alive:
		if afterEnd {
			// A provider session may end while its pane runtime still accepts
			// input; only a key that still descends from the pane runs.
			pane := int(bound.PanePID)
			state = "unknown"
			if ancestry != nil && pane > 0 && bound.PanePID <= math.MaxInt32 {
				if within, err := ancestry(ctx, int(session.Runtime.PID), pane, pane); err == nil && within {
					state = "running"
				}
			}
		}
	case runtime.Gone:
		state = "ended"
	default:
		state = "unknown"
	}
	if state == "running" && session.LaunchOwner != nil && observe(*session.LaunchOwner) != runtime.Alive {
		state = "unknown"
	}
	return state
}
