package api

import (
	"context"
	"encoding/json/jsontext"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const orchestrationJobRun = "orchestration.job.run"
const orchestrationJobHold = "orchestration.job.hold"

// holdJob is upkeep of a gone owner's job; it names no caller.
func (s *requestSession) holdJob(ctx context.Context, input jsontext.Value, now uint64) (orchestration.JobHoldReport, *Fault) {
	request, ok := orchestration.DecodeJobHold(input)
	if !ok {
		return orchestration.JobHoldReport{}, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return orchestration.JobHoldReport{}, fault
	}
	report, failure := orchestration.HoldJob(ctx, s.store, request, now)
	if failure != nil {
		return orchestration.JobHoldReport{}, orchestrationWriteFault(failure)
	}
	return report, nil
}

// JobActorResolver verifies who writes a job: the named identity, else the
// caller of this process. A nil actor is an unverified caller.
type JobActorResolver func(context.Context, *storage.Storage, *string) (*core.JobActor, *core.RequestFailure)

func (s *requestSession) resolveJobActor(ctx context.Context, explicit *string) (*core.JobActor, *Fault) {
	if s.jobActor == nil {
		return nil, nil
	}
	actor, failure := s.jobActor(ctx, s.store, explicit)
	if failure != nil {
		return nil, orchestrationWriteFault(failure)
	}
	return actor, nil
}

// JobExecution composes the request service and post-commit host delivery with
// the API session's existing database handle.
type JobExecution func(context.Context, *storage.Storage, orchestration.JobRunRequest, core.Originator, *core.JobActor) (orchestration.JobRunView, *core.RequestFailure)

func (s *requestSession) runJob(ctx context.Context, request Request) (orchestration.JobRunView, *Fault) {
	input, ok := orchestration.DecodeJobRun(request.Input)
	if !ok {
		return orchestration.JobRunView{}, invalid()
	}
	if s.executeJob == nil {
		return orchestration.JobRunView{}, unavailable()
	}
	if fault := s.open(ctx); fault != nil {
		return orchestration.JobRunView{}, fault
	}
	originator := core.Originator{Kind: core.OriginatorUnknown}
	if request.Identity != nil {
		var selected *core.Identity
		err := s.store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			selected, err = core.ResolveIdentity(tx.Identities(), *request.Identity)
			return err
		})
		if err != nil {
			return orchestration.JobRunView{}, unavailable()
		}
		if selected == nil {
			return orchestration.JobRunView{}, &Fault{Code: "NAME_NOT_FOUND", Message: "Explicit originator identity was not found."}
		}
		originator = core.Originator{Kind: core.OriginatorExplicit, IdentityID: &selected.ID}
	}
	var actor *core.JobActor
	if input.ManualOperationID != nil {
		var fault *Fault
		if actor, fault = s.resolveJobActor(ctx, request.Identity); fault != nil {
			return orchestration.JobRunView{}, fault
		}
	}
	result, failure := s.executeJob(ctx, s.store, input, originator, actor)
	if failure != nil {
		return orchestration.JobRunView{}, orchestrationWriteFault(failure)
	}
	return result, nil
}
