//go:build darwin || linux

package cli

import (
	"context"
	"os"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type agyDigestLaunchEvidence struct {
	launch  core.HookCaptureLaunch
	binding core.Binding
	runtime core.ProcessIncarnation
}

// proveAgyDigestLaunch freezes the endpoint binding and remembered pair in
// one read, then proves the independent callback against that exact snapshot.
// The result grants no capture or delivery authority.
func proveAgyDigestLaunch(ctx context.Context, store ports.Store, endpoint core.EndpointKey, probe core.EndpointProbe,
	session string, scope *core.HookCaptureLaunch, runner ports.Process,
) (*agyDigestLaunchEvidence, error) {
	if session == "" || runner == nil {
		return nil, nil
	}
	var selected *core.ResumeSnapshot
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		binding, err := repo.FindByEndpoint(endpoint)
		if err != nil || binding == nil || binding.EndpointKey() != endpoint {
			return err
		}
		remembered, err := repo.ReadResume(binding.IdentityID)
		if err != nil || remembered == nil || remembered.Identity.ID != binding.IdentityID ||
			!reflect.DeepEqual(remembered.PriorBinding, binding) || remembered.Selected == nil ||
			remembered.Selected.Driver != "agy" || remembered.Selected.ProviderSession != session {
			return err
		}
		selected = remembered
		return nil
	})
	if err != nil || selected == nil {
		return nil, err
	}
	binding := *selected.PriorBinding
	if binding.Session.LaunchOwner == nil {
		return nil, nil
	}
	owner := *binding.Session.LaunchOwner
	launch := core.HookCaptureLaunch{
		IdentityID: binding.IdentityID, BindingID: binding.ID,
		OwnerPID: owner.PID, OwnerStart: owner.StartIdentity,
	}
	if scope != nil {
		launch.StartupInput = scope.StartupInput
		if launch != *scope {
			return nil, nil
		}
	}
	main, err := agy.ProveDigestStop(ctx, runtime.Observer{Process: runner}, os.Getpid(),
		selected.Identity, binding, probe, session, owner)
	if err != nil || main.PID == 0 {
		return nil, err
	}
	return &agyDigestLaunchEvidence{launch: launch, binding: binding, runtime: main}, nil
}
