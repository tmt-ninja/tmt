package exthooks

import (
	"context"
	json "encoding/json/v2"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type Collector struct {
	observers Observers
	runner    ports.Process
	mu        sync.Mutex
	pending   []core.LifecycleObservation
}

func NewCollector(root home.Root, runner ports.Process) *Collector {
	// Native extension_hooks.rs deliver_pending: core_executable::selected.
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return &Collector{}
	}
	return &Collector{observers: ReadObservers(root, executable), runner: runner}
}

func (c *Collector) Context(ctx context.Context) context.Context {
	if !c.observers.Enabled() {
		return ports.WithLifecycleCapture(ctx, nil)
	}
	return ports.WithLifecycleCapture(ctx, c.collect)
}

func (c *Collector) collect(events []core.LifecycleObservation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = append(c.pending, events...)
}

// Flush drains only committed observations, after the command's own output.
func (c *Collector) Flush(ctx context.Context) {
	c.mu.Lock()
	events := c.pending
	c.pending = nil
	c.mu.Unlock()
	if len(events) == 0 {
		return
	}
	body, err := deliveryRequest(events)
	if err != nil {
		return
	}
	c.observers.Deliver(ctx, c.runner, body)
}

// deliveryRequest is the document an observer extension reads on stdin, with
// native's member order (serde_json with preserve_order): the request is
// extension_hooks.rs deliver_pending :511, an identity event and a room
// event are collect :484-486. A lifetime or revision that was not recorded
// is null, as native's Option.
func deliveryRequest(events []core.LifecycleObservation) ([]byte, error) {
	type identityEvent struct {
		Kind       string           `json:"kind"`
		IdentityID *core.IdentityID `json:"identityId"`
		Lifetime   *core.Lifetime   `json:"lifetime"`
		Retired    bool             `json:"retired"`
	}
	type roomEvent struct {
		Kind     string       `json:"kind"`
		RoomID   *core.RoomID `json:"roomId"`
		Revision *uint64      `json:"revision"`
		Retired  bool         `json:"retired"`
	}
	batch := make([]any, 0, len(events))
	for _, event := range events {
		if event.IdentityID != nil {
			batch = append(batch, identityEvent{event.Kind, event.IdentityID, event.Lifetime, event.Retired})
		} else {
			batch = append(batch, roomEvent{event.Kind, event.RoomID, event.Revision, event.Retired})
		}
	}
	return json.Marshal(struct {
		Version int   `json:"version"`
		Events  []any `json:"events"`
	}{1, batch})
}
