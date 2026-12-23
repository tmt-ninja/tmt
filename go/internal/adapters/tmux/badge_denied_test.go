//go:build darwin || linux

package tmux

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// outsideClock runs children on a goroutine that a synctest bubble does not own.
// A bubble's clock moves only when all its goroutines wait on each other, so it
// stands still while a caller inside waits here. The runner's own polling would
// move it. Each command keeps its real timeout.
type outsideClock struct {
	specs   chan ports.ProcessSpec
	results chan outsideResult
}

type outsideResult struct {
	output ports.Bounded
	err    error
}

func runOutsideClock(t *testing.T, runner ports.Process) outsideClock {
	p := outsideClock{specs: make(chan ports.ProcessSpec), results: make(chan outsideResult)}
	ctx := t.Context()
	go func() {
		for spec := range p.specs {
			output, err := runner.Run(ctx, spec)
			p.results <- outsideResult{output, err}
		}
	}()
	t.Cleanup(func() { close(p.specs) })
	return p
}

func (p outsideClock) Run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	p.specs <- spec
	result := <-p.results
	return result.output, result.err
}

// pane-badge.e2e.test.ts 'keeps the committed binding successful when border
// publication is denied' and 'preserves successful binding and unbinding
// when badge writes are denied': native writes the badge and the border with
// plain set-option arguments (binding.rs refresh, border.rs
// set_border_option), so a tmux that refuses one option refuses exactly that
// write. A refused badge publishes no border; a refused border publishes no
// owner; neither fails the caller. The badge calls run on a clock that
// stands still: on a slow runner the real one-second limit ends first, skips
// the write without an error and hides the refusal.
func TestBindingBadgeWritesAreSeparateRefusableSetOptions(t *testing.T) {
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	for _, refused := range []string{badgeBorder, BadgeOption} {
		t.Run(refused, func(t *testing.T) {
			server := tmuxtest.Start(t)
			dir := t.TempDir()
			log := filepath.Join(dir, "denied.log")
			wrapper := filepath.Join(dir, "tmux")
			script := "#!/bin/sh\nset=0\nfor argument in \"$@\"; do [ \"$argument\" = set-option ] && set=1; done\n" +
				"for argument in \"$@\"; do\n  if [ \"$set\" = 1 ] && [ \"$argument\" = '" + refused + "' ]; then printf 'denied\\n' >> '" + log + "'; exit 1; fi\ndone\n" +
				"exec '" + real + "' \"$@\"\n"
			if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			client := Client{Path: real, Process: process.Runner{}}
			pane := ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))}
			if _, err := client.EnsureServerID(t.Context(), pane.Server); err != nil {
				t.Fatal(err)
			}
			probe, err := client.ProbeBinding(t.Context(), pane)
			if err != nil || len(probe.Panes) != 1 {
				t.Fatalf("pane probe = %+v (%v)", probe, err)
			}
			identity := core.Identity{ID: "member-id", Name: "alice", CanonicalName: "alice"}
			binding := core.Binding{ID: "member-binding", IdentityID: identity.ID, Server: probe.Server,
				PaneID: pane.PaneID, PanePID: probe.Panes[0].PID, PaneIncarnation: probe.Panes[0].Incarnation}
			if ok, err := client.PublishBinding(t.Context(), binding, identity); err != nil || !ok {
				t.Fatalf("binding published = %t (%v)", ok, err)
			}
			read := func(option string) string {
				return strings.TrimSuffix(server.Run("show-options", "-p", "-qv", "-t", pane.PaneID, option), "\n")
			}
			denied := func() int {
				body, err := os.ReadFile(log)
				if os.IsNotExist(err) {
					return 0
				} else if err != nil {
					t.Fatal(err)
				}
				return strings.Count(string(body), "denied\n")
			}
			client.Path, client.Process = wrapper, runOutsideClock(t, client.Process)
			synctest.Test(t, func(t *testing.T) {
				if _, err := client.RefreshBindingBadge(t.Context(), binding, identity, true, false); err != nil {
					t.Fatalf("a refused cosmetic write failed the caller: %v", err)
				}
			})
			wantBadge := "alice (tmt)"
			if refused == BadgeOption {
				wantBadge = ""
			}
			if denied() != 1 || read(BadgeOption) != wantBadge || read(badgeBorder) != "" || read(badgeBorderOwner) != "" {
				t.Fatalf("refused %s: denied %d, badge %q, border %q, owner %q",
					refused, denied(), read(BadgeOption), read(badgeBorder), read(badgeBorderOwner))
			}
			synctest.Test(t, func(t *testing.T) {
				if err := client.ClearBindingBadge(t.Context(), binding, identity); err != nil {
					t.Fatalf("a refused cleanup failed the caller: %v", err)
				}
			})
			if want := map[string]int{badgeBorder: 1, BadgeOption: 2}[refused]; denied() != want {
				t.Fatalf("refused %s: %d denials after cleanup, want %d", refused, denied(), want)
			}
		})
	}
}
