package cli

import (
	"context"
	"errors"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// publishStopDigest spends the sealed checklist's one permission to write
// the shared Stop block payload. A partial write settles uncertain.
func publishStopDigest(ctx context.Context, store ports.DigestStore, claim digest.ClaimedChecklist,
	recheck func(context.Context) bool, write func(context.Context, []byte) (int, error), now func() uint64,
) (core.DigestLearningOutcome, error) {
	var learning core.DigestLearningOutcome
	batch := claim.Batch
	settle := func(outcome core.DigestState) error {
		_, err := store.Settle(ctx, core.DigestSettlement{
			IdentityID: batch.IdentityID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken,
			Outcome: outcome, NowMs: now(),
		})
		return err
	}
	payload := claude.EncodeStopContinuation(claim.Text)
	if len(payload) == 0 || !recheck(ctx) {
		return learning, settle(core.DigestStateDefinitelyUnsent)
	}
	policies, err := store.ReadPolicies(ctx, core.DigestIdentityQuery{
		IdentityIDs: []core.IdentityID{batch.IdentityID}, NowMs: now(),
	})
	if err != nil {
		return learning, err
	}
	if len(policies) != 1 || policies[0].IdentityID != batch.IdentityID {
		return learning, nil
	}
	if !sameStopDigestClaim(policies[0].ActiveChecklist, batch) {
		return core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: "checklist_changed"}, nil
	}
	outcome := core.DigestStateDefinitelyUnsent
	if ctx.Err() == nil {
		written, _ := write(ctx, payload)
		switch {
		case written == len(payload):
			outcome = core.DigestStateDelivered
			learning.Kind = core.DigestLearningDelivered
		case written != 0:
			outcome = core.DigestStateUncertain
		}
	}
	return learning, settle(outcome)
}

// recordDigestOutcome mirrors native digest_hook_command.rs::record_outcome.
// Only the managed launch environment selects the row. A supplied scope is a
// fence, and worker coordinates can never select the diagnostic destination.
func (app application) recordDigestOutcome(ctx context.Context, root home.Root, driver core.DriverName,
	scope *core.HookCaptureLaunch, outcome core.DigestLearningOutcome,
) {
	if _, _, _, valid := outcome.Diagnostic(); !valid || ctx.Err() != nil || app.caller.lookup == nil {
		return
	}
	raw, _ := app.caller.lookup(hookLaunchEnv)
	if len(raw) > 1024 {
		return
	}
	coordinates, ok := decodeHookCoordinates(raw)
	if !ok {
		return
	}
	launch := core.HookCaptureLaunch{
		IdentityID: coordinates.IdentityID, BindingID: coordinates.BindingID, StartupInput: coordinates.StartupInput,
		OwnerPID: coordinates.Owner.PID, OwnerStart: coordinates.Owner.StartIdentity,
	}
	if !validDigestHookLaunch(launch) || scope != nil && *scope != launch {
		return
	}
	store, closeStore, err := app.openDigestStore(ctx, root)
	if err != nil || store == nil {
		return
	}
	defer closeStore()
	if writer, ok := store.(ports.DigestLearningStore); ok {
		_, _ = writer.RecordDigestOutcome(ctx, launch, driver, outcome)
	}
}

func sameStopDigestClaim(current *core.DigestChecklist, batch core.DigestChecklist) bool {
	return current != nil && current.IdentityID == batch.IdentityID && current.ID == batch.ID &&
		current.AttemptToken == batch.AttemptToken && current.State == core.DigestStateClaimed
}

// Both Claude and Codex use the native systemMessage field.
const legacyDigestNotice = `{"systemMessage":"tmt: This session was started by an older tmt. Restart it to use the current hooks."}`

func finishLegacyDigestNotice(ctx context.Context, root home.Root, out *os.File, driver core.DriverName,
	session string, proved bool, proofErr error, prior core.DigestLearningOutcome,
) core.DigestLearningOutcome {
	var refusal hookDigestRefusal
	if errors.As(proofErr, &refusal) {
		return core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: string(refusal)}
	}
	if proofErr != nil || !proved {
		return prior
	}
	claimed, err := digest.ClaimLegacyNotice(ctx, root, driver, session)
	if err != nil {
		return core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: "notice_unavailable"}
	}
	if !claimed {
		return prior
	}
	// The marker is spent before output, even if the write fails. An
	// attempted notice suppresses the earlier empty diagnostic, as native does.
	_, _ = process.WriteHandoff(ctx, out, []byte(legacyDigestNotice))
	return core.DigestLearningOutcome{}
}
