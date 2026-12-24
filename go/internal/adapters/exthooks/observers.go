package exthooks

import (
	"context"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	lifecycleTimeout = 500 * time.Millisecond
	lifecycleOutput  = 4096
)

// Observers is the consent snapshot for one command or API session. Each
// executable is verified again immediately before delivery.
type Observers struct {
	root     home.Root
	core     string
	consents []Consent
}

// readObservers enables observation only outside a hook invocation. Failure
// to read consent leaves the command's work and output unaffected.
func readObservers(root home.Root, resolveCore func() (string, error)) Observers {
	if _, nested := invoke.LookupEnv(deliveryMarker); nested {
		return Observers{}
	}
	consents, err := approved(root)
	if err != nil {
		return Observers{}
	}
	consents = slices.DeleteFunc(consents, func(consent Consent) bool {
		return !slices.Contains(consent.Capabilities, LifecycleCapability)
	})
	if len(consents) == 0 {
		return Observers{}
	}
	coreExecutable, err := resolveCore()
	if err != nil {
		return Observers{}
	}
	return Observers{root: root, core: coreExecutable, consents: consents}
}

func (o Observers) Enabled() bool { return len(o.consents) != 0 }

// Deliver publishes a versioned batch of committed observations. Output is
// discarded. Streams have independent per-child caps, and their completed
// bytes are charged against the remaining budget for subsequent observers.
// It mirrors native extension_hooks::deliver_pending.
func (o Observers) Deliver(ctx context.Context, runner ports.Process, eventBatch []byte) {
	if len(eventBatch) == 0 || !o.Enabled() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, lifecycleTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	budget := lifecycleOutput
	for _, consent := range o.consents {
		if ctx.Err() != nil || budget == 0 {
			break
		}
		if !consent.Verified(LifecycleCapability) {
			continue
		}
		spec, err := hookProcess(o.root, o.core, consent.Path, "observe")
		if err != nil {
			return
		}
		spec.Stdin = eventBatch
		spec.Timeout = time.Until(deadline)
		spec.MaxOut = budget
		if spec.Timeout <= 0 {
			break
		}
		result, err := runner.Run(ctx, spec)
		if err != nil || result.Truncated {
			return
		}
		budget = max(0, budget-max(1, len(result.Stdout)+len(result.Stderr)))
	}
}
