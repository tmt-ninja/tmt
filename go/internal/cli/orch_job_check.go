package cli

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/check"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// checkRuns claims, runs and settles check jobs, and wakes the owner when a
// result was sent. The clock and `orch job send` share it.
type checkRuns struct {
	app      application
	root     home.Root
	store    *storage.Storage
	service  *storage.RequestService
	runner   check.Runner
	programs func(runID uint64) ports.Process
}

func (app application) checkRuns(root home.Root, store *storage.Storage) checkRuns {
	service := storage.NewRequestService(store, wallClock{})
	return checkRuns{app: app, root: root, store: store, service: service, runner: evaluatorRunner(root),
		programs: func(runID uint64) ports.Process {
			return process.Runner{
				ReapWait: tick.ChildReapWait,
				RecordGroup: func(ctx context.Context, group int) error {
					return service.RecordCheckProcess(ctx, runID, group)
				},
			}
		}}
}

func (c checkRuns) LastSlot(ctx context.Context, jobID string, revision uint64) (*int64, error) {
	return c.service.LastCheckSlot(ctx, jobID, revision)
}

func (c checkRuns) Miss(ctx context.Context, jobID string, revision uint64, from, through int64) error {
	return c.service.MissChecks(ctx, jobID, revision, from, through)
}

func (c checkRuns) Interrupt(ctx context.Context) error {
	settings, err := c.app.apiDispatchDelivery(c.root).Settings()
	if err != nil {
		return err
	}
	settled, err := c.service.InterruptChecks(ctx, settings.RetentionDays, process.GroupGone)
	for _, run := range settled {
		c.wake(ctx, run, settings.PasteDelay)
	}
	return err
}

func (c checkRuns) Run(ctx context.Context, in core.CheckClaimInput) (*core.CheckResult, error) {
	_, settled, err := c.execute(ctx, in)
	if err != nil || settled == nil {
		return nil, err
	}
	return &settled.Result, nil
}

// execute returns a nil settled run when the claim did not lead to one.
func (c checkRuns) execute(ctx context.Context, in core.CheckClaimInput) (core.CheckClaim, *core.CheckSettled, error) {
	settings, err := c.app.apiDispatchDelivery(c.root).Settings()
	if err != nil {
		return core.CheckClaim{}, nil, err
	}
	in.RetentionDays = settings.RetentionDays
	claim, err := c.service.ClaimCheck(ctx, in)
	if err != nil {
		return claim, nil, err
	}
	settled := claim.Settled
	if claim.Outcome == core.CheckClaimed {
		run := check.Check{Target: claim.Title, Instruction: claim.Message, Definition: claim.Check, Path: claim.ProbePath}
		if e := claim.Check.Evaluator; e != nil {
			run.Evaluator = check.Evaluator{Name: e.Name, Argv: claim.Argv}
			if !e.Custom() {
				run.Evaluator.BuiltIn = builtInOrGone(e.Name)
			}
		}
		runner := c.runner
		runner.Process = c.programs(claim.RunID)
		outcome := runner.Run(ctx, run)
		// A stopping clock still records what the run did and cost.
		saving, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		saved, err := c.service.SettleCheck(saving, core.CheckSettleInput{RunID: claim.RunID, Result: outcome.Result, RetentionDays: settings.RetentionDays,
			Evidence: core.CheckEvidence{Path: outcome.Path, Version: outcome.Version, AuthMethod: outcome.Method, Started: outcome.Started,
				InputTokens: outcome.InputTokens, OutputTokens: outcome.OutputTokens, CostMicroUSD: outcome.CostMicroUSD}})
		if err != nil {
			return claim, nil, err
		}
		settled = &saved
	}
	if settled != nil {
		c.wake(ctx, *settled, settings.PasteDelay)
	}
	return claim, settled, nil
}

func (c checkRuns) wake(ctx context.Context, run core.CheckSettled, delay time.Duration) {
	accepted := run.Acceptance
	if accepted == nil || accepted.Wake == nil || len(accepted.Receipt.Items) != 1 {
		return
	}
	c.app.apiDispatchDelivery(c.root).Wake(ctx, c.store, c.service, accepted.Receipt.Items[0],
		core.DirectDispatchWake{SenderName: accepted.Wake.SenderName, Message: accepted.Wake.Message}, core.RequestDeliveryRequest, delay)
}
