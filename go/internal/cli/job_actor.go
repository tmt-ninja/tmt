package cli

import (
	"context"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// jobActor is who writes a job: the identity named with --identity, else the
// caller's bound identity, else the recorded user when a person is calling.
// Nil means Core cannot verify the caller.
func (app application) jobActor(ctx context.Context, root home.Root, store ports.Store, explicit *string) (*core.JobActor, *core.RequestFailure) {
	storageFailure := &core.RequestFailure{Code: "IDENTITY_ERROR", Message: "Could not read identity storage.", Status: 1}
	setting, err := configuredUserNameResolver(root)()
	if err != nil {
		return nil, &core.RequestFailure{Code: "CONFIG_ERROR", Message: "Could not read job settings.", Status: 1}
	}
	person, err := api.ReadConfiguredPerson(ctx, store, setting)
	if err != nil {
		return nil, storageFailure
	}
	actor := func(identity *core.Identity) *core.JobActor {
		return &core.JobActor{ID: identity.ID, Name: identity.Name, RecordedUser: person != nil && person.ID == identity.ID}
	}
	var identity *core.Identity
	if explicit != nil {
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			identity, err = core.ResolveIdentity(tx.Identities(), *explicit)
			return err
		})
		if err != nil {
			return nil, storageFailure
		}
		if identity == nil {
			return nil, &core.RequestFailure{Code: "NAME_NOT_FOUND", Message: "Explicit identity was not found.", Status: 3}
		}
		return actor(identity), nil
	}
	claim, probe, failure := app.caller.observe(ctx)
	if failure == nil {
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			identity, err = verifiedCaller(tx, claim, probe)
			return err
		})
		if err != nil {
			return nil, storageFailure
		}
		if identity != nil {
			return actor(identity), nil
		}
	} else if failure.Code != "IDENTITY_REQUIRED" && failure.Code != "PANE_NOT_FOUND" {
		return nil, &core.RequestFailure{Code: "ORCH_SENDER_UNKNOWN", Status: 1,
			Message: "Could not verify the caller: " + failure.Message + " Or specify --identity."}
	}
	if app.caller.callerKind(ctx, os.Getpid(), time.Second) != callerHuman {
		return nil, nil
	}
	if person == nil {
		return nil, &core.RequestFailure{Code: "ORCH_SENDER_UNKNOWN", Status: 1,
			Message: "No user is recorded yet. Record yourself with `" + flavor.Binary + " identity create <name>`, `" +
				flavor.Binary + " identity meta set user true --identity <name>` and `" +
				flavor.Binary + " config set user.name <name> --global`."}
	}
	return actor(person), nil
}
