package cli

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native run_command/agent_name.rs: after `tmt run` admits its exact child on
// a host that has agent names, a background worker gives the agent the
// identity's name, retrying while the host has no agent yet.
var agentNameAttempts = [5]time.Duration{time.Second, 3 * time.Second, 7 * time.Second, 15 * time.Second, 31 * time.Second}

const (
	agentNameStep         = 2 * time.Second
	agentNameFinishWithin = 3 * time.Second
)

// agentNameLaunch is the exact launch the naming belongs to.
type agentNameLaunch struct {
	identity core.IdentityID
	binding  core.Binding
	owner    core.ProcessIncarnation
	child    core.ProcessIncarnation
}

// agentNameEntry is the identity's stored binding entry as one read saw it.
type agentNameEntry struct {
	identity core.Identity
	binding  *core.Binding
}

func (l agentNameLaunch) holds(entry agentNameEntry) bool {
	b := entry.binding
	return b != nil && b.ID == l.binding.ID && b.Session.LaunchOwner != nil && *b.Session.LaunchOwner == l.owner &&
		b.Session.Runtime != nil && *b.Session.Runtime == l.child && b.Session.RuntimeState == "running"
}

// agentNameRefusal is native host/driver.rs AgentNameRefusal.
type agentNameRefusal uint8

const (
	agentNameUncertain agentNameRefusal = iota
	agentNameRefused
	agentNameNoAgent
	agentNameNotReady
)

type agentNameCallError struct {
	refusal       agentNameRefusal
	cleanupFailed bool
}

func agentNameErrorOf(err error) *agentNameCallError {
	result := &agentNameCallError{cleanupFailed: errors.Is(err, process.ErrChildCleanupUnconfirmed)}
	var refusal *driverprotocol.DriverError
	if errors.As(err, &refusal) {
		switch refusal.Code {
		case driverprotocol.ErrorRefused:
			result.refusal = agentNameRefused
		case driverprotocol.ErrorNoAgent:
			result.refusal = agentNameNoAgent
		case driverprotocol.ErrorNotReady:
			result.refusal = agentNameNotReady
		}
	}
	return result
}

// agentNameProbe is native Probe: active with the host's agent name (or
// none), or not this binding's pane.
type agentNameProbe struct {
	active bool
	name   *string
}

// agentNamePorts are the effects one attempt needs; each call is bounded by
// its own deadline.
type agentNamePorts interface {
	entry() *agentNameEntry
	alive(core.ProcessIncarnation) (bool, *agentNameCallError)
	probe(agentNameEntry) (agentNameProbe, *agentNameCallError)
	nameAgent(core.Binding, core.Identity) *agentNameCallError
}

// agentNamePacing waits between attempts and reports a stop request.
type agentNamePacing interface {
	until(time.Time) bool
	stopped() bool
}

// nameLaunchedAgent is native name_launched_agent: the attempts, ending
// with whether a cleanup failed. Once it sees a stop it starts no new step.
func nameLaunchedAgent(launch agentNameLaunch, ports agentNamePorts, pacing agentNamePacing, started time.Time) (cleanupFailed bool) {
	held := func() (agentNameEntry, *bool) {
		entry := ports.entry()
		if pacing.stopped() || entry == nil || !launch.holds(*entry) {
			return agentNameEntry{}, new(false)
		}
		for _, process := range []core.ProcessIncarnation{launch.owner, launch.child} {
			alive, err := ports.alive(process)
			if err != nil {
				return agentNameEntry{}, &err.cleanupFailed
			}
			if pacing.stopped() || !alive {
				return agentNameEntry{}, new(false)
			}
		}
		return *entry, nil
	}
	for _, due := range agentNameAttempts {
		if !pacing.until(started.Add(due)) {
			return false
		}
		entry, ended := held()
		if ended != nil {
			return *ended
		}
		probe, err := ports.probe(entry)
		if err != nil {
			return err.cleanupFailed
		}
		// An agent with any name keeps it: only an explicit bind replaces one.
		if !probe.active || probe.name != nil {
			return false
		}
		// The probe may have taken its whole deadline: check the exact
		// launch again right before the set, and set the name stored now.
		if pacing.stopped() {
			return false
		}
		if entry, ended = held(); ended != nil {
			return *ended
		}
		err = ports.nameAgent(*entry.binding, entry.identity)
		if err == nil {
			return false
		}
		if err.cleanupFailed || err.refusal != agentNameNoAgent && err.refusal != agentNameNotReady {
			return err.cleanupFailed
		}
	}
	return false
}

// agentNameEffects are the real effects: a fresh storage read and a fresh
// driver for each call, so a removed or changed driver is seen at the next
// attempt.
type agentNameEffects struct {
	ctx    context.Context
	root   home.Root
	launch agentNameLaunch
}

func (e agentNameEffects) entry() *agentNameEntry {
	ctx, cancel := context.WithTimeout(e.ctx, agentNameStep)
	defer cancel()
	snapshot, err := storage.ReadCallerContext(ctx, e.root, e.launch.binding.EndpointKey(), uint64(wallClock{}.NowMs()))
	if err != nil || snapshot == nil || snapshot.Identity.ID != e.launch.identity {
		return nil
	}
	return &agentNameEntry{identity: snapshot.Identity, binding: &snapshot.Binding}
}

func (e agentNameEffects) alive(want core.ProcessIncarnation) (bool, *agentNameCallError) {
	ctx, cancel := context.WithTimeout(e.ctx, agentNameStep)
	defer cancel()
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, int(want.PID))
	if err != nil {
		return false, &agentNameCallError{cleanupFailed: errors.Is(err, process.ErrChildCleanupUnconfirmed)}
	}
	return observed.Match(runtime.Incarnation{PID: int(want.PID), Start: want.StartIdentity}) == runtime.Alive, nil
}

func (e agentNameEffects) probe(entry agentNameEntry) (agentNameProbe, *agentNameCallError) {
	ctx, cancel := context.WithTimeout(e.ctx, agentNameStep)
	defer cancel()
	active, name, err := host.ProbeExternalAgentName(ctx, e.root, process.Runner{}, entry.identity, *entry.binding)
	if err != nil {
		return agentNameProbe{}, agentNameErrorOf(err)
	}
	return agentNameProbe{active: active, name: name}, nil
}

func (e agentNameEffects) nameAgent(binding core.Binding, identity core.Identity) *agentNameCallError {
	ctx, cancel := context.WithTimeout(e.ctx, agentNameStep)
	defer cancel()
	if _, err := host.NameExternalAgent(ctx, e.root, process.Runner{}, binding, identity); err != nil {
		return agentNameErrorOf(err)
	}
	return nil
}

// agentNameStop is native StopSignal: closing stop ends a wait at once.
type agentNameStop struct{ stop chan struct{} }

func (s agentNameStop) until(at time.Time) bool {
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-s.stop:
		return false
	case <-timer.C:
		return !s.stopped()
	}
}

func (s agentNameStop) stopped() bool {
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

// agentNaming is the running worker. finish asks it to stop and waits a
// bounded time for its outcome.
type agentNaming struct {
	stop agentNameStop
	done chan bool
}

// startAgentNaming is native Naming::start: nothing when the binding's host
// has no agent names.
func startAgentNaming(ctx context.Context, root home.Root, launch agentNameLaunch) *agentNaming {
	if !host.ReadExternalApprovals(root).OffersAgentNames(launch.binding.Server.Host) {
		return nil
	}
	effects := agentNameEffects{ctx: context.WithoutCancel(ctx), root: root, launch: launch}
	return startAgentNamingWith(launch, effects)
}

func startAgentNamingWith(launch agentNameLaunch, ports agentNamePorts) *agentNaming {
	naming := &agentNaming{stop: agentNameStop{stop: make(chan struct{})}, done: make(chan bool, 1)}
	started := time.Now()
	go func() {
		naming.done <- nameLaunchedAgent(launch, ports, naming.stop, started)
	}()
	return naming
}

// finish is native Naming::finish: the outcome only from a worker that
// ended within the bound; otherwise it is left to end on its own.
func (n *agentNaming) finish(within time.Duration) (cleanupFailed, ended bool) {
	close(n.stop.stop)
	timer := time.NewTimer(within)
	defer timer.Stop()
	select {
	case cleanupFailed = <-n.done:
		return cleanupFailed, true
	case <-timer.C:
		return false, false
	}
}
