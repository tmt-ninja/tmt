//go:build darwin || linux

package host

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestInspectHostDriverUsesNativeProbeBoundsAndOneLockedRecheck(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "state")}
	path := filepath.Join(world, "candidate")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 91\n"), 0700); err != nil {
		t.Fatal(err)
	}
	actualPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + world, "TMT_APPROVAL_FIXTURE=value"}
	calls := 0
	runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		want := []string{"TMT_DRIVER_CALL=1", actualPath, "__tmt-driver", "1", "capabilities"}
		if spec.Path != "/usr/bin/env" || !reflect.DeepEqual(spec.Args, want) ||
			!reflect.DeepEqual(spec.Env, env) || spec.Dir != "" ||
			spec.Timeout != 10*time.Second || spec.MaxOut != 4096 ||
			string(spec.Stdin) != `{"deadlineMs":1000}` {
			t.Fatalf("unexpected capability call: %+v", spec)
		}
		return ports.Bounded{Stdout: []byte(`{"ok":{"kind":"host","name":"candidate","version":"1","protocols":[1],"ops":["snapshot"],"paneId":{"prefix":"candidate-"}}}`)}, nil
	})
	if err := os.Chmod(path, 0770); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectDriver(t.Context(), root, runner, path, world, env); !errors.Is(err, ErrDriverUnsafe) || calls != 0 {
		t.Fatalf("writable candidate was probed: calls=%d (%v)", calls, err)
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(world, 0770); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectDriver(t.Context(), root, runner, path, world, env); !errors.Is(err, ErrDriverUnsafe) || calls != 0 {
		t.Fatalf("candidate in writable parent was probed: calls=%d (%v)", calls, err)
	}
	if err := os.Chmod(world, 0700); err != nil {
		t.Fatal(err)
	}
	approval, err := InspectDriver(t.Context(), root, runner, path, world, env)
	if err != nil || approval.Entry().Name != "candidate" || calls != 1 {
		t.Fatalf("approval=%+v calls=%d (%v)", approval.Entry(), calls, err)
	}
	if _, err := os.Stat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("inspection provisioned the registry root: %v", err)
	}
	// A different approval installed between inspection and consent now owns
	// the prefix. The write must refuse without changing that registry.
	_, existing := fixtureDriverApproval(t)
	existing.Name = "other"
	existing.Capabilities = []byte(`{"kind":"host","name":"other","version":"1","protocols":[1],"ops":["snapshot"],"paneId":{"prefix":"candidate-"}}`)
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixtureApproval(t, root, existing)
	registry := filepath.Join(root.Dir, "drivers.json")
	before, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CommitDriverApproval(t.Context(), root, approval); !errors.Is(err, ErrDriverRefused) {
		t.Fatalf("changed approval conflict was accepted: %v", err)
	}
	after, err := os.ReadFile(registry)
	if err != nil || !bytes.Equal(after, before) || calls != 1 {
		t.Fatalf("commit changed a conflicting registry or ran a driver: calls=%d (%v)", calls, err)
	}
}

func TestRuntimeApprovalDoesNotClaimBuiltInExecutables(t *testing.T) {
	caps := &driverprotocol.RuntimeCapabilities{
		Kind: "runtime", Name: "fixture-runtime", Version: "1", Protocols: []uint32{1},
		Ops: []string{"locations"}, Executables: []string{"codex"}, Claims: true,
	}
	approval := DriverApproval{record: driverRecord{Name: caps.Name}, runtime: caps}
	for _, claims := range []bool{true, false} {
		caps.Claims = claims
		declaration, err := driverprotocol.NewRuntimeDeclaration(caps)
		if err != nil {
			t.Fatal(err)
		}
		approval.declaration = declaration
		err = approval.admit(nil)
		if claims && !errors.Is(err, ErrDriverRefused) || !claims && err != nil {
			t.Fatalf("claims=%t: %v", claims, err)
		}
	}
}

func TestFirstPartyApprovalExpansionMatchesNative(t *testing.T) {
	target := "herdr:{id}"
	launch := []string{"herdr", "open"}
	approved := driverprotocol.Capabilities{
		Kind: "host", Protocols: []uint32{1}, Name: "herdr", Version: "1",
		PaneID: driverprotocol.PaneIDSyntax{Prefix: "herdr_"}, Target: &target,
		Ops: []string{"caller", "snapshot", "probe"}, CallerEnv: []string{"HERDR_PANE", "HERDR_SOCKET"},
		Launch: &launch,
	}
	for _, tc := range []struct {
		name                   string
		runtimeOld, runtimeNew bool
		update                 func(*driverprotocol.Capabilities)
		want                   string
	}{
		{name: "unchanged"},
		{name: "version and conditional publication", update: func(current *driverprotocol.Capabilities) {
			current.Version = "2"
			current.ConditionalPublish = true
		}},
		{name: "narrower declaration", update: func(current *driverprotocol.Capabilities) {
			current.Protocols = []uint32{2, 1}
			current.Ops = []string{"caller"}
			current.CallerEnv = []string{"HERDR_PANE"}
			current.Launch = nil
		}},
		{name: "runtime approval", runtimeOld: true, want: "runtime or changed-kind upgrades require approval again"},
		{name: "runtime candidate", runtimeNew: true, want: "runtime or changed-kind upgrades require approval again"},
		{name: "protocol takes precedence", update: func(current *driverprotocol.Capabilities) {
			current.Protocols = []uint32{2}
			current.Target = nil
			current.Ops = []string{"send"}
		}, want: "it no longer speaks protocol 1"},
		{name: "pane ID takes precedence over operations", update: func(current *driverprotocol.Capabilities) {
			current.PaneID.Prefix = "different_"
			current.Ops = []string{"send"}
		}, want: "it changed its pane-ID or target syntax"},
		{name: "target removed", update: func(current *driverprotocol.Capabilities) {
			current.Target = nil
		}, want: "it changed its pane-ID or target syntax"},
		{name: "same target spelling in another value", update: func(current *driverprotocol.Capabilities) {
			value := target
			current.Target = &value
		}},
		{name: "added operations take precedence over environment", update: func(current *driverprotocol.Capabilities) {
			current.Ops = []string{"send", "caller", "resolve-target"}
			current.CallerEnv = []string{"HERDR_NEW"}
		}, want: "it now also runs send, resolve-target"},
		{name: "added environment takes precedence over launch", update: func(current *driverprotocol.Capabilities) {
			current.CallerEnv = []string{"HERDR_MORE", "HERDR_PANE", "HERDR_EXTRA"}
			current.Launch = &[]string{"herdr", "new"}
		}, want: "it now also reads HERDR_MORE, HERDR_EXTRA"},
		{name: "changed launch", update: func(current *driverprotocol.Capabilities) {
			current.Launch = &[]string{"herdr", "open", "--new"}
		}, want: "it now opens panes with a command you have not approved"},
		{name: "same launch argv in another slice", update: func(current *driverprotocol.Capabilities) {
			current.Launch = &[]string{"herdr", "open"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := approved
			if tc.update != nil {
				tc.update(&current)
			}
			oldHost, newHost := &approved, &current
			if tc.runtimeOld {
				oldHost = nil
			}
			if tc.runtimeNew {
				newHost = nil
			}
			if got := firstPartyApprovalExpansion(1, oldHost, newHost); got != tc.want {
				t.Fatalf("approval expansion = %q, want %q", got, tc.want)
			}
		})
	}
	noLaunch := approved
	noLaunch.Launch = nil
	if got := firstPartyApprovalExpansion(1, &noLaunch, &approved); got != "it now opens panes with a command you have not approved" {
		t.Fatalf("new launch = %q, want fresh-approval reason", got)
	}
}
