package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type OrchReader interface {
	ReadPlans(context.Context) (core.OrchPlansPage, error)
	ReadPolicySnapshot(context.Context, core.OrchSnapshotQuery) (core.OrchSnapshotPage, error)
	ReadTalkFacts(context.Context, core.OrchTalkFactsQuery) (core.OrchTalkFactsPage, error)
	ReadJournal(context.Context, core.OrchJournalQuery) (core.OrchJournalPage, error)
	ReadJobs(context.Context, core.OrchJobQuery) (core.OrchJobReadPage, error)
	SchemaVersion(context.Context) (uint64, error)
	WakeAdmissionMs(context.Context) (uint64, error)
}

type OrchJobWriter interface {
	ReadJobWriteFence(context.Context, core.OrchJobWriteQuery) (core.OrchJobWriteFence, error)
	ApplyJobWrite(context.Context, core.OrchJobWrite) (core.OrchJobWriteResult, error)
}

type OrchJobImporter interface {
	ReadJobImportReceipt(context.Context, string) (*core.OrchJobImportReceipt, error)
	ImportJobs(context.Context, core.OrchJobImport) (core.OrchJobImportReceipt, error)
}

type OrchJobRunner interface {
	RunJob(context.Context, core.OrchJobRunInput) (core.OrchJobRunResult, error)
}

type OrchTalkResumer interface {
	ReadTalkResumeFence(ctx context.Context, a, b core.IdentityID, actor *core.IdentityID) (core.OrchTalkResumeFence, error)
	ResumeTalks(ctx context.Context, a, b core.IdentityID, actor *core.IdentityID, expected []core.RequestID) ([]core.RequestID, error)
}

// OrchConfigWriter calls change once inside the writer. The callback treats
// the input as read-only, returns a proposed snapshot and does no external I/O.
type OrchConfigWriter interface {
	UpdateOrchestration(ctx context.Context, change func(core.OrchStoredState) (core.OrchSnapshot, error)) (changed bool, err error)
}
