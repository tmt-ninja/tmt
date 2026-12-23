//go:build darwin || linux

package host

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const externalDiscoveryBudget = 2 * time.Second
const externalDiscoveryLimit = 256
const externalDisplayLimit = 1024

type ExternalDiscovery struct {
	Host       string
	Source     string
	Reason     string
	Socket     string
	Server     core.ProcessIncarnation
	Candidates []ExternalPane
	Truncated  bool
}

type ExternalPane struct {
	ID            string
	PID           uint64
	Process       core.ProcessIncarnation
	Target        *string
	Command       string
	CWD           string
	AgentName     *string
	Marker        *core.BindingMarker // nil only when the checked response has no marker
	TextTruncated bool
	Reason        string
}

// DiscoveryRefusal names a source that an implicit scan cannot observe.
type DiscoveryRefusal struct {
	Host   string
	Status string
	Reason string
}

// DiscoveryCallerRefusals uses the declared locators only. An approval gap
// can name a host but can never authorize calling its driver.
func (a ExternalApprovals) DiscoveryCallerRefusals(lookup func(string) (string, bool), namedTmux bool) (refused []DiscoveryRefusal, besideTmux *DiscoveryRefusal) {
	if a.unreadable {
		return []DiscoveryRefusal{{"tmux", "unknown", "driver_registry_unreadable"}}, nil
	}
	if lookup == nil {
		return nil, nil
	}
	var hosts []string
	var gap *DiscoveryRefusal
	for _, approval := range a.records {
		grammar, err := driverprotocol.GrammarFromCapabilities(&approval.caps)
		if err != nil || !slices.ContainsFunc(grammar.CallerEnv(), func(key string) bool {
			value, set := lookup(key)
			return set && value != ""
		}) {
			continue
		}
		hosts = append(hosts, approval.record.Name)
		if approval.reason != "" {
			gap = &DiscoveryRefusal{approval.record.Name, "unsupported", approval.reason}
		}
	}
	slices.Sort(hosts)
	hosts = slices.Compact(hosts)
	if len(hosts) > 1 {
		for _, host := range hosts {
			refused = append(refused, DiscoveryRefusal{host, "unknown", "ambiguous_caller_host"})
		}
		return refused, nil
	}
	if gap != nil {
		if namedTmux {
			return nil, gap
		}
		return []DiscoveryRefusal{*gap}, nil
	}
	return nil, nil
}

// HookCallerName names the approved external host whose pane owns a hook's
// caller. An empty name means that no approved locator is set. One host needs
// no process read. When a host runs inside another (Herdr in a Rex pane),
// both locators are set: each driver names its pane, and the nearest one on
// the caller's pinned ancestry owns it. False means doubt, and the hook refuses.
func (a ExternalApprovals) HookCallerName(ctx context.Context, runner ports.Process, processID int,
	lookup func(string) (string, bool),
) (string, bool) {
	var names []string
	for _, approval := range a.records {
		if approval.reason != "" {
			continue
		}
		grammar, err := driverprotocol.GrammarFromCapabilities(&approval.caps)
		if err != nil || grammar.Name() != approval.record.Name ||
			!slices.ContainsFunc(grammar.CallerEnv(), func(key string) bool {
				value, set := lookup(key)
				return set && value != ""
			}) {
			continue
		}
		if !slices.Contains(names, grammar.Name()) {
			names = append(names, grammar.Name())
		}
	}
	switch len(names) {
	case 0:
		return "", true
	case 1:
		return names[0], true
	}
	ctx, cancel := context.WithTimeout(ctx, externalFocusSelectionBudget)
	defer cancel()
	chain, err := (runtime.Observer{Process: runner}).PinnedCallerAncestry(ctx, processID)
	if err != nil {
		return "", false
	}
	// With no pane on the chain, any of the names lets the nested proof decide
	// between tmux and a refusal.
	nearest, depth, shared := names[0], len(chain), false
	for _, name := range names {
		caller, err := a.ReadHookCaller(ctx, runner, name, lookup)
		if err != nil {
			return "", false
		}
		if caller == nil {
			continue
		}
		index := slices.IndexFunc(chain, func(link runtime.Incarnation) bool { return uint64(link.PID) == caller.ShellPID() })
		switch {
		case index < 0 || index > depth:
		case index == depth:
			shared = true
		default:
			nearest, depth, shared = name, index, false
		}
	}
	return nearest, !shared && ctx.Err() == nil
}

// ContextExternalCallerWins is the caller-only part of native ordinary host
// selection. An external winner suppresses tmux context, without resolving
// an external server or asking for its snapshot. Its deadline is shared
// with the tmux proof.
func (a ExternalApprovals) ContextExternalCallerWins(ctx context.Context, runner ports.Process,
	pid int, tmuxPane core.ProcessIncarnation, lookup func(string) (string, bool),
) (bool, error) {
	nonempty := func(key string) (string, bool) {
		value, present := lookup(key)
		return value, present && value != ""
	}
	var names []string
	for _, approval := range a.records {
		if approval.reason == "" && slices.ContainsFunc(approval.caps.CallerEnv, func(key string) bool {
			_, present := nonempty(key)
			return present
		}) {
			names = append(names, approval.record.Name)
		}
	}
	if len(names) == 0 || ctx.Err() != nil {
		return false, nil
	}

	observer := runtime.Observer{Process: runner}
	if observer.CallerOnPaneTerminal(ctx, pid, runtime.Incarnation{PID: int(tmuxPane.PID), Start: tmuxPane.StartIdentity}) {
		return false, nil
	}
	chain, err := observer.PinnedCallerAncestry(ctx, pid)
	if err != nil {
		return false, contextCallerCleanupError(err)
	}
	winner := len(chain)
	for _, name := range names {
		if ctx.Err() != nil {
			return false, nil
		}
		caller, err := a.readApprovedCaller(ctx, runner, name, nonempty)
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return false, err
		}
		if caller != nil {
			depth := slices.IndexFunc(chain, func(link runtime.Incarnation) bool {
				return uint64(link.PID) == caller.ShellPID()
			})
			if depth >= 0 && depth < winner {
				winner = depth
			}
		}
	}
	prefix := externalContextCallerPrefix(chain, winner, tmuxPane)
	if len(prefix) == 0 || ctx.Err() != nil {
		return false, nil
	}
	pids := make([]int, len(prefix))
	for i, link := range prefix {
		pids[i] = link.PID
	}
	fresh, err := observer.ObserveStarts(ctx, pids)
	if err != nil {
		return false, contextCallerCleanupError(err)
	}
	return ctx.Err() == nil && !slices.ContainsFunc(prefix, func(link runtime.Incarnation) bool {
		return !fresh[link.PID].Same(link)
	}), nil
}

func externalContextCallerPrefix(chain []runtime.Incarnation, winner int, tmuxPane core.ProcessIncarnation) []runtime.Incarnation {
	if winner >= len(chain) {
		return nil
	}
	prefix := chain[:winner+1]
	if slices.ContainsFunc(prefix, func(link runtime.Incarnation) bool {
		return uint64(link.PID) == tmuxPane.PID && link.Start == tmuxPane.StartIdentity
	}) {
		return nil
	}
	return prefix
}

func contextCallerCleanupError(err error) error {
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return err
	}
	return nil
}

// ExternalHookCaller carries an approved driver's caller answer. Resolving a
// server or reading its pane is a separate operation for the elected host.
type ExternalHookCaller struct {
	driver *externalDriver
	pane   driverprotocol.CallerPane
}

func (a ExternalApprovals) ReadHookCaller(ctx context.Context, runner ports.Process, name string, lookup func(string) (string, bool)) (*ExternalHookCaller, error) {
	return a.readApprovedCaller(ctx, runner, name, func(key string) (string, bool) {
		value, set := lookup(key)
		return value, set && value != ""
	})
}

func (a ExternalApprovals) readApprovedCaller(ctx context.Context, runner ports.Process, name string, lookup func(string) (string, bool)) (*ExternalHookCaller, error) {
	driver, _, err := a.driverFor(ctx, runner, name)
	if err != nil {
		return nil, err
	}
	if driver == nil || !driver.supports(driverprotocol.OpCaller) {
		return nil, ErrDriverUnavailable
	}
	pane, err := driver.readCaller(ctx, lookup)
	if err != nil || pane == nil {
		return nil, err
	}
	return &ExternalHookCaller{driver: driver, pane: *pane}, nil
}

func (c *ExternalHookCaller) ShellPID() uint64 { return c.pane.ShellPID }

func (c *ExternalHookCaller) ResolveServer(ctx context.Context) (core.ServerEvidence, error) {
	return c.driver.callerFocusServer(ctx, core.ServerEvidence{Host: c.driver.record.Name, Socket: c.pane.Socket})
}

func (c *ExternalHookCaller) ProbeBinding(ctx context.Context, server core.ServerEvidence) (core.EndpointProbe, error) {
	if !validFocusServer(server) || !core.ValidUUID(server.ID) ||
		server.Host != c.driver.record.Name || server.Socket != c.pane.Socket ||
		!c.driver.supports(driverprotocol.OpSnapshot) {
		return core.EndpointProbe{}, ErrDriverUnavailable
	}
	return c.driver.observePanes(ctx, server, []string{c.pane.ID})
}

// DiscoverExternal uses only admitted read-only driver ops, then observes the
// real processes itself. The caller supplies the selected socket or lets the
// driver select its default. This scan never registers a server identifier.
func DiscoverExternal(ctx context.Context, root home.Root, runner ports.Process, name, socket, pane string) (ExternalDiscovery, error) {
	return ReadExternalApprovals(root).Discover(ctx, runner, name, socket, pane)
}

func (a ExternalApprovals) Discover(ctx context.Context, runner ports.Process, name, socket, pane string) (ExternalDiscovery, error) {
	result := ExternalDiscovery{Host: name, Socket: socket, Candidates: []ExternalPane{}}
	if !hostgrammar.ValidName(name) || socket != "" && !filepath.IsAbs(socket) {
		return result, errors.New("invalid external host selector")
	}
	ctx, cancel := context.WithTimeout(ctx, externalDiscoveryBudget)
	defer cancel()
	driver, reason, err := a.driverFor(ctx, runner, name)
	if err != nil {
		return result, err
	}
	if driver == nil {
		result.Source, result.Reason = "unsupported", reason
		if reason == "driver_registry_unreadable" {
			result.Source = "unknown"
		}
		return result, nil
	}
	return driver.discover(ctx, result, pane)
}

func (driver *externalDriver) discover(ctx context.Context, result ExternalDiscovery, pane string) (ExternalDiscovery, error) {
	socket := result.Socket
	if !driver.supports(driverprotocol.OpServer) || !driver.supports(driverprotocol.OpSnapshot) {
		result.Source, result.Reason = "unsupported", "driver_lacks_inventory"
		return result, nil
	}
	request := driverprotocol.ServerRequest{}
	if socket != "" {
		request.Socket = &socket
	}
	answer, err := callExternalDriver[driverprotocol.ServerRequest, driverprotocol.ServerResponse](ctx, driver, request)
	if err != nil {
		return result, err
	}
	server := answer.Server
	if server == nil {
		result.Source = "offline"
		return result, nil
	}
	if socket != "" && server.Socket != socket {
		return result, errors.New("the driver answered for another socket")
	}
	result.Socket = server.Socket
	query := driverprotocol.SnapshotRequest{Socket: server.Socket}
	if pane != "" {
		if !driver.grammar.IsPaneID(pane) {
			return result, errors.New("the pane is outside the declared host grammar")
		}
		query.Panes = &[]string{pane}
	}
	snapshot, err := callExternalDriver[driverprotocol.SnapshotRequest, driverprotocol.SnapshotResponse](ctx, driver, query)
	if err != nil {
		return result, err
	}
	if !snapshot.Within(query.Panes) {
		return result, errors.New("the driver answered for another pane")
	}
	slices.SortFunc(snapshot.Panes, func(a, b driverprotocol.Pane) int { return cmp.Compare(a.ID, b.ID) })
	result.Truncated = len(snapshot.Panes) > externalDiscoveryLimit
	rows := snapshot.Panes[:min(len(snapshot.Panes), externalDiscoveryLimit)]
	pids := make([]int, 1, len(rows)+1)
	pids[0] = int(server.PID)
	for _, row := range rows {
		pids = append(pids, int(row.PanePID))
	}
	starts, err := (runtime.Observer{Process: driver.runner}).ObserveStarts(ctx, pids)
	if err != nil {
		return result, err
	}
	result.Source = "ok"
	result.Truncated = result.Truncated || ctx.Err() != nil
	serverStart := starts[int(server.PID)]
	result.Server = core.ProcessIncarnation{PID: server.PID, StartIdentity: serverStart.Start}
	for _, row := range rows {
		start := starts[int(row.PanePID)]
		delete(starts, int(row.PanePID))
		result.Candidates = append(result.Candidates, externalPane(row, start, serverStart.Valid(), result.Truncated))
	}
	return result, nil
}

func externalPane(row driverprotocol.Pane, start runtime.Incarnation, serverValid, truncated bool) ExternalPane {
	candidate := ExternalPane{
		ID: row.ID, PID: row.PanePID, Target: row.Target, AgentName: row.AgentName,
		Process: core.ProcessIncarnation{PID: row.PanePID, StartIdentity: start.Start},
	}
	candidate.Marker = externalMarker(row.Marker)
	switch {
	case truncated:
		candidate.Reason = "scan_truncated"
	case !serverValid || !start.Valid():
		candidate.Reason = "native_incarnation_unknown"
	}
	candidate.Command, candidate.TextTruncated = cutExternalDisplay(row.Command)
	if row.Cwd != nil {
		cwd, cut := cutExternalDisplay(*row.Cwd)
		candidate.CWD, candidate.TextTruncated = cwd, candidate.TextTruncated || cut
	}
	if row.AgentName != nil {
		name, cut := cutExternalDisplay(*row.AgentName)
		candidate.AgentName, candidate.TextTruncated = &name, candidate.TextTruncated || cut
	}
	return candidate
}

func cutExternalDisplay(text string) (string, bool) {
	if len(text) <= externalDisplayLimit {
		return text, false
	}
	end := externalDisplayLimit
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end], true
}

func externalMarker(m *driverprotocol.Marker) *core.BindingMarker {
	if m != nil {
		return &core.BindingMarker{
			Name: core.Name(m.Name), CanonicalName: m.CanonicalName, IdentityID: core.IdentityID(m.IdentityID),
			BindingID: core.BindingID(m.BindingID), ServerID: m.ServerID, PanePID: m.PanePID,
		}
	}
	return nil
}
