//go:build darwin || linux

package host

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const externalFocusSelectionBudget = time.Second

// RequiredCallerBudget is how long a start asks which pane it runs in, as long
// as it asks tmux.
const RequiredCallerBudget = 5 * time.Second

// CallerSlow says that this driver gave a start no answer in RequiredCallerBudget:
// the pane was neither found nor ruled out.
type CallerSlow struct{ Driver string }

func (s *CallerSlow) Error() string {
	return fmt.Sprintf("the %s driver did not say within %d s which pane this is", s.Driver, int(RequiredCallerBudget.Seconds()))
}

// ExternalFocusSelection is the approved target grammar and the verified
// caller chosen for this invocation. An absent caller leaves tmux selected.
type ExternalFocusSelection struct {
	Caller  *ExternalFocusCaller
	Targets core.HostTargets

	path []runtime.Incarnation
}

// TmuxOwnsCaller applies native nested-host precedence to the exact tmux
// shell, which the CLI only needs to acquire if an external caller was found.
func (s ExternalFocusSelection) TmuxOwnsCaller(shell core.ProcessIncarnation) bool {
	return shell.PID > 0 && shell.StartIdentity != "" && slices.ContainsFunc(s.path, func(p runtime.Incarnation) bool {
		return uint64(p.PID) == shell.PID && p.Start == shell.StartIdentity
	})
}

// SelectExternalFocus maps native Host::select_caller and
// Host::nearest_nested_external. It uses approved grammars and one pinned
// ancestry to order callers. Doubt keeps tmux; a failed cleanup is an error.
func SelectExternalFocus(ctx context.Context, root home.Root, runner ports.Process, processID int,
	lookup func(string) (string, bool), tmuxDistance *int,
) (ExternalFocusSelection, error) {
	return ReadExternalApprovals(root).SelectFocus(ctx, runner, processID, lookup, tmuxDistance)
}

func (a ExternalApprovals) SelectFocus(ctx context.Context, runner ports.Process, processID int,
	lookup func(string) (string, bool), tmuxDistance *int,
) (selected ExternalFocusSelection, err error) {
	if lookup == nil {
		return selected, nil
	}
	budget := externalFocusSelectionBudget
	if a.patient {
		budget = RequiredCallerBudget
	}
	outer, until := ctx, time.Now().Add(budget)
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	nonempty := func(key string) (string, bool) {
		value, ok := lookup(key)
		return value, ok && value != ""
	}
	var grammars []*hostgrammar.HostGrammar
	var candidates []string
	seen := make(map[string]bool, len(a.records))
	for _, approval := range a.records {
		record := approval.record
		if seen[record.Name] || ctx.Err() != nil {
			continue
		}
		seen[record.Name] = true
		driver, _, err := a.driverFor(ctx, runner, record.Name)
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return selected, err
		}
		if driver == nil {
			continue
		}
		grammar := driver.grammar.Host()
		proposed := core.NewHostTargets(append(grammars, grammar))
		if name, ok := proposed.PaneIDHost(grammar.PaneIDPrefix() + "1"); !ok || name != grammar.Name() {
			continue
		}
		grammars = append(grammars, grammar)
		if slices.ContainsFunc(driver.grammar.CallerEnv(), func(key string) bool {
			_, present := nonempty(key)
			return present
		}) {
			candidates = append(candidates, record.Name)
		}
	}
	selected.Targets = core.NewHostTargets(grammars)
	if len(candidates) == 0 {
		return selected, nil
	}
	defer func() {
		// The clock, not ctx: a context below can end first at the same moment.
		if a.patient && err == nil && selected.Caller == nil && !time.Now().Before(until) && outer.Err() == nil {
			err = &CallerSlow{candidates[0]}
		}
	}()
	if ctx.Err() != nil {
		return selected, nil
	}

	observer := runtime.Observer{Process: runner}
	chain, err := observer.CallerAncestry(ctx, processID)
	if err != nil {
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return selected, err
		}
		return selected, nil
	}
	starts, err := observer.ObserveStarts(ctx, chain)
	if err != nil {
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return selected, err
		}
		return selected, nil
	}
	var nearest *ExternalFocusCaller
	depth := len(chain)
	for _, name := range candidates {
		if ctx.Err() != nil {
			return selected, nil
		}
		caller, err := a.ObserveFocusCaller(ctx, runner, core.ServerEvidence{Host: name}, processID, nonempty)
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return selected, err
		}
		if caller == nil {
			continue
		}
		pid := int(caller.proof.shell.PID)
		index := slices.Index(chain, pid)
		if index >= 0 && index < depth && starts[pid].Start == caller.proof.shell.StartIdentity {
			nearest, depth = caller, index
		}
	}
	if nearest == nil || tmuxDistance != nil && *tmuxDistance >= 0 && *tmuxDistance <= depth || ctx.Err() != nil {
		return selected, nil
	}

	prefix := chain[:depth+1]
	freshChain, err := observer.CallerAncestry(ctx, processID)
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return selected, err
	}
	if err != nil || len(freshChain) < len(prefix) || !slices.Equal(prefix, freshChain[:len(prefix)]) {
		return selected, nil
	}
	fresh, err := observer.ObserveStarts(ctx, prefix)
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return selected, err
	}
	if err != nil || ctx.Err() != nil {
		return selected, nil
	}
	path := make([]runtime.Incarnation, 0, len(prefix))
	for _, pid := range prefix {
		if !starts[pid].Valid() || !fresh[pid].Same(starts[pid]) {
			return selected, nil
		}
		path = append(path, fresh[pid])
	}
	selected.Caller, selected.path = nearest, path
	return selected, nil
}

// ResolveExternalFocusTarget maps native external::resolve_target on the
// caller's verified server. The resulting pane still needs fresh focus proof.
func ResolveExternalFocusTarget(ctx context.Context, root home.Root, runner ports.Process,
	caller *ExternalFocusCaller, target string,
) (string, error) {
	if caller == nil || caller.proof == nil || caller.Server != caller.proof.server ||
		caller.PaneID != caller.proof.paneID || caller.Viewer != externalViewer(caller.Server) {
		return "", ErrExternalFocusUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, externalFocusSelectionBudget)
	defer cancel()
	driver, _, err := externalDriverFor(ctx, root, runner, caller.Server.Host)
	if err != nil {
		return "", err
	}
	if driver == nil || !driver.supports(driverprotocol.OpResolveTarget) || !driver.grammar.IsTarget(target) {
		return "", ErrExternalFocusUnsupported
	}
	answer, err := callExternalDriver[driverprotocol.ResolveTargetRequest, driverprotocol.ResolveTargetResponse](
		ctx, driver, driverprotocol.ResolveTargetRequest{Socket: caller.Server.Socket, Target: target})
	var refusal *driverprotocol.DriverError
	if errors.As(err, &refusal) && refusal.Code == driverprotocol.ErrorNotFound {
		return "", nil
	}
	if err != nil || answer.PaneID == nil {
		return "", err
	}
	return *answer.PaneID, nil // The protocol decoder checked the declared pane-ID grammar.
}
