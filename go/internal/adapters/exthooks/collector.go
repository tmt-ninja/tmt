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
	batch := make([]map[string]any, 0, len(events))
	for _, event := range events {
		item := map[string]any{"kind": event.Kind, "retired": event.Retired}
		if event.IdentityID != nil {
			item["identityId"], item["lifetime"] = event.IdentityID, event.Lifetime
		} else {
			item["roomId"], item["revision"] = event.RoomID, event.Revision
		}
		batch = append(batch, item)
	}
	body, err := json.Marshal(map[string]any{"version": 1, "events": batch}, json.Deterministic(true))
	if err != nil {
		return
	}
	c.observers.Deliver(ctx, c.runner, body)
}
