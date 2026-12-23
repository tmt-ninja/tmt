package exthooks

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A consent that only stands in the data folder starts no program.
func TestAConsentWithoutTheUsersRecordRunsNothing(t *testing.T) {
	root, _, bin := updateFixture(t)
	probe := probeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{Stdout: []byte("TMT-HOOKS/1\ncontext_v1\nlifecycle_observations_v1\n")}, nil
	})
	if _, err := Enable(t.Context(), probe, root, "one", bin, filepath.Join(bin, "core")); err != nil {
		t.Fatal(err)
	}
	runs := 0
	runner := probeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		runs++
		return ports.Bounded{Stdout: []byte(`{"summary":"ran"}`)}, nil
	})
	observed := func(want bool) {
		t.Helper()
		runs = 0
		ContextContributions(t.Context(), root, runner, core.IdentityID("11111111-1111-4111-8111-111111111111"))
		enabled := readObservers(root, func() (string, error) { return filepath.Join(bin, "core"), nil }).Enabled()
		if (runs == 1) != want || enabled != want {
			t.Fatalf("context runs = %d, observers = %t; want %t", runs, enabled, want)
		}
	}
	observed(true)
	path := filepath.Join(root.Dir, consentName)
	planted, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if removed, err := Disable(t.Context(), root, "one"); err != nil || !removed {
		t.Fatal(removed, err)
	}
	if err := os.WriteFile(path, planted, 0600); err != nil {
		t.Fatal(err)
	}
	observed(false)
	RecordOwn(t.Context(), root, func(Consent) bool { return false })
	observed(false)
	pending, changed, err := Pending(root)
	if err != nil || len(pending) != 1 || len(changed) != 0 {
		t.Fatalf("pending = %v, changed = %v, %v", pending, changed, err)
	}
	RecordOwn(t.Context(), root, func(consent Consent) bool { return consent.Name == "one" })
	observed(true)
}
