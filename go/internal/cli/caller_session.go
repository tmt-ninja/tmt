package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native tmt-cli caller_session_command.rs: optional post-output discovery of
// the provider conversation a command runs in. Environment coordinates never
// grant authority; only the verified worker records a session.

const callerSessionBudget = 500 * time.Millisecond

// callerSessionLayers are native REFUSAL_LAYERS: the only text a refusal
// hint or a worker diagnostic may carry.
var callerSessionLayers = []string{
	"environment", "native-admission", "binding", "main-provider", "replacement", "storage",
	"stale-commit", "budget", "worker", "provider-configuration", "provider-index-unavailable",
	"provider-index-shape", "provider-header-unavailable", "provider-header-shape", "provider-not-root",
}

// learnsCallerSession is native main.rs learn_session: every invocation but
// help, version, provider and digest hooks, the hook flusher, the reply and
// request workers, MCP and the API. The local host list also skips discovery.
func learnsCallerSession(inv invocation) bool {
	if isHostList(inv.path) || inv.help || inv.version || len(inv.path) == 0 {
		return false
	}
	switch inv.path[0] {
	case "__hook", "__rule-hook", "__digest-hook", "__flush", "__member-operation", takeOverCommand, "__clock", "__headless", "__reply-notice-worker", "__request-observer", "mcp", "api":
		return false
	}
	return true
}

// observeCallerSession is native observe: it runs after the command's
// result was written, and says why nothing was recorded only when
// TMT_CALLER_SESSION_DEBUG=1.
func (app application) observeCallerSession(ctx context.Context, stdout, stderr io.Writer) {
	if buffered, ok := stdout.(interface{ Flush() error }); ok {
		_ = buffered.Flush()
	}
	if layer := app.observeCallerSessionWith(ctx, process.Runner{}); layer != "" {
		debugCallerSessionRefusal(stderr, layer)
	}
}

func debugCallerSessionRefusal(stderr io.Writer, layer string) {
	if value, _ := invoke.LookupEnv("TMT_CALLER_SESSION_DEBUG"); value != "1" {
		return
	}
	_ = clistyle.WriteWarning(stderr, outputTerminal(stderr), "caller session not recorded: "+layer, "")
}

type postCommandStep uint8

const (
	postCommandCallerSession postCommandStep = iota + 1
	postCommandWorkspace
)

// postCommandSteps is native main.rs's order after a command's output:
// caller-session discovery before the workspace refresh.
func postCommandSteps(learn, refresh bool) []postCommandStep {
	var steps []postCommandStep
	if learn {
		steps = append(steps, postCommandCallerSession)
	}
	if refresh {
		steps = append(steps, postCommandWorkspace)
	}
	return steps
}

type callerSessionCandidate struct {
	harness core.DriverName
	session core.CallerSession
}

// callerSessionHarnesses are the first-party runtimes with a caller-session
// marker, in native registry order.
var callerSessionHarnesses = []struct {
	name   core.DriverName
	marker func(func(string) (string, bool)) core.CallerSessionMarker
}{
	{core.DriverClaude, claude.CallerSessionMarker},
	{core.DriverCodex, codex.CallerSessionMarker},
	{core.DriverAgy, agy.CallerSessionMarker},
	{core.DriverName("pi"), pi.CallerSessionMarker},
}

// callerSessionCoordinates is native caller_coordinates and select_markers:
// an invalid marker or two valid ones refuse as "environment".
func callerSessionCoordinates(lookup func(string) (string, bool)) (*callerSessionCandidate, string) {
	var selected *callerSessionCandidate
	conflict := false
	for _, harness := range callerSessionHarnesses {
		marker := harness.marker(lookup)
		switch marker.State {
		case core.CallerSessionInvalid:
			return nil, "environment (invalid " + string(harness.name) + " marker)"
		case core.CallerSessionValid:
			conflict = conflict || selected != nil
			selected = &callerSessionCandidate{harness: harness.name, session: marker.Session}
		}
	}
	if conflict {
		return nil, "environment (conflicting caller sessions)"
	}
	return selected, ""
}

func (app application) observeCallerSessionWith(ctx context.Context, runner ports.Process) string {
	candidate, refused := callerSessionCoordinates(invoke.LookupEnv)
	if refused != "" || candidate == nil {
		return refused
	}
	deadline := time.Now().Add(callerSessionBudget)
	homeDir := invoke.UserHomeDir
	if candidate.harness == core.DriverCodex {
		homeDir = invoke.HomeDir
	}
	userHome, err := homeDir()
	if err != nil {
		return "storage"
	}
	root, err := home.Resolve(invoke.LookupEnv, userHome)
	if err != nil {
		return "storage"
	}
	// Only ProcessMain, the executable's own entry, spawns the worker: an
	// in-process caller's (a test's) executable is not tmt.
	executable := app.hookFlusherExecutable
	if !app.processEntry || executable == "" {
		return "worker"
	}
	ctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	return observeCallerSessionCandidate(ctx, runner, *candidate, callerSessionDiscovery{
		root: root, executable: executable, deadline: deadline, nowMs: uint64(time.Now().UnixMilli()),
	}, func() callerSessionEnvironment { return readCallerSessionEnvironment(root, invoke.LookupEnv) })
}

type callerSessionDiscovery struct {
	root       home.Root
	executable string
	deadline   time.Time
	nowMs      uint64
}

// observeCallerSessionCandidate is native observe_candidate: an agreeing
// stored observation ends discovery; otherwise the caller's pane locators or
// host schedule one verified worker unless a fresh refusal hint suppresses
// it. Only the stored session, not the worker's exit, counts as recorded.
func observeCallerSessionCandidate(ctx context.Context, runner ports.Process, candidate callerSessionCandidate,
	discovery callerSessionDiscovery, callerEnvironment func() callerSessionEnvironment,
) string {
	recorded := func() (bool, error) {
		return storage.ObservesProviderSession(ctx, discovery.root, candidate.harness, candidate.session.Session)
	}
	if observed, err := recorded(); err != nil {
		return "storage"
	} else if observed {
		return ""
	}
	caller := callerEnvironment()
	key, layer := caller.refusalKey(ctx, discovery.root, candidate)
	if layer != "" {
		return layer
	}
	refusals := runtime.CallerRefusalsIn(discovery.root.Dir)
	if layer, ok := refusals.Lookup(key, discovery.nowMs); ok && slices.Contains(callerSessionLayers, layer) {
		return layer
	}
	remaining := time.Until(discovery.deadline).Milliseconds()
	if remaining <= 0 {
		return "budget"
	}
	result, err := runner.Run(ctx, ports.ProcessSpec{
		Path: discovery.executable,
		Args: []string{"__hook", string(candidate.harness), "--worker", "--caller-session",
			"--work-budget-ms", strconv.FormatInt(remaining, 10)},
		Env: os.Environ(), Timeout: time.Duration(remaining) * time.Millisecond, MaxOut: 256,
	})
	if err == nil && result.ExitCode == 0 {
		return ""
	}
	if observed, readErr := recorded(); readErr == nil && observed {
		return ""
	}
	layer = "worker"
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		layer = "budget"
	}
	for _, known := range callerSessionLayers {
		if bytes.Equal(result.Stderr, []byte("warning: caller session not recorded: "+known+"\n")) {
			layer = known
			break
		}
	}
	// Time that ran out says something about the moment, not about the caller:
	// the next command tries again.
	if layer != "budget" {
		refusals.Remember(key, layer, discovery.nowMs)
	}
	return layer
}

// callerSessionEnvironment is native CallerEnvironment::approved: the raw
// tmux variables, the set non-empty caller variables approved hosts declare
// plus the built-in host's, and the approved hosts' syntax.
type callerSessionEnvironment struct {
	tmux, pane *string
	driverEnv  map[string]string
	hosts      []host.CallerHost
	targets    core.HostTargets
}

func readCallerSessionEnvironment(root home.Root, lookup func(string) (string, bool)) callerSessionEnvironment {
	approvals := host.ReadExternalApprovals(root)
	env := callerSessionEnvironment{driverEnv: map[string]string{}, hosts: approvals.CallerHosts(), targets: approvals.Targets()}
	raw := func(name string) *string {
		if value, ok := lookup(name); ok {
			return &value
		}
		return nil
	}
	env.tmux, env.pane = raw("TMUX"), raw("TMUX_PANE")
	declared := []string{"TMT_PTY_PANE", "TMT_PTY_SOCKET"}
	for _, record := range env.hosts {
		declared = append(declared, record.CallerEnv...)
	}
	for _, name := range declared {
		if value, ok := lookup(name); ok && value != "" {
			env.driverEnv[name] = value
		}
	}
	return env
}

func (e callerSessionEnvironment) namesTmux() bool {
	return e.tmux != nil && *e.tmux != "" || e.pane != nil && *e.pane != ""
}

// namedHost is native named_host: the one approved external host the caller
// variables name, and whether tmux is named beside it. Several hosts, or a
// built-in pty pane beside an external host, name none.
func (e callerSessionEnvironment) namedHost() (record *host.CallerHost, nested bool) {
	var named []host.CallerHost
	for _, candidate := range e.hosts {
		if slices.ContainsFunc(candidate.CallerEnv, func(name string) bool { _, set := e.driverEnv[name]; return set }) {
			named = append(named, candidate)
		}
	}
	_, ptyPane := e.driverEnv["TMT_PTY_PANE"]
	_, ptySocket := e.driverEnv["TMT_PTY_SOCKET"]
	if ptyPane || ptySocket || len(named) != 1 {
		return nil, false
	}
	return &named[0], e.namesTmux()
}

// paneLocators is native pane_locators: the tmux pane with its selected
// server socket, then each caller value another host recognizes as a pane ID.
func (e callerSessionEnvironment) paneLocators() []storage.CallerLocator {
	var locators []storage.CallerLocator
	if e.pane != nil && validCallerPane(*e.pane) {
		var socket *string
		selected := true
		if e.tmux != nil && *e.tmux != "" {
			parsed, _, _, ok := parseTmuxClaim(*e.tmux)
			socket, selected = &parsed, ok
		}
		if selected {
			locators = append(locators, storage.CallerLocator{Host: "tmux", Pane: *e.pane, Socket: socket})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(e.driverEnv)) {
		value := e.driverEnv[name]
		owner, ok := e.targets.PaneIDHost(value)
		locator := storage.CallerLocator{Host: owner, Pane: value}
		if ok && owner != "tmux" && !slices.ContainsFunc(locators, func(existing storage.CallerLocator) bool {
			return existing.Host == owner && existing.Pane == value && existing.Socket == nil
		}) {
			locators = append(locators, locator)
		}
	}
	return locators
}

// refusalKey is native observe_candidate's key selection: an external caller
// without pane locators, a nested tmux and external caller, or the binding
// the pane locators select. No driver or tmux command runs.
func (e callerSessionEnvironment) refusalKey(ctx context.Context, root home.Root, candidate callerSessionCandidate) (runtime.CallerRefusalKey, string) {
	harness, session, pid := candidate.harness, candidate.session.Session, candidate.session.RuntimePID
	record, nested := e.namedHost()
	locators := e.paneLocators()
	if record != nil && (nested || len(locators) == 0) {
		bindings, err := storage.CallerSessionHostBindings(ctx, root, record.Name)
		if err != nil {
			return runtime.CallerRefusalKey{}, "storage"
		}
		coordinates := e.callerCoordinates(*record, bindings)
		if !nested {
			if len(bindings) == 0 {
				return runtime.CallerRefusalKey{}, "binding"
			}
			return runtime.ExternalRefusalKey(harness, session, pid, coordinates), ""
		}
		tmux := callerSessionEnvironment{tmux: e.tmux, pane: e.pane}
		binding, err := storage.CallerSessionBinding(ctx, root, tmux.paneLocators())
		if err != nil {
			return runtime.CallerRefusalKey{}, "storage"
		}
		if binding == nil && len(bindings) == 0 {
			return runtime.CallerRefusalKey{}, "binding"
		}
		coordinates.Tmux, coordinates.Pane = e.tmux, e.pane
		return runtime.NestedRefusalKey(harness, session, pid, coordinates, binding), ""
	}
	if len(locators) == 0 {
		return runtime.CallerRefusalKey{}, "binding"
	}
	binding, err := storage.CallerSessionBinding(ctx, root, locators)
	if err != nil {
		return runtime.CallerRefusalKey{}, "storage"
	}
	if binding == nil {
		return runtime.CallerRefusalKey{}, "binding"
	}
	return runtime.BindingRefusalKey(harness, session, pid, *binding), ""
}

func (e callerSessionEnvironment) callerCoordinates(record host.CallerHost, bindings []core.BindingID) runtime.CallerCoordinates {
	coordinates := runtime.CallerCoordinates{Host: record.Name, Env: map[string]*string{}, Bindings: bindings}
	for _, name := range record.CallerEnv {
		coordinates.Env[name] = nil
		if value, ok := e.driverEnv[name]; ok {
			coordinates.Env[name] = &value
		}
	}
	return coordinates
}
