package exthooks

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type probeRunner func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (run probeRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return run(ctx, spec)
}

func TestProbePinsEnvironmentAndApprovedExecutable(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: filepath.Join(dir, "state")}
	core := filepath.Join(dir, "core")
	executable := filepath.Join(dir, "tmt-fixture")
	body := []byte("#!/bin/sh\nexit 99\n")
	if err := os.WriteFile(executable, body, 0700); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_HOME", filepath.Join(dir, "other"))
	t.Setenv("TMT_EXECUTABLE", filepath.Join(dir, "other-core"))
	t.Setenv(deliveryMarker, "stale")
	runner := probeRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path != resolved || !slices.Equal(spec.Args, []string{"__tmt-hooks", "1", "capabilities"}) ||
			spec.Timeout != time.Second || spec.MaxOut != 1024 || len(spec.Stdin) != 0 {
			t.Fatalf("unexpected probe: %q %q timeout=%v limit=%d", spec.Path, spec.Args, spec.Timeout, spec.MaxOut)
		}
		// The test sets TMT_HOME, so the child carries one in both builds.
		homeEntry, _ := childHome(root)
		for _, want := range []string{homeEntry, "TMT_EXECUTABLE=" + core, deliveryMarker + "=1"} {
			key, _, _ := strings.Cut(want, "=")
			var entries []string
			for _, entry := range spec.Env {
				if strings.HasPrefix(entry, key+"=") {
					entries = append(entries, entry)
				}
			}
			if !slices.Equal(entries, []string{want}) {
				t.Fatalf("%s entries = %q, want %q", key, entries, want)
			}
		}
		return ports.Bounded{Stdout: []byte("TMT-HOOKS/1\nlifecycle_observations_v1\nfuture_v9\ncontext_v1\n"), Stderr: []byte(strings.Repeat("x", 1024))}, nil
	})
	consent, err := probe(t.Context(), runner, root, "fixture", dir, core)
	if err != nil {
		t.Fatal(err)
	}
	if consent.Path != resolved || consent.Name != "fixture" ||
		consent.Digest != fmt.Sprintf("%x", sha256.Sum256(body)) || !consent.Verified(LifecycleCapability) ||
		!slices.Equal(consent.Capabilities, []string{ContextCapability, "future_v9", LifecycleCapability}) {
		t.Fatalf("unexpected consent: %+v", consent)
	}
	if _, err := os.Stat(root.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("probe changed state: %v", err)
	}
}

// Mirrors capabilities_are_a_versioned_token_set in the native extension hook tests.
func TestCapabilitiesAreAVersionedTokenSet(t *testing.T) {
	if got := decodeCapabilities([]byte("TMT-HOOKS/1\nlifecycle_observations_v1\nfuture_v9\n")); !slices.Equal(got, []string{"future_v9", LifecycleCapability}) {
		t.Fatalf("capabilities = %q", got)
	}
	for _, body := range []string{
		"TMT-HOOKS/2\nlifecycle_observations_v1\n",
		"TMT-HOOKS/1\n",
		"TMT-HOOKS/1\nlifecycle_observations_v1",
		"TMT-HOOKS/1\nlifecycle_observations_v1\nlifecycle_observations_v1\n",
		"TMT-HOOKS/1\nLifecycle\n",
		"\xff",
	} {
		if got := decodeCapabilities([]byte(body)); got != nil {
			t.Fatalf("accepted %q as %q", body, got)
		}
	}
}

func TestProbeRejectsUnsupportedResponsesAndReplacedExecutable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stdout  string
		err     error
		code    string
		replace bool
	}{
		{name: "unknown", stdout: "TMT-HOOKS/1\nfuture_v1\n", code: "EXTENSION_INCOMPATIBLE"},
		{name: "output cap", stdout: strings.Repeat("x", 1025), code: "EXTENSION_INCOMPATIBLE"},
		{name: "timeout", err: context.DeadlineExceeded, code: "EXTENSION_HOOKS_UNAVAILABLE"},
		{name: "replaced", stdout: "TMT-HOOKS/1\ncontext_v1\n", code: "EXTENSION_UNSAFE", replace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			executable := filepath.Join(dir, "tmt-fixture")
			if err := os.WriteFile(executable, []byte("fixture"), 0700); err != nil {
				t.Fatal(err)
			}
			runner := probeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
				if tc.replace {
					replacement := filepath.Join(dir, "replacement")
					if err := os.WriteFile(replacement, []byte("fixture"), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(replacement, executable); err != nil {
						t.Fatal(err)
					}
				}
				return ports.Bounded{Stdout: []byte(tc.stdout)}, tc.err
			})
			_, err := probe(t.Context(), runner, home.Root{Dir: dir}, "fixture", dir, filepath.Join(dir, "core"))
			var fault *Fault
			if !errors.As(err, &fault) || fault.Code != tc.code {
				t.Fatalf("Probe error = %v, want %s", err, tc.code)
			}
		})
	}
}
