package cli

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runCodexDigest(ctx context.Context, root home.Root, out *os.File, stderr io.Writer, body []byte,
	scope *core.HookCaptureLaunch, worker bool,
) int {
	session := codex.DigestHookSession(body)
	if session == "" {
		return 0
	}
	event, ok := codex.DecodeActivityHook(body)
	if !ok || event.Session != session {
		return 0
	}
	if worker {
		if err := app.prepareCodexDigestHandoff(ctx, root, out, event, scope); err != nil {
			return reportDigestWorkerFailure(stderr, err)
		}
		return 0
	}
	executable, err := os.Executable()
	if err != nil {
		return 0
	}
	env := invoke.OverlayEnv(os.Environ(), []string{home.EnvHome + "=" + root.Dir})
	report := runProviderDigestWorker(ctx, process.Runner{}, executable, "codex", env, body, scope)
	learning := report.learningOutcome()
	defer func() { app.recordDigestOutcome(ctx, root, core.DriverCodex, scope, learning) }()
	handoff := report.handoff
	if handoff == nil || handoff.Runtime == nil || !validHookIncarnation(*handoff.Runtime) ||
		handoff.Session != session {
		return 0
	}
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil || store == nil {
		return 0
	}
	defer closeStore()
	proofApp := app
	proofApp.store = store
	claim := digest.ClaimedChecklist{
		Batch: core.DigestChecklist{IdentityID: handoff.Launch.IdentityID, ID: handoff.ChecklistID, AttemptToken: handoff.AttemptToken},
		Text:  handoff.Digest,
	}
	recheck := func(ctx context.Context) bool {
		proved := false
		err := proofApp.withCodexDigestLaunch(ctx, root, session, &handoff.Launch, process.Runner{},
			func(_ core.HookCaptureLaunch, evidence codexHookEvidence) error {
				proved = evidence.main == *handoff.Runtime
				return nil
			})
		return err == nil && proved
	}
	write := func(ctx context.Context, body []byte) (int, error) {
		return process.WriteHandoff(ctx, out, body)
	}
	learning, _ = publishStopDigest(ctx, store, claim, recheck, write, hookNowMs)
	return 0
}

func (app application) prepareCodexDigestHandoff(ctx context.Context, root home.Root, out *os.File,
	event codex.ActivityHook, scope *core.HookCaptureLaunch,
) error {
	runner, err := process.SupervisedProbes()
	if err != nil {
		return err
	}
	if app.tmux == nil {
		return errors.New("Codex Digest worker requires a host probe")
	}
	client, err := app.tmux()
	if err != nil {
		return err
	}
	client.Process = runner
	app.caller.probe = client.ProbeBinding
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil {
		return digestWorkerStageFailure("open", err)
	}
	if store == nil {
		return nil
	}
	defer closeStore()
	app.store = store
	return app.withCodexDigestLaunch(ctx, root, event.Session, scope, runner,
		func(launch core.HookCaptureLaunch, evidence codexHookEvidence) error {
			if codex.HasSetupStopObserver() {
				accepted, err := app.commitCodexActivity(ctx, root, store, evidence, event, false)
				if err != nil {
					return hookDigestRefusal("capture_failed")
				}
				if !accepted {
					return nil
				}
			}
			if err := app.drainHookCapturesForDigest(ctx, root, store, launch.IdentityID); err != nil {
				return digestWorkerStageFailure("ingest", err)
			}
			claim, err := claimDigestWorkerChecklist(ctx, out, store, closeStore, digest.ClaimInput{
				IdentityID: launch.IdentityID, Opportunity: core.DigestOpportunityTurnBoundary,
				Launch: &core.DigestLaunchFence{
					Expected: evidence.expected, ProviderSession: event.Session, Driver: core.DriverCodex,
				},
				RequireFirstFit: true, NowMs: hookNowMs(),
			})
			if err != nil || claim == nil {
				return err
			}
			return writeDigestWorkerHandoff(ctx, out, hookDigestHandoff{
				Launch: launch, Runtime: &evidence.main, Session: event.Session,
				ChecklistID: claim.Batch.ID, AttemptToken: claim.Batch.AttemptToken, Digest: claim.Text,
			})
		})
}

func (app application) withCodexDigestLaunch(ctx context.Context, root home.Root, session string,
	scope *core.HookCaptureLaunch, runner ports.Process, apply func(core.HookCaptureLaunch, codexHookEvidence) error,
) error {
	var coordinates *hookCoordinates
	if scope != nil {
		coordinates = &hookCoordinates{
			IdentityID: scope.IdentityID, BindingID: scope.BindingID, StartupInput: scope.StartupInput,
			Owner: core.ProcessIncarnation{PID: scope.OwnerPID, StartIdentity: scope.OwnerStart},
		}
	}
	return app.withCodexHookEvidence(ctx, root, coordinates, codex.LifecycleHook{Session: session}, false, runner,
		func(_ ports.Store, evidence codexHookEvidence) error {
			if !exactCodexActivitySession(evidence, session) {
				return nil
			}
			launch := core.HookCaptureLaunch{
				IdentityID: evidence.expected.IdentityID, BindingID: evidence.expected.ID,
				OwnerPID: evidence.owner.PID, OwnerStart: evidence.owner.StartIdentity,
			}
			if scope != nil {
				launch.StartupInput = scope.StartupInput
				if launch != *scope {
					return nil
				}
			}
			return apply(launch, evidence)
		})
}
