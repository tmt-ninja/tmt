//go:build darwin || linux

package host

import (
	"context"
	"errors"
	"fmt"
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

var (
	ErrExternalFocusUnsupported = errors.New("external host focus is unavailable for this caller")
	ErrExternalFocusChanged     = errors.New("the external host endpoint changed")
)

const externalFocusBudget = 3 * time.Second

type ExternalFocusCaller struct {
	Server core.ServerEvidence
	PaneID string
	Viewer string

	proof *externalCallerProof
}

type externalCallerProof struct {
	server    core.ServerEvidence
	paneID    string
	shell     core.ProcessIncarnation
	processID int
}

type ExternalFocus struct {
	Interface string
	Previous  *string
	Viewer    string
}

// ObserveExternalFocusCaller is read-only. A caller must be in a pane named
// by an approved host, on the exact selected server, and backed by local
// ancestry. An inconclusive claim grants no authority to focus.
func ObserveExternalFocusCaller(ctx context.Context, root home.Root, runner ports.Process,
	server core.ServerEvidence, processID int, lookup func(string) (string, bool),
) (*ExternalFocusCaller, error) {
	return ReadExternalApprovals(root).ObserveFocusCaller(ctx, runner, server, processID, lookup)
}

func (a ExternalApprovals) ObserveFocusCaller(ctx context.Context, runner ports.Process,
	server core.ServerEvidence, processID int, lookup func(string) (string, bool),
) (*ExternalFocusCaller, error) {
	if !hostgrammar.ValidName(server.Host) || processID <= 0 || lookup == nil ||
		server.Socket != "" && !filepath.IsAbs(server.Socket) ||
		server.ID != "" && !core.ValidUUID(server.ID) ||
		(server.PID == 0) != (server.StartTime == "") {
		return nil, ErrExternalFocusUnsupported
	}
	budget := externalFocusBudget
	if a.patient {
		budget = RequiredCallerBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	driver, _, err := a.driverFor(ctx, runner, server.Host)
	if err != nil {
		return nil, focusCallerError(err)
	}
	if driver == nil || !driver.supports(driverprotocol.OpCaller) || !driver.supports(driverprotocol.OpSnapshot) {
		return nil, ErrExternalFocusUnsupported
	}
	pane, err := driver.readCaller(ctx, lookup)
	if err != nil {
		return nil, focusCallerError(err)
	}
	if pane == nil || server.Socket != "" && pane.Socket != server.Socket {
		return nil, ErrExternalFocusUnsupported
	}
	server.Socket = pane.Socket
	if server.PID == 0 {
		server, err = driver.callerFocusServer(ctx, server)
		if err != nil {
			return nil, focusCallerError(err)
		}
	}
	if !validFocusServer(server) {
		return nil, ErrExternalFocusUnsupported
	}
	evidence, err := driver.observePanes(ctx, server, []string{pane.ID})
	if err != nil {
		return nil, focusCallerError(err)
	}
	caller := focusPaneEvidence(evidence, pane.ID)
	if caller.ID == "" || caller.PID != pane.ShellPID {
		return nil, ErrExternalFocusUnsupported
	}
	chain, err := (runtime.Observer{Process: runner}).CallerAncestry(ctx, processID)
	if err != nil {
		return nil, focusCallerError(err)
	}
	if !slices.Contains(chain, int(caller.PID)) {
		return nil, ErrExternalFocusUnsupported
	}
	fresh, err := (runtime.Observer{Process: runner}).ObserveStarts(ctx, []int{int(caller.PID)})
	if err != nil {
		return nil, focusCallerError(err)
	}
	if fresh[int(caller.PID)].Start != *caller.Incarnation {
		return nil, ErrExternalFocusUnsupported
	}
	return &ExternalFocusCaller{
		Server: server, PaneID: caller.ID, Viewer: externalViewer(server),
		proof: &externalCallerProof{server: server, paneID: caller.ID, processID: processID,
			shell: core.ProcessIncarnation{PID: caller.PID, StartIdentity: *caller.Incarnation}},
	}, nil
}

func (d *externalDriver) readCaller(ctx context.Context, lookup func(string) (string, bool)) (*driverprotocol.CallerPane, error) {
	effective := make(map[string]string)
	for _, key := range d.grammar.CallerEnv() {
		if value, set := lookup(key); set {
			if !utf8.ValidString(value) {
				return nil, ErrExternalFocusUnsupported
			}
			effective[key] = value
		}
	}
	if len(effective) == 0 {
		return nil, ErrExternalFocusUnsupported
	}
	answer, err := callExternalDriver[driverprotocol.CallerRequest, driverprotocol.CallerResponse](
		ctx, d, driverprotocol.CallerRequest{Env: effective})
	if err != nil {
		return nil, err
	}
	return answer.Pane, nil
}

// FocusExternal makes one focus call only after the active caller and the
// target binding are freshly verified on the same external server.
func FocusExternal(ctx context.Context, root home.Root, runner ports.Process, caller *ExternalFocusCaller,
	identity core.Identity, binding core.Binding,
) (ExternalFocus, error) {
	return focusExternalPane(ctx, root, runner, caller, binding.Server, binding.PaneID,
		func(probe core.EndpointProbe, pane core.PaneObservation) bool {
			if pane.ID == "" {
				return false
			}
			state, _ := core.EvaluateBinding(identity, &binding, probe)
			return state == core.BindingActive
		})
}

// FocusExternalPane focuses an unbound exact pane in a verified caller's
// external server. A newly published marker or changed incarnation refuses.
func FocusExternalPane(ctx context.Context, root home.Root, runner ports.Process, caller *ExternalFocusCaller,
	server core.ServerEvidence, pane string, expected core.ProcessIncarnation,
) (ExternalFocus, error) {
	return focusExternalPane(ctx, root, runner, caller, server, pane,
		func(_ core.EndpointProbe, current core.PaneObservation) bool {
			return current.ID != "" && current.Marker == nil &&
				current.PID == expected.PID && *current.Incarnation == expected.StartIdentity
		})
}

func focusExternalPane(ctx context.Context, root home.Root, runner ports.Process, caller *ExternalFocusCaller,
	server core.ServerEvidence, pane string, verify func(core.EndpointProbe, core.PaneObservation) bool,
) (ExternalFocus, error) {
	var empty ExternalFocus
	if caller == nil || caller.proof == nil || caller.Server != server || caller.proof.server != server ||
		caller.PaneID != caller.proof.paneID || caller.Viewer != externalViewer(server) {
		return empty, ErrExternalFocusUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, externalFocusBudget)
	defer cancel()
	driver, _, err := externalDriverFor(ctx, root, runner, server.Host)
	if err != nil {
		return empty, err
	}
	if driver == nil || !driver.supports(driverprotocol.OpFocus) || !driver.supports(driverprotocol.OpSnapshot) {
		return empty, ErrExternalFocusUnsupported
	}
	if !driver.grammar.IsPaneID(pane) {
		return empty, ErrExternalFocusChanged
	}
	chain, err := (runtime.Observer{Process: runner}).CallerAncestry(ctx, caller.proof.processID)
	if err != nil {
		return empty, focusCallerError(err)
	}
	if !slices.Contains(chain, int(caller.proof.shell.PID)) {
		return empty, ErrExternalFocusUnsupported
	}
	panes := []string{caller.PaneID}
	if pane != caller.PaneID {
		panes = append(panes, pane)
	}
	probe, err := driver.observePanes(ctx, server, panes)
	if err != nil {
		return empty, err
	}
	currentCaller := focusPaneEvidence(probe, caller.PaneID)
	if currentCaller.ID == "" || currentCaller.PID != caller.proof.shell.PID ||
		*currentCaller.Incarnation != caller.proof.shell.StartIdentity {
		return empty, ErrExternalFocusUnsupported
	}
	if !verify(probe, focusPaneEvidence(probe, pane)) {
		return empty, ErrExternalFocusChanged
	}
	reply, err := callExternalDriver[driverprotocol.FocusRequest, driverprotocol.FocusResponse](
		ctx, driver, driverprotocol.FocusRequest{Socket: server.Socket, PaneID: pane})
	if err != nil {
		return empty, err
	}
	return ExternalFocus{Interface: pane, Previous: reply.Previous, Viewer: caller.Viewer}, nil
}

// Lookup is always at the caller's exact socket. A caller view on a server
// that has no recorded identity remains read-only and needs no server UUID.
func (d *externalDriver) callerFocusServer(ctx context.Context, expected core.ServerEvidence) (core.ServerEvidence, error) {
	if !d.supports(driverprotocol.OpServer) {
		return expected, ErrExternalFocusUnsupported
	}
	answer, err := callExternalDriver[driverprotocol.ServerRequest, driverprotocol.ServerResponse](
		ctx, d, driverprotocol.ServerRequest{Socket: &expected.Socket})
	if err != nil {
		return expected, err
	}
	if answer.Server == nil || answer.Server.Socket != expected.Socket {
		return expected, ErrExternalFocusUnsupported
	}
	starts, err := (runtime.Observer{Process: d.runner}).ObserveStarts(ctx, []int{int(answer.Server.PID)})
	if err != nil {
		return expected, err
	}
	start := starts[int(answer.Server.PID)]
	if !start.Valid() {
		return expected, ErrExternalFocusUnsupported
	}
	expected.PID, expected.StartTime = answer.Server.PID, start.Start
	return expected, nil
}

func (d *externalDriver) observePanes(ctx context.Context, server core.ServerEvidence, panes []string) (core.EndpointProbe, error) {
	return d.observePanesWithDirectory(ctx, server, panes, nil)
}

// ObserveExternalCommandDirectory uses the same scoped snapshot as external
// delivery and returns the directory from the exact row that proved binding.
func ObserveExternalCommandDirectory(ctx context.Context, root home.Root, runner ports.Process,
	identity core.Identity, binding core.Binding,
) (cwd, start string, err error) {
	driver, err := externalBindingDriver(ctx, root, runner, binding, driverprotocol.OpSnapshot)
	if err != nil {
		return "", "", err
	}
	probe, err := driver.observePanesWithDirectory(ctx, binding.Server, []string{binding.PaneID}, &cwd)
	if err != nil {
		return "", "", err
	}
	state, pane := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingActive || pane == nil || pane.Incarnation == nil {
		return "", "", nil
	}
	return cwd, *pane.Incarnation, nil
}

// ProbeExternalBinding reads one exact pane from an approved host driver.
func ProbeExternalBinding(ctx context.Context, root home.Root, runner ports.Process, binding core.Binding) (core.EndpointProbe, error) {
	driver, err := externalBindingDriver(ctx, root, runner, binding, driverprotocol.OpSnapshot)
	if err != nil {
		return core.EndpointProbe{}, err
	}
	return driver.observePanes(ctx, binding.Server, []string{binding.PaneID})
}

// ProbeExternalBindingForRebind distinguishes a scoped absence from a
// returned pane whose process start could not be verified.
func ProbeExternalBindingForRebind(ctx context.Context, root home.Root, runner ports.Process, binding core.Binding) (core.EndpointProbe, error) {
	driver, err := externalBindingDriver(ctx, root, runner, binding, driverprotocol.OpSnapshot)
	if err != nil {
		return core.EndpointProbe{}, err
	}
	return driver.observeScopedPanes(ctx, binding.Server, []string{binding.PaneID}, nil, refuseUnsampled, nil)
}

// ClearExternalBinding retires only the recorded marker via the host CAS.
func ClearExternalBinding(ctx context.Context, root home.Root, runner ports.Process, binding core.Binding) error {
	driver, err := externalBindingDriver(ctx, root, runner, binding, driverprotocol.OpClear)
	if err != nil {
		return err
	}
	_, err = callExternalDriver[driverprotocol.ClearRequest, driverprotocol.ClearResponse](ctx, driver,
		driverprotocol.ClearRequest{Socket: binding.Server.Socket, PaneID: binding.PaneID, BindingID: string(binding.ID)})
	return err
}

func externalBindingDriver(ctx context.Context, root home.Root, runner ports.Process, binding core.Binding, op driverprotocol.Op) (*externalDriver, error) {
	if !validFocusServer(binding.Server) {
		return nil, ErrDriverUnavailable
	}
	driver, _, err := externalDriverFor(ctx, root, runner, binding.Server.Host)
	if err != nil {
		return nil, err
	}
	if driver == nil || !driver.supports(op) || !driver.grammar.IsPaneID(binding.PaneID) {
		return nil, ErrDriverUnavailable
	}
	return driver, nil
}

func (d *externalDriver) observePanesWithDirectory(ctx context.Context, server core.ServerEvidence, panes []string, cwd *string) (core.EndpointProbe, error) {
	return d.observeScopedPanes(ctx, server, panes, cwd, dropUnsampled, nil)
}

// ProbeExternalServer is native ExternalDriver::probe
// (host/external/session.rs:611-646) for presence listing: a driver that is
// not installed or approved is Unknown (native Unavailable), a recorded
// server another process now holds or that is gone is Dead, a snapshot the
// driver cannot give is Unknown, and otherwise the scoped snapshot is Live,
// with each observed pane's display row.
func ProbeExternalServer(ctx context.Context, root home.Root, runner ports.Process, server core.ServerEvidence, panes []string,
) (core.EndpointProbe, []ExternalPane, error) {
	return probeExternalServer(ctx, root, runner, server, panes, dropUnsampled)
}

// ProbeExternalServerPanes is the same probe for a reader that reconciles
// the bindings it lists: a pane the driver returned stays in the answer,
// with its display row, when its process start could not be sampled, as in
// native (host/external/session.rs observe :524-534), so a binding that is
// there is never reconciled as lost.
func ProbeExternalServerPanes(ctx context.Context, root home.Root, runner ports.Process, server core.ServerEvidence, panes []string,
) (core.EndpointProbe, []ExternalPane, error) {
	return probeExternalServer(ctx, root, runner, server, panes, keepUnsampled)
}

// ProbeExternalRecipient is the same probe of one bound pane for a reader
// that decides on its absence (talk's status): a pane the driver returned
// stays in the answer when its process start could not be sampled, as in
// native, so it is never taken for a pane that is gone.
func ProbeExternalRecipient(ctx context.Context, root home.Root, runner ports.Process, binding core.Binding) (core.EndpointProbe, error) {
	probe, _, err := probeExternalServer(ctx, root, runner, binding.Server, []string{binding.PaneID}, keepUnsampled)
	return probe, err
}

// SnapshotExternalBinding is native ExternalDriver::snapshot
// (host/external/session.rs :589-605) of one bound pane for a reader that
// reconciles what it sees: ProbeExternalBinding, with a returned pane kept
// when its process start could not be sampled.
func SnapshotExternalBinding(ctx context.Context, root home.Root, runner ports.Process, binding core.Binding) (core.EndpointProbe, error) {
	driver, err := externalBindingDriver(ctx, root, runner, binding, driverprotocol.OpSnapshot)
	if err != nil {
		return core.EndpointProbe{}, err
	}
	return driver.observeScopedPanes(ctx, binding.Server, []string{binding.PaneID}, nil, keepUnsampled, nil)
}

func probeExternalServer(ctx context.Context, root home.Root, runner ports.Process, server core.ServerEvidence, panes []string,
	unsampled unsampledPane,
) (core.EndpointProbe, []ExternalPane, error) {
	unknown := core.EndpointProbe{}
	if !validFocusServer(server) {
		return unknown, nil, nil
	}
	driver, _, err := externalDriverFor(ctx, root, runner, server.Host)
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return unknown, nil, err
	}
	if err != nil || driver == nil || !driver.supports(driverprotocol.OpSnapshot) {
		return unknown, nil, nil
	}
	observed, err := (runtime.Observer{Process: runner}).Observe(ctx, int(server.PID))
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return unknown, nil, err
	}
	switch observed.Match(runtime.Incarnation{PID: int(server.PID), Start: server.StartTime}) {
	case runtime.Gone:
		return core.EndpointProbe{State: core.EndpointProbeDead}, nil, nil
	case runtime.Unknown:
		return unknown, nil, nil
	}
	var rows []ExternalPane
	probe, err := driver.observeScopedPanes(ctx, server, panes, nil, unsampled, func(pane driverprotocol.Pane) {
		row := ExternalPane{ID: pane.ID, PID: pane.PanePID, Target: pane.Target, Command: pane.Command, AgentName: pane.AgentName}
		if pane.Cwd != nil {
			row.CWD = *pane.Cwd
		}
		rows = append(rows, row)
	})
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return unknown, nil, err
	}
	if err != nil {
		return unknown, nil, nil
	}
	return probe, rows, nil
}

// unsampledPane says what a scoped observation does with a pane the driver
// returned whose process start this machine could not sample.
type unsampledPane int

const (
	// dropUnsampled leaves the pane out: every pane in the result has a
	// start, which callers that fence on it read without a check.
	dropUnsampled unsampledPane = iota
	// refuseUnsampled fails the observation.
	refuseUnsampled
	// keepUnsampled returns the pane with no start, native's own shape
	// (host/external/session.rs observe :524-534, observation :559-566):
	// its PID and marker still decide (core.EvaluateBinding). For a reader
	// that reconciles, where a dropped pane would read as a lost one.
	keepUnsampled
)

func (d *externalDriver) observeScopedPanes(ctx context.Context, server core.ServerEvidence, panes []string, cwd *string, unsampled unsampledPane,
	display func(driverprotocol.Pane),
) (core.EndpointProbe, error) {
	// Native external/session.rs::observe uses a scoped snapshot and local
	// process starts. The driver's own server tokens are not evidence.
	result := core.EndpointProbe{Server: server}
	snapshot, err := callExternalDriver[driverprotocol.SnapshotRequest, driverprotocol.SnapshotResponse](
		ctx, d, driverprotocol.SnapshotRequest{Socket: server.Socket, Panes: &panes})
	if err != nil {
		return result, err
	}
	if !snapshot.Within(&panes) {
		return result, ErrExternalFocusChanged
	}
	pids := []int{int(server.PID)}
	for _, pane := range snapshot.Panes {
		pids = append(pids, int(pane.PanePID))
	}
	starts, err := (runtime.Observer{Process: d.runner}).ObserveStarts(ctx, pids)
	if err != nil {
		// Native observe maps a failed process read to the driver's own
		// process failure (host/external/session.rs :524-525,
		// driver_process :298-306). An error that is not the runner's (a
		// cancelled caller, a pid Go refuses to ask about) has no native
		// form and stays as it is.
		if process.RunFailure(err) != nil {
			return result, driverRunFailure(d.record.Name, driverprotocol.OpSnapshot, err)
		}
		return result, err
	}
	observed := starts[int(server.PID)]
	if !observed.Valid() || observed.Start != server.StartTime {
		// Native external/session.rs snapshot: HostError::Evidence.
		return result, &DriverFailure{Driver: d.record.Name, Kind: DriverEvidence,
			Reason: "the server is no longer the one this command resolved", cause: ErrExternalFocusChanged}
	}
	for _, pane := range snapshot.Panes {
		start := starts[int(pane.PanePID)]
		delete(starts, int(pane.PanePID))
		if !start.Valid() {
			switch unsampled {
			case refuseUnsampled:
				return core.EndpointProbe{}, ErrExternalFocusChanged
			case keepUnsampled:
				if display != nil {
					display(pane)
				}
				result.Panes = append(result.Panes, core.PaneObservation{ID: pane.ID, PID: pane.PanePID, Marker: externalMarker(pane.Marker)})
			}
			continue
		}
		if cwd != nil && len(panes) == 1 && pane.ID == panes[0] && pane.Cwd != nil {
			*cwd = *pane.Cwd
		}
		if display != nil {
			display(pane)
		}
		result.Panes = append(result.Panes, core.PaneObservation{
			ID: pane.ID, PID: pane.PanePID, Incarnation: &start.Start, Marker: externalMarker(pane.Marker),
		})
	}
	result.State = core.EndpointProbeLive
	return result, nil
}

func focusPaneEvidence(probe core.EndpointProbe, pane string) core.PaneObservation {
	for _, row := range probe.Panes {
		if row.ID == pane {
			return row
		}
	}
	return core.PaneObservation{}
}

func validFocusServer(server core.ServerEvidence) bool {
	process := runtime.Incarnation{PID: int(server.PID), Start: server.StartTime}
	return server.PID <= 1<<31-1 && process.Valid() && filepath.IsAbs(server.Socket) && (server.ID == "" || core.ValidUUID(server.ID))
}

func externalViewer(server core.ServerEvidence) string {
	return fmt.Sprintf("%s:%d:%s@%s", server.Host, server.PID, server.StartTime, server.Socket)
}

// Preserve the cleanup error as a hard process failure, as native caller
// discovery does. Other failures supply no conclusive caller.
func focusCallerError(err error) error {
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return err
	}
	return errors.Join(ErrExternalFocusUnsupported, err)
}
