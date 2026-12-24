package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type callerDiscovery func(context.Context, string, uint64, string, int) (tmux.PaneSnapshot, error)

// callerSelector resolves the caller before verifying a binding. Host I/O is kept outside
// the storage transaction, and explicit identity selectors never call it.
type callerSelector struct {
	ancestry ports.Process
	discover callerDiscovery
	lookup   func(string) (string, bool)
	probe    func(context.Context, ports.PaneRef) (core.EndpointProbe, error)
	// snapshot observes the caller's own pane like native current_snapshot
	// (server identity, then one scoped list-panes); probe stays the
	// recorded-binding probe. A selector without one observes with probe.
	snapshot func(context.Context, ports.PaneRef) (core.EndpointProbe, error)
	// hookClaim remembers checkHookClaim's settled answer for this process.
	hookClaim *hookClaimAnswer
	// tmuxOwned remembers onTmuxTerminal's proof for this process.
	tmuxOwned *bool
	// external observes an implicit caller in an approved external host's
	// pane (observeImplicitCaller); handled is false when tmux owns it.
	external callerObservation
	// selectExternal makes external's host choice alone and returns the
	// observation in the chosen host (selectImplicitCaller).
	selectExternal func(context.Context) (callerObservation, *output.Failure)
}

// callerObservation observes an implicit caller in an external host's pane.
type callerObservation func(context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool)

func newTmuxClient() (tmux.Client, error) {
	path, err := exec.LookPath("tmux")
	if err != nil {
		return tmux.Client{}, err
	}
	return tmux.Client{Path: path, Process: process.Runner{}}, nil
}

func systemCaller(client func() (tmux.Client, error)) callerSelector {
	return callerSelector{
		hookClaim: new(hookClaimAnswer),
		tmuxOwned: new(bool),
		lookup:    invoke.LookupEnv,
		ancestry:  process.Runner{},
		discover: func(ctx context.Context, socket string, serverPID uint64, pane string, processID int) (tmux.PaneSnapshot, error) {
			tmuxClient, err := client()
			if err != nil {
				return tmux.PaneSnapshot{}, err
			}
			return tmuxClient.DiscoverCaller(ctx, socket, serverPID, pane, processID)
		},
		probe: func(ctx context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
			tmuxClient, err := client()
			if err != nil {
				return core.EndpointProbe{}, err
			}
			return tmuxClient.ProbeBinding(ctx, pane)
		},
		snapshot: func(ctx context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
			tmuxClient, err := client()
			if err != nil {
				return core.EndpointProbe{}, err
			}
			return tmuxClient.SnapshotPane(ctx, pane)
		},
	}
}

// Caller kinds (whoami --json callerKind, contracts/identity-status-v1.md).
const (
	callerHuman   = "human"
	callerAgent   = "agent"
	callerUnknown = "unknown"
)

// callerKind is native Registry::caller_is_human as a three-way verdict:
// agent when TMT_AGENT is present (even empty: doubt is not human), a
// provider session variable is set, or a provider executable is in the
// bounded ancestry of pid; unknown when that ancestry cannot be read within
// budget; human otherwise. It reads no pane, binding or provider settings.
func (s callerSelector) callerKind(ctx context.Context, pid int, budget time.Duration) string {
	kind, _ := s.callerEvidence(ctx, pid, budget)
	return kind
}

func (s callerSelector) callerEvidence(ctx context.Context, pid int, budget time.Duration) (string, []string) {
	if s.lookup == nil {
		return callerUnknown, nil
	}
	if _, marked := s.lookup("TMT_AGENT"); marked || drivers.HasSessionEnvironment(s.lookup) {
		return callerAgent, nil
	}
	if s.ancestry == nil {
		return callerUnknown, nil
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	observer := runtime.Observer{Process: s.ancestry}
	table, err := observer.ReadCallerProcessTable(ctx)
	if err != nil {
		return callerUnknown, nil
	}
	chain, err := table.Commands(pid)
	if err != nil || ctx.Err() != nil {
		return callerUnknown, nil
	}
	providers := drivers.NativeExecutables()
	if slices.ContainsFunc(chain, func(command string) bool { return slices.Contains(providers[:], command) }) {
		return callerAgent, nil
	}
	return callerHuman, chain
}

// isPerson reports whether the user calls from their own terminal. Doubt is no.
func (s callerSelector) isPerson(ctx context.Context) bool {
	return s.callerKind(ctx, os.Getpid(), time.Second) == callerHuman
}

// userOnly refuses a change of who the user is, with the command for them.
func userOnly(message, command string) *output.Failure {
	failure := bindingFailure(core.HumanRequired, message, 5)
	failure.Suggestion = "The user can run: " + flavor.Binary + " " + command
	return failure
}

// mayPromptUpgrade mirrors native preview::can_prompt_upgrade: only an
// interactive human caller is offered a prompt.
func (s callerSelector) mayPromptUpgrade(ctx context.Context, interaction clistyle.Interaction, pid int) bool {
	if interaction.Prompt() != clistyle.Interactive || !interaction.Stdout {
		return false
	}
	return s.callerKind(ctx, pid, 3*time.Second) == callerHuman
}

type identitySelection struct {
	explicit *string
	claim    callerClaim
	probe    core.EndpointProbe
}

func (s callerSelector) selectIdentity(ctx context.Context, inv invocation) (identitySelection, *output.Failure) {
	if name, present := inv.options["identity"]; present {
		return identitySelection{explicit: &name}, nil
	}
	// Native identity_context.rs select (:117-137): a shared runtime host's
	// pane must not become the caller's identity.
	if failure := requireIndependentHost(ctx, ""); failure != nil {
		return identitySelection{}, failure
	}
	claim, probe, failure := s.observe(ctx)
	return identitySelection{claim: claim, probe: probe}, failure
}

// selectRequiredIdentity is native identity_context::required
// (identity_context.rs:80-89): a caller pane the host cannot resolve (a
// stale, aliased or foreign claim) is no pane, so the command requires an
// identity rather than reporting the pane.
func (s callerSelector) selectRequiredIdentity(ctx context.Context, inv invocation) (identitySelection, *output.Failure) {
	selected, failure := s.selectIdentity(ctx, inv)
	if failure != nil && failure.Code == "PANE_NOT_FOUND" {
		return identitySelection{}, identityRequired()
	}
	return selected, failure
}

type callerClaim struct {
	pane      ports.PaneRef
	serverPID uint64
	server    core.ServerEvidence
	process   core.ProcessIncarnation
}

func (s callerSelector) observe(ctx context.Context) (callerClaim, core.EndpointProbe, *output.Failure) {
	if s.external != nil {
		if claim, probe, failure, handled := s.external(ctx); handled {
			return claim, probe, failure
		}
	}
	claim, probe, failure, _ := s.observeCaller(ctx)
	return claim, probe, failure
}

// observeCaller preserves whether the one-shot endpoint probe actually ran.
func (s callerSelector) observeCaller(ctx context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
	claim, probe, failure, probed, _ := s.observeCallerWith(ctx, false, true)
	return claim, probe, failure, probed
}

// observeCallerWithError preserves explicit unobserved callers and probe errors.
func (s callerSelector) observeCallerWithError(ctx context.Context, retry bool) (callerClaim, core.EndpointProbe, *output.Failure, bool, error) {
	return s.observeCallerWith(ctx, retry, false)
}

// observeCallerWith observes the caller's pane. A command (talk, terminal)
// reads it through the endpoint snapshot like native current_snapshot; a
// provider callback probes it without initializing a server's TMT
// identity, so a pane on an unregistered server stays unproved there, as
// native answers such a callback {} (TestPrivateAgyUnboundRememberedStartupMatchesNative).
func (s callerSelector) observeCallerWith(ctx context.Context, retry, snapshot bool) (callerClaim, core.EndpointProbe, *output.Failure, bool, error) {
	if s.lookup == nil || s.probe == nil {
		return callerClaim{}, core.EndpointProbe{}, identityRequired(), false, nil
	}
	claim, failure, discoveryErr := resolveCallerClaimDiscovery(ctx, s.lookup, s.discover)
	if failure != nil {
		if errors.Is(discoveryErr, tmux.ErrCallerUnobserved) {
			return callerClaim{}, core.EndpointProbe{}, failure, false, discoveryErr
		}
		return callerClaim{}, core.EndpointProbe{}, failure, false, nil
	}
	if snapshot && claim.process.PID == 0 && s.discover != nil {
		// Native caller.rs resolve checks supplied TMUX and TMUX_PANE with
		// one display-message on the claimed pane (claims_pane) and fails
		// closed when it is not the claimed pane on the claimed server.
		seen, err := s.discover(ctx, claim.pane.Server, claim.serverPID, claim.pane.PaneID, os.Getpid())
		if err != nil || seen.Pane != claim.pane || seen.Server.PID != claim.serverPID {
			return callerClaim{}, core.EndpointProbe{}, callerPaneMissing(), true, err
		}
	}
	if !snapshot && retry {
		if failure, probed, err := s.checkHookClaim(ctx, claim); failure != nil {
			return callerClaim{}, core.EndpointProbe{}, failure, probed, err
		}
	}
	observed, failure, err := s.probeCallerPane(ctx, claim, retry, snapshot)
	if failure != nil {
		return callerClaim{}, core.EndpointProbe{}, failure, true, err
	}
	return claim, observed, nil, true, nil
}

// checkHookClaim checks a callback's supplied TMUX and TMUX_PANE once,
// before any wait: native observed_hook_pane asks Host::caller_pane first
// (provider_hook_command.rs :1153), whose one display-message compares the
// pane, the socket path as text and the server (tmux/caller.rs resolve
// :104-131). Every mismatch or failed command there is no pane at all
// (tmux/mod.rs optional_observation :827-833) and the callback ends as one
// with no caller, quietly (Caller::Unobserved); a failed cleanup, a denied
// socket and a deadline already past stay the pane's failure
// (CallerProbeFailure::Pane :1153-1161). The snapshot wait is for a claim
// that passed. A claim that discovery already proved is not asked again.
//
// One callback is one process, and native asks once per event
// (provider_hook_command.rs verified_caller :1636-1651, returning at once
// for Caller::Unobserved). A start observes its caller on two routes here
// (the callback's own and the start context's), which do not share an
// observation, so the settled answer for the same complete claim is
// remembered for the process; an error is not remembered.
func (s callerSelector) checkHookClaim(ctx context.Context, claim callerClaim) (*output.Failure, bool, error) {
	if claim.process.PID != 0 || s.discover == nil {
		return nil, false, nil
	}
	if s.hookClaim != nil {
		s.hookClaim.mu.Lock()
		defer s.hookClaim.mu.Unlock()
		if s.hookClaim.settled && s.hookClaim.pane == claim.pane && s.hookClaim.serverPID == claim.serverPID {
			if s.hookClaim.holds {
				return nil, true, nil
			}
			return identityRequired(), false, nil
		}
	}
	seen, err := s.discover(ctx, claim.pane.Server, claim.serverPID, claim.pane.PaneID, os.Getpid())
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) || tmux.PaneLookupSocketPermissionDenied(ctx, claim.pane.Server, err) {
		return callerPaneMissing(), true, err
	}
	holds := err == nil && seen.Pane == claim.pane && seen.Server.PID == claim.serverPID
	if !holds && ctx.Err() != nil {
		return callerPaneMissing(), true, ctx.Err()
	}
	if s.hookClaim != nil {
		s.hookClaim.settled, s.hookClaim.holds = true, holds
		s.hookClaim.pane, s.hookClaim.serverPID = claim.pane, claim.serverPID
	}
	if holds {
		return nil, true, nil
	}
	return identityRequired(), false, nil
}

type hookClaimAnswer struct {
	mu        sync.Mutex
	settled   bool
	holds     bool
	pane      ports.PaneRef
	serverPID uint64
}

// hookSnapshotPollStep is native provider_hook_command.rs PANE_SNAPSHOT_POLL_STEP.
const hookSnapshotPollStep = 10 * time.Millisecond

// observeHook is native observe_pane_snapshot_with for a provider callback's
// caller: the snapshot is retried every 10 ms until the hook deadline while
// the pane is missing from it or the tmux command fails (native
// retryable_snapshot_error); every other failure ends at once.
func (s callerSelector) observeHook(ctx context.Context) (callerClaim, core.EndpointProbe, *output.Failure) {
	claim, probe, failure, _ := s.observeHookCaller(ctx)
	return claim, probe, failure
}

// observeHookCaller is observeHook that also reports whether a caller pane was
// claimed: native observed_hook_pane gives Caller::Unobserved for a callback
// with no pane to observe, and a failure once a claimed pane cannot be proved.
func (s callerSelector) observeHookCaller(ctx context.Context) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
	claim, probe, failure, probed, _ := s.observeCallerWithError(ctx, true)
	return claim, probe, failure, probed
}

func (s callerSelector) observeHookPane(ctx context.Context, claim callerClaim) (core.EndpointProbe, *output.Failure) {
	probe, failure, _ := s.probeCallerPane(ctx, claim, true, false)
	return probe, failure
}

var errPinnedCallerPanePID = errors.New("pinned tmux caller pane PID changed")

func (s callerSelector) probeCallerPane(ctx context.Context, claim callerClaim, retry, snapshot bool) (core.EndpointProbe, *output.Failure, error) {
	observe := s.probe
	if snapshot && s.snapshot != nil {
		observe = s.snapshot
	}
	for {
		observed, err := observe(ctx, claim.pane)
		if err == nil && observed.Server.ID != "" && observed.Server.StartTime != "" && claim.matchesProbe(observed) {
			return observed, nil, nil
		}
		if !retry {
			return core.EndpointProbe{}, callerPaneMissing(), err
		}
		if err == nil && claim.pinnedPanePIDChanged(observed) {
			return core.EndpointProbe{}, callerPaneMissing(), errPinnedCallerPanePID
		}
		missing := err == nil && !slices.ContainsFunc(observed.Panes, func(pane core.PaneObservation) bool {
			return pane.ID == claim.pane.PaneID
		})
		deadline, bounded := ctx.Deadline()
		if !missing && !tmux.IsCommandFailure(err) || !bounded {
			return core.EndpointProbe{}, callerPaneMissing(), err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return core.EndpointProbe{}, callerPaneMissing(), err
		}
		select {
		case <-ctx.Done():
			return core.EndpointProbe{}, callerPaneMissing(), err
		case <-time.After(min(remaining, hookSnapshotPollStep)):
		}
	}
}

func resolveCallerClaim(ctx context.Context, lookup func(string) (string, bool), discover callerDiscovery) (callerClaim, *output.Failure) {
	claim, failure, _ := resolveCallerClaimDiscovery(ctx, lookup, discover)
	return claim, failure
}

func resolveCallerClaimDiscovery(ctx context.Context, lookup func(string) (string, bool), discover callerDiscovery) (callerClaim, *output.Failure, error) {
	raw, _ := lookup("TMUX")
	pane, _ := lookup("TMUX_PANE")
	if raw != "" && pane != "" {
		if claim, ok := parseCallerClaim(raw, pane); ok {
			return claim, nil, nil
		}
		return callerClaim{}, callerPaneMissing(), nil
	}
	if pane != "" && !validCallerPane(pane) {
		return callerClaim{}, callerPaneMissing(), nil
	}
	var socket string
	var pid uint64
	if raw != "" {
		var valid bool
		socket, pid, _, valid = parseTmuxClaim(raw)
		if !valid {
			return callerClaim{}, callerPaneMissing(), nil
		}
	}
	var discoveryErr error
	if discover != nil {
		snapshot, err := discover(ctx, socket, pid, pane, os.Getpid())
		discoveryErr = err
		if err == nil && ctx.Err() == nil &&
			filepath.IsAbs(snapshot.Pane.Server) && snapshot.Server.Socket == snapshot.Pane.Server &&
			snapshot.Server.Host == "tmux" && snapshot.Server.PID != 0 && snapshot.Server.StartTime != "" &&
			validCallerPane(snapshot.Pane.PaneID) && snapshot.Process.PID != 0 && snapshot.Process.StartIdentity != "" &&
			(socket == "" || snapshot.Pane.Server == socket && snapshot.Server.PID == pid) &&
			(pane == "" || snapshot.Pane.PaneID == pane) {
			return callerClaim{pane: snapshot.Pane, serverPID: snapshot.Server.PID, server: snapshot.Server, process: snapshot.Process}, nil, nil
		}
	}
	if raw == "" && pane == "" {
		return callerClaim{}, identityRequired(), discoveryErr
	}
	return callerClaim{}, callerPaneMissing(), discoveryErr
}

func (c callerClaim) matchesProbe(probe core.EndpointProbe) bool {
	if probe.State != core.EndpointProbeLive ||
		probe.Server.Host != "tmux" || probe.Server.Socket != c.pane.Server || probe.Server.PID != c.serverPID {
		return false
	}
	for _, pane := range probe.Panes {
		if pane.ID == c.pane.PaneID && pane.PID > 0 {
			return c.matchesEndpoint(probe.Server, &pane)
		}
	}
	return false
}

// pinnedPanePIDChanged recognizes a replacement only on the exact discovered server and pane.
func (c callerClaim) pinnedPanePIDChanged(probe core.EndpointProbe) bool {
	if !validHookIncarnation(c.process) || c.server.ID == "" ||
		probe.State != core.EndpointProbeLive || !c.matchesServer(probe.Server) || len(probe.Panes) != 1 {
		return false
	}
	pane := probe.Panes[0]
	return pane.ID == c.pane.PaneID && pane.PID != c.process.PID && pane.Incarnation != nil &&
		validHookIncarnation(core.ProcessIncarnation{PID: pane.PID, StartIdentity: *pane.Incarnation})
}

func (c callerClaim) matchesEndpoint(server core.ServerEvidence, pane *core.PaneObservation) bool {
	if c.process.PID == 0 {
		return true
	}
	return c.matchesServer(server) && pane.PID == c.process.PID &&
		pane.Incarnation != nil && *pane.Incarnation == c.process.StartIdentity
}

func (c callerClaim) matchesServer(server core.ServerEvidence) bool {
	expected := c.server
	if expected.ID == "" {
		expected.ID = server.ID
	}
	return expected == server
}

func parseCallerClaim(tmux, pane string) (callerClaim, bool) {
	if !validCallerPane(pane) {
		return callerClaim{}, false
	}
	socket, pid, _, ok := parseTmuxClaim(tmux)
	if !ok {
		return callerClaim{}, false
	}
	return callerClaim{pane: ports.PaneRef{Server: socket, PaneID: pane}, serverPID: pid}, true
}

func validCallerPane(pane string) bool {
	return strings.HasPrefix(pane, "%") && decimalText(pane[1:])
}

func parseTmuxClaim(tmux string) (socket string, pid uint64, session string, ok bool) {
	// The socket itself may contain commas. Parse the two fields after it
	// from the right and never fall back to the default server.
	last := strings.LastIndexByte(tmux, ',')
	if last < 0 || !decimalText(tmux[last+1:]) {
		return "", 0, "", false
	}
	server, session := tmux[:last], tmux[last+1:]
	first := strings.LastIndexByte(server, ',')
	if first < 0 {
		return "", 0, "", false
	}
	socket, rawPID := server[:first], server[first+1:]
	if !filepath.IsAbs(socket) || !utf8.ValidString(socket) || strings.ContainsRune(socket, 0) || !decimalText(rawPID) {
		return "", 0, "", false
	}
	pid, err := strconv.ParseUint(rawPID, 10, 31)
	if err != nil || pid == 0 {
		return "", 0, "", false
	}
	return socket, pid, session, true
}

func decimalText(value string) bool {
	return value != "" && strings.IndexFunc(value, func(ch rune) bool { return ch < '0' || ch > '9' }) == -1
}

func callerPaneMissing() *output.Failure {
	return &output.Failure{Code: "PANE_NOT_FOUND", Message: "Could not verify the caller pane.", Status: 3}
}

func verifiedCaller(tx ports.StoreTx, claim callerClaim, probe core.EndpointProbe) (*core.Identity, error) {
	key := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	binding, err := tx.Bindings().FindByEndpoint(key)
	if err != nil || binding == nil || binding.EndpointKey() != key {
		return nil, err
	}
	identity, err := tx.Identities().FindByID(binding.IdentityID)
	if err != nil || identity == nil {
		return nil, err
	}
	state, pane := core.EvaluateBinding(*identity, binding, probe)
	if state != core.BindingActive || pane == nil || binding.PaneIncarnation != nil && pane.Incarnation == nil && !pane.Kept {
		return nil, nil
	}
	return identity, nil
}
