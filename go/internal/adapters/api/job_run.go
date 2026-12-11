package api

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const orchestrationJobRun = "orchestration.job.run"

// JobExecution composes the request service and post-commit host delivery with
// the API session's existing database handle.
type JobExecution func(context.Context, *storage.Storage, orchestration.JobRunRequest, core.Originator) (orchestration.JobRunView, *core.RequestFailure)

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
	result, failure := s.executeJob(ctx, s.store, input, originator)
	if failure != nil {
		return orchestration.JobRunView{}, orchestrationWriteFault(failure)
	}
	return result, nil
}
