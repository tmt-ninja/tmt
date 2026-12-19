package exthooks

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestObserversFenceUnchangedExecutableAndShareNativeBudget(t *testing.T) {
	root, probe, bin := updateFixture(t)
	core := filepath.Join(bin, "core")
	resolutions := 0
	resolve := func() (string, error) {
		resolutions++
		return core, nil
	}
	if readObservers(root, resolve).Enabled() || resolutions != 0 {
		t.Fatal("resolved a callback without lifecycle consent")
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		file := filepath.Join(bin, "tmt-"+name)
		if err := os.WriteFile(file, []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := Enable(t.Context(), probe, root, name, bin, core); err != nil {
			t.Fatal(err)
		}
	}
	observers := readObservers(root, resolve)
	if !observers.Enabled() || resolutions != 1 {
		t.Fatal("lifecycle observation disabled")
	}
	if err := os.Chmod(filepath.Join(bin, "tmt-a"), 0777); err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"version":1,"events":[{"kind":"identity.created","identityId":"fixture","lifetime":"saved","retired":false}]}`)
	var called []string
	var deadline time.Time
	observer := probeRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		called = append(called, filepath.Base(spec.Path))
		if !slices.Equal(spec.Args, []string{"__tmt-hooks", "1", "observe"}) ||
			!bytes.Equal(spec.Stdin, payload) || spec.Timeout <= 0 || spec.Timeout > 500*time.Millisecond ||
			!slices.Contains(spec.Env, deliveryMarker+"=1") ||
			!carriesChildHome(spec.Env, root) ||
			!slices.Contains(spec.Env, "TMT_EXECUTABLE="+core) {
			t.Fatalf("unexpected observer invocation %q %+v", spec.Path, spec.Args)
		}
		current, ok := ctx.Deadline()
		if !ok || (!deadline.IsZero() && current != deadline) {
			t.Fatalf("aggregate deadline changed from %v to %v", deadline, current)
		}
		deadline = current
		if len(called) == 1 {
			if spec.MaxOut != 4096 {
				t.Fatalf("first budget = %d", spec.MaxOut)
			}
			return ports.Bounded{ExitCode: 1, Stdout: []byte("123"), Stderr: []byte("45")}, nil
		}
		if spec.MaxOut != 4091 {
			t.Fatalf("remaining budget = %d", spec.MaxOut)
		}
		return ports.Bounded{Stdout: bytes.Repeat([]byte{'x'}, 7), Stderr: bytes.Repeat([]byte{'y'}, 4091)}, nil
	})
	observers.Deliver(t.Context(), observer, payload)
	if !slices.Equal(called, []string{"tmt-b", "tmt-c"}) {
		t.Fatalf("observers ran %q", called)
	}
	t.Setenv(deliveryMarker, "")
	nested := readObservers(root, resolve)
	if nested.Enabled() || resolutions != 1 {
		t.Fatal("present delivery marker with empty value allowed recursive observation")
	}
	nested.Deliver(t.Context(), probeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("nested hook delivery was invoked")
		return ports.Bounded{}, nil
	}), payload)
}
