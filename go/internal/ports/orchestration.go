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
	CheckJobWrite(context.Context, core.OrchJobWrite) error
	CheckJobSend(context.Context, string, *core.JobActor) error
	HoldJob(context.Context, core.OrchJobHold) (core.OrchJobWriteResult, error)
}

type OrchJobRunner interface {
	RunJob(context.Context, core.OrchJobRunInput) (core.OrchJobRunResult, error)
}

// OrchJobFailureRecorder keeps the latest failed scheduled start of each job.
// recorded is false when the slot ran after all or the job is gone.
type OrchJobFailureRecorder interface {
	RecordJobFailure(ctx context.Context, jobID string, failure core.OrchJobFailure) (recorded bool, err error)
}

// OrchCheckStore holds what the user decided about check jobs.
type OrchCheckStore interface {
	ReadJobCheck(ctx context.Context, jobID string, now uint64) (core.JobCheckState, error)
	ApproveJobCheck(ctx context.Context, jobID string, approval core.JobCheckApproval) error
	RevokeJobCheck(ctx context.Context, jobID string) (changed bool, err error)
	ReadCheckLimits(ctx context.Context, now uint64) (core.CheckLimits, error)
	SetCheckLimits(ctx context.Context, runs, microUSD *core.DailyLimit) error
	ReadCheckApproval(ctx context.Context) (core.CheckApprovalState, error)
	SetCheckApproval(ctx context.Context, off *core.CheckApprovalOff) (core.CheckApprovalState, error)
	CheckJobsUsing(ctx context.Context, evaluator string) ([]core.OrchJob, error)
}

// OrchCheckRunner claims a slot before a check runs and settles it afterwards.
type OrchCheckRunner interface {
	ClaimCheck(context.Context, core.CheckClaimInput) (core.CheckClaim, error)
	SettleCheck(context.Context, core.CheckSettleInput) (core.CheckSettled, error)
	LastCheckSlot(ctx context.Context, jobID string, revision uint64) (*int64, error)
	MissChecks(ctx context.Context, jobID string, revision uint64, from, through int64) error
	RecordCheckProcess(ctx context.Context, runID uint64, group int) error
	// groupGone must be a nonblocking observation under the settlement writer.
	InterruptChecks(ctx context.Context, retentionDays uint64, groupGone func(int) bool) ([]core.CheckSettled, error)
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
