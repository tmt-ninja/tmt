//go:build darwin || linux

package host

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var ErrExternalAdoptionUnsupported = errors.New("guarded adoption requires a host driver with server, snapshot, publish and clear")

// ExternalAdoption pins one admitted driver and its exact pane grammar for
// the duration of guarded adoption. Each protocol call rechecks file trust.
type ExternalAdoption struct {
	driver *externalDriver
	pane   string
}

func (a ExternalApprovals) OpenAdoption(ctx context.Context, runner ports.Process, pane string) (*ExternalAdoption, error) {
	var grammars []*hostgrammar.HostGrammar
	for _, approved := range a.records {
		if approved.reason != "" {
			continue
		}
		grammar, err := driverprotocol.GrammarFromCapabilities(&approved.caps)
		if err == nil {
			grammars = append(grammars, grammar.Host())
		}
	}
	name, ok := core.NewHostTargets(grammars).PaneIDHost(pane)
	if !ok || name == "tmux" || name == "pty" {
		return nil, nil
	}
	driver, _, err := a.driverFor(ctx, runner, name)
	if err != nil {
		return nil, err
	}
	return openExternalAdoption(driver, pane)
}

// OpenAdoption reuses the elected caller's approved executable and pane.
func (c *ExternalHookCaller) OpenAdoption() (*ExternalAdoption, error) {
	return openExternalAdoption(c.driver, c.pane.ID)
}

func openExternalAdoption(driver *externalDriver, pane string) (*ExternalAdoption, error) {
	// Native never requires conditionalPublish: publish_if only sends the
	// expected binding to a driver that declares it (session.rs:675).
	if driver == nil || !driver.grammar.IsPaneID(pane) ||
		!driver.supports(driverprotocol.OpPublish) || !driver.supports(driverprotocol.OpClear) ||
		!driver.supports(driverprotocol.OpServer) || !driver.supports(driverprotocol.OpSnapshot) {
		return nil, ErrExternalAdoptionUnsupported
	}
	return &ExternalAdoption{driver: driver, pane: pane}, nil
}

func (a *ExternalAdoption) Name() string { return a.driver.record.Name }

// Discover scopes each observation to the one selected pane.
func (a *ExternalAdoption) Discover(ctx context.Context, socket string) (ExternalDiscovery, error) {
	result := ExternalDiscovery{Host: a.Name(), Socket: socket, Candidates: []ExternalPane{}}
	if socket != "" && !filepath.IsAbs(socket) {
		return result, errors.New("invalid external host socket")
	}
	return a.driver.discover(ctx, result, a.pane)
}

// VerifyServer requires the driver to name the exact socket and Core to
// observe the frozen PID and start token. The driver token grants nothing.
func (a *ExternalAdoption) VerifyServer(ctx context.Context, server core.ServerEvidence) error {
	if server.Host != a.Name() || !validFocusServer(server) {
		return ErrExternalFocusChanged
	}
	now, err := a.driver.callerFocusServer(ctx, server)
	if err != nil {
		return err
	}
	if now != server {
		return ErrExternalFocusChanged
	}
	return nil
}

func (a *ExternalAdoption) ProbeBinding(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
	if binding.PaneID != a.pane || binding.Server.ID == "" {
		return core.EndpointProbe{}, ErrExternalFocusChanged
	}
	if err := a.VerifyServer(ctx, binding.Server); err != nil {
		return core.EndpointProbe{}, err
	}
	return a.driver.observePanes(ctx, binding.Server, []string{a.pane})
}

func (a *ExternalAdoption) PublishBinding(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
	return a.publishReplacing(ctx, binding, identity, nil)
}

// PublishBindingReplacingOrphan is native publish_if with the orphan
// marker's binding as expected (core observe_for_binding orphan_marker): it
// publishes only while that exact marker is still on the pane.
func (a *ExternalAdoption) PublishBindingReplacingOrphan(ctx context.Context, binding core.Binding, identity core.Identity,
	orphan core.BindingMarker,
) (bool, error) {
	return a.publishReplacing(ctx, binding, identity, &orphan)
}

func (a *ExternalAdoption) publishReplacing(ctx context.Context, binding core.Binding, identity core.Identity,
	orphan *core.BindingMarker,
) (bool, error) {
	probe, err := a.ProbeBinding(ctx, binding)
	if err != nil {
		return false, err
	}
	pane := focusPaneEvidence(probe, a.pane)
	if binding.IdentityID != identity.ID || binding.PaneIncarnation == nil || pane.ID == "" ||
		pane.PID != binding.PanePID || *pane.Incarnation != *binding.PaneIncarnation ||
		(orphan == nil) != (pane.Marker == nil) || orphan != nil && *pane.Marker != *orphan {
		return false, nil
	}
	// Native session.rs publish_if: a conditional driver publishes only while
	// the pane stays unbound, or still carries the exact orphan marker this
	// bind replaces, and its Refused answer means not published (:692). A
	// driver without conditionalPublish publishes unconditionally, and any
	// refusal is an error.
	conditional := a.driver.caps.ConditionalPublish
	request := publishRequest(binding, identity, conditional)
	if orphan != nil && conditional {
		expected := string(orphan.BindingID)
		request.ExpectedBindingID = &expected
	}
	err = a.driver.deliver(ctx, driverprotocol.OpPublish, request)
	var refusal *driverprotocol.DriverError
	if conditional && errors.As(err, &refusal) && refusal.Code == driverprotocol.ErrorRefused {
		return false, nil
	}
	return err == nil, err
}

func (a *ExternalAdoption) ClearBinding(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
	probe, err := a.ProbeBinding(ctx, binding)
	if err != nil {
		return false, err
	}
	state, _ := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingActive {
		return false, nil
	}
	result, err := callExternalDriver[driverprotocol.ClearRequest, driverprotocol.ClearResponse](ctx, a.driver,
		driverprotocol.ClearRequest{Socket: binding.Server.Socket, PaneID: a.pane, BindingID: string(binding.ID)})
	return result.Cleared, err
}

// NameAgent is cosmetic and runs only after an exact binding is active.
func (a *ExternalAdoption) NameAgent(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
	if !a.driver.supports(driverprotocol.OpNameAgent) {
		return false, nil
	}
	probe, err := a.ProbeBinding(ctx, binding)
	if err != nil {
		return false, err
	}
	if state, _ := core.EvaluateBinding(identity, &binding, probe); state != core.BindingActive {
		return false, ErrExternalFocusChanged
	}
	name := string(identity.Name)
	err = a.driver.deliver(ctx, driverprotocol.OpNameAgent, driverprotocol.NameAgentRequest{
		Socket: binding.Server.Socket, PaneID: binding.PaneID, PanePID: binding.PanePID, BindingID: string(binding.ID), Name: &name,
	})
	return err == nil, err
}

// publishRequest is native publish_if's request for this binding's marker:
// with conditional publication, an empty expected binding (no marker, or
// the binding's own ID as an idempotent retry, driver protocol wire.rs).
func publishRequest(binding core.Binding, identity core.Identity, conditional bool) driverprotocol.PublishRequest {
	marker := binding.Marker(identity)
	request := driverprotocol.PublishRequest{Socket: binding.Server.Socket, PaneID: binding.PaneID, PanePID: binding.PanePID,
		Marker: driverprotocol.Marker{Name: string(marker.Name), CanonicalName: marker.CanonicalName,
			IdentityID: string(marker.IdentityID), BindingID: string(marker.BindingID),
			ServerID: marker.ServerID, PanePID: marker.PanePID}}
	if conditional {
		empty := ""
		request.ExpectedBindingID = &empty
	}
	return request
}

// RefreshExternalMarkerName is native driver.rs refresh_marker_name for a
// committed binding on an external host: when the pane's marker is
// this binding's but names the identity's old name, publish it again. Only a
// cleanup failure is an error; anything else leaves the pane as it is,
// since a stale marker name never detaches.
func RefreshExternalMarkerName(ctx context.Context, root home.Root, runner ports.Process, binding core.Binding, identity core.Identity,
) (MarkerRefresh, error) {
	if identity.ID != binding.IdentityID {
		return MarkerAbsent, nil
	}
	// Native host.rs uses one budget for driver admission, probe and publish.
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// Native probes treat ordinary observation errors as Unknown. Only a
	// failed publish of an observed stale marker is reported as Failed.
	failure := func(result MarkerRefresh, err error) (MarkerRefresh, error) {
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return MarkerFailed, err
		}
		return result, nil
	}
	driver, err := externalBindingDriver(ctx, root, runner, binding, driverprotocol.OpSnapshot)
	if err != nil {
		return failure(MarkerAbsent, err)
	}
	probe, err := driver.observePanes(ctx, binding.Server, []string{binding.PaneID})
	if err != nil || ctx.Err() != nil || probe.State != core.EndpointProbeLive {
		return failure(MarkerAbsent, err)
	}
	marker := focusPaneEvidence(probe, binding.PaneID).Marker
	if marker == nil || marker.BindingID != binding.ID {
		return MarkerAbsent, nil
	}
	if marker.Name != identity.Name || marker.CanonicalName != identity.CanonicalName {
		if err := driver.deliver(ctx, driverprotocol.OpPublish, publishRequest(binding, identity, driver.caps.ConditionalPublish)); err != nil {
			return failure(MarkerFailed, err)
		}
	}
	return MarkerUpdated, nil
}

// MarkerRefresh is native PaneRefresh for an external marker-name refresh.
type MarkerRefresh int

const (
	MarkerAbsent MarkerRefresh = iota
	MarkerUpdated
	MarkerFailed
)
