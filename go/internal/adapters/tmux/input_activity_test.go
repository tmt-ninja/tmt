//go:build darwin || linux

package tmux

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestInputActivityMatchesNativeViewerEvidence(t *testing.T) {
	now := time.UnixMilli(10500)
	row := func(id, value string) string { return id + inputActivitySeparator + value + "\n" }
	for _, test := range []struct {
		name, output string
		want         uint64
		known        bool
	}{
		{name: "empty"},
		{name: "other", output: row("%2", "10")},
		{name: "target and other", output: row("%1", "5") + row("%2", "10"), want: 4501, known: true},
		{name: "latest target", output: row("%1", "5") + row("%1", "9"), want: 501, known: true},
		{name: "current second", output: row("%1", "10"), known: true},
		{name: "malformed time", output: row("%1", "junk")},
		{name: "future time", output: row("%1", "11")},
		{name: "zero time", output: row("%1", "0")},
		{name: "missing time", output: row("%1", "")},
		{name: "CRLF", output: row("%1", "5\r"), want: 4501, known: true},
		{name: "unterminated CR", output: strings.TrimSuffix(row("%1", "5\r"), "\n")},
		{name: "missing fields", output: "missing fields"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := parseInputActivity(test.output, "%1", now)
			if (got != nil) != test.known || got != nil && *got != test.want {
				t.Fatalf("parseInputActivity(%q) = %v, want %d (known %t)", test.output, got, test.want, test.known)
			}
		})
	}
}

func TestInputActivityReadsOnlyVerifiedBindingSocket(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	base := process.Runner{}
	client := Client{Path: path, Process: base}
	pane := ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))}
	if _, err := client.EnsureServerID(t.Context(), pane.Server); err != nil {
		t.Fatal(err)
	}
	probe, err := client.ProbeBinding(t.Context(), pane)
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 {
		t.Fatalf("probe: %+v, %v", probe, err)
	}
	obs := probe.Panes[0]
	identity := core.Identity{ID: "identity", Name: "member", CanonicalName: "member"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: probe.Server, PaneID: pane.PaneID, PanePID: obs.PID, PaneIncarnation: obs.Incarnation}
	if published, err := client.PublishBinding(t.Context(), binding, identity); err != nil || !published {
		t.Fatalf("publish: %t, %v", published, err)
	}
	var called int
	var injected error
	client.Process = runFunc(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path == path && len(spec.Args) >= 4 && spec.Args[3] == "list-clients" {
			called++
			if spec.Timeout != operationTimeout || len(spec.Stdin) != 0 ||
				!slices.Equal(spec.Args, []string{"-u", "-S", server.Socket, "list-clients", "-F", inputActivityFormat}) {
				t.Fatalf("input evidence called with %+v", spec)
			}
			if injected != nil {
				return ports.Bounded{}, injected
			}
			return ports.Bounded{Stdout: []byte(pane.PaneID + inputActivitySeparator + "1\n")}, nil
		}
		return base.Run(ctx, spec)
	})
	wrong := binding
	wrong.ID = "replaced"
	if age, err := client.InputActivity(t.Context(), identity, wrong); age != nil || err != nil || called != 0 {
		t.Fatalf("wrong binding observed activity: %v, %v, calls %d", age, err, called)
	}
	if age, err := client.InputActivity(t.Context(), identity, binding); age == nil || err != nil || called != 1 {
		t.Fatalf("exact binding: %v, %v, calls %d", age, err, called)
	}
	injected = process.ErrChildCleanupUnconfirmed
	if age, err := client.InputActivity(t.Context(), identity, binding); age != nil || !errors.Is(err, injected) {
		t.Fatalf("cleanup failure = %v, %v", age, err)
	}
	injected = errors.New("viewer evidence unavailable")
	if age, err := client.InputActivity(t.Context(), identity, binding); age != nil || err != nil {
		t.Fatalf("unavailable viewer evidence = %v, %v", age, err)
	}
}
