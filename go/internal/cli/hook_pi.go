package cli

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runPiLifecycle(ctx context.Context, root home.Root, body []byte, managed bool) output.Report {
	event, report := decodePiHookReport(body)
	// GO2-21: Managed launch scope, activity and capture have separate admission paths.
	if report.unavailable || event.Transition == "" || managed {
		return report
	}
	claim, probe, failure := app.caller.observe(ctx)
	if failure != nil {
		return piHookReport{unavailable: failure.Code == "PANE_NOT_FOUND"}
	}
	store := app.store
	if store == nil {
		current, err := openExistingHookStore(ctx, root)
		if err != nil || current == nil {
			return piHookReport{unavailable: err != nil}
		}
		defer current.Close()
		store = current
	}
	app.drainProviderSnapshot(ctx, root, store)
	observer := runtime.Observer{Process: process.Runner{}}
	err := observePiLifecycle(ctx, store, observer, claim, probe, event, os.Getpid())
	return piHookReport{unavailable: err != nil}
}

func observePiLifecycle(ctx context.Context, store ports.Store, observer runtime.Observer, claim callerClaim,
	probe core.EndpointProbe, event pi.Hook, caller int,
) error {
	key := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	var target *ports.PiHookTarget
	var identity *core.Identity
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		target, err = tx.Bindings().ReadPiHookTarget(key)
		if err != nil || target == nil {
			return err
		}
		identity, err = tx.Identities().FindByID(target.Binding.IdentityID)
		return err
	})
	if err != nil || target == nil || identity == nil {
		return err
	}
	binding := target.Binding
	proved, err := observer.ProvePiHook(ctx, *identity, binding, probe, caller)
	if err != nil || !proved.Valid() {
		return err
	}
	candidate := core.ProcessIncarnation{PID: uint64(proved.PID), StartIdentity: proved.Start}
	kind := core.PiHookKind(event.Transition)
	incumbent := ports.PiIncumbentUnproved
	if previous := binding.Session.Runtime; previous != nil && *previous != candidate {
		switch kind {
		case core.PiHookStarted, core.PiHookResumed, core.PiHookForked:
			if candidate.PID == binding.PanePID {
				return nil
			}
		default:
			return nil
		}
		incumbent = observer.ObservePiIncumbent(ctx, *previous)
		if incumbent == ports.PiIncumbentUnproved {
			return nil
		}
		// Native rechecks that the candidate is still the pane's movable
		// main process after observing the incumbent.
		fresh, err := observer.ProvePiHook(ctx, *identity, binding, probe, caller)
		if err != nil || fresh != proved {
			return err
		}
	}
	return store.Write(ctx, func(tx ports.StoreTx) error {
		_, err := tx.Bindings().ObservePiHook(ports.PiHookObservation{
			Expected: binding, PreferencesFingerprint: target.PreferencesFingerprint,
			Runtime: candidate, Session: event.Session, Model: event.Model, Kind: kind,
			StartupReady: event.StartupReady, IncumbentEvidence: incumbent,
			ObservedAtMs: uint64(time.Now().UnixMilli()),
		})
		return err
	})
}

type piHookReport struct {
	hookReport
	unavailable bool
}

func (piHookReport) Human(w io.Writer) error {
	_, err := io.WriteString(w, "{}")
	return err
}

func (report piHookReport) HumanDiagnostic(w io.Writer) error {
	if report.unavailable {
		return (codexHookReport{}).Human(w)
	}
	return nil
}

// decodePiHookReport is the provider-facing fail-open boundary. Verified
// observations can replace the empty context only after exact admission.
func decodePiHookReport(body []byte) (pi.Hook, piHookReport) {
	hook, ok := pi.DecodeHook(body)
	return hook, piHookReport{unavailable: !ok}
}
