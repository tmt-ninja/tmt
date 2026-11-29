package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type lifecycleCaptureKey struct{}

// WithLifecycleCapture opts a normal storage open into committed observations.
// A nil sink disables capture even if the parent context carries a sink.
func WithLifecycleCapture(ctx context.Context, sink func([]core.LifecycleObservation)) context.Context {
	return context.WithValue(ctx, lifecycleCaptureKey{}, sink)
}

// LifecycleCaptureSink returns the invocation's optional observation collector.
func LifecycleCaptureSink(ctx context.Context) func([]core.LifecycleObservation) {
	sink, _ := ctx.Value(lifecycleCaptureKey{}).(func([]core.LifecycleObservation))
	return sink
}
