package door

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// WithShutdown bridges the launcher's shared signal and private handoff
// flag to request cancellation, including during object setup.
func WithShutdown(stop *atomic.Bool, run func(context.Context) error) error {
	ctx, cancel := context.WithCancel(context.Background())
	var monitor sync.WaitGroup
	monitor.Go(func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for !stop.Load() {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
		cancel()
	})
	defer monitor.Wait()
	defer cancel()
	return run(ctx)
}

// Beside runs work beside the door until the returned stop, which waits for it.
func Beside(ctx context.Context, work func(context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	running.Go(func() { work(ctx) })
	return func() { cancel(); running.Wait() }
}

// Every calls work once each interval, until the returned stop, which waits for
// a call in progress.
func Every(ctx context.Context, interval time.Duration, work func()) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var loop sync.WaitGroup
	loop.Go(func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				work()
			}
		}
	})
	return func() { cancel(); loop.Wait() }
}

// Close also covers a bound listener whose readiness was never published.
func (d *Door) Close() error { return d.listener.Close() }

type ownerServer interface {
	Serve(func(func())) error
	Close() error
}

// Serve starts the control and event loops before publication. All accepted
// connections and event deliveries finish before storage can be released.
func (d *Door) Serve(ctx context.Context, site *Site, server ownerServer, events func(context.Context, func(context.Context, map[string]any) bool), ready func(context.Context) error) (result error) {
	ctx, cancel := context.WithCancel(ctx)
	var loops sync.WaitGroup
	var controlErr error
	loops.Go(func() {
		controlErr = server.Serve(func(work func()) { go work() })
		cancel()
	})
	if events != nil {
		loops.Go(func() { events(ctx, site.Mounts.DeviceEvent) })
	}
	defer func() {
		cancel()
		err := server.Close()
		loops.Wait()
		result = errors.Join(result, controlErr, err)
	}()
	if err := ready(ctx); err != nil {
		site.Shutdown()
		return err
	}
	return d.Run(ctx, site)
}

// Start runs a second entry beside the one that Serve owns, until ctx ends. A
// listener that fails calls failed. wait returns after its last connection.
func (d *Door) Start(ctx context.Context, site *Site, failed func()) (wait func() error) {
	var loop sync.WaitGroup
	var err error
	loop.Go(func() {
		if err = d.Run(ctx, site); err != nil {
			failed()
		}
	})
	return func() error {
		loop.Wait()
		return err
	}
}
