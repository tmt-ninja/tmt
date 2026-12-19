package cli

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"time"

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
	recheck func(context.Context) bool, decorate func(context.Context, []byte) []byte,
	write func(context.Context, []byte) (int, error), now func() uint64,
) (core.DigestLearningOutcome, error) {
	return publishProviderStopDigest(ctx, store, claim, claude.EncodeStopContinuation, recheck, decorate, write, now)
}

func publishProviderStopDigest(ctx context.Context, store ports.DigestStore, claim digest.ClaimedChecklist,
	encode func(string) []byte,
	recheck func(context.Context) bool, decorate func(context.Context, []byte) []byte,
	write func(context.Context, []byte) (int, error), now func() uint64,
) (core.DigestLearningOutcome, error) {
	var learning core.DigestLearningOutcome
	batch := claim.Batch
	settle := func(outcome core.DigestState) error {
		settlement := core.DigestSettlement{
			IdentityID: batch.IdentityID, ChecklistID: batch.ID, AttemptToken: batch.AttemptToken,
			Outcome: outcome, NowMs: now(), ReminderResult: batch.ReminderResult,
		}
		if outcome == core.DigestStateDelivered {
			return settleDeliveredStopDigest(ctx, store, settlement)
		}
		// A partial handoff keeps its claim on the work context, as native
		// does: the batch stays sealed and blocks later arrivals until the
		// next claim reaps it as uncertain.
		_, err := store.Settle(ctx, settlement)
		return err
	}
	payload := encode(claim.Text)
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
		if decorate != nil {
			payload = decorate(ctx, payload)
		}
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

// Claude, Codex and Antigravity use the native systemMessage field.
const legacyDigestMessage = "tmt: This session was started by an older tmt. Restart it to use the current hooks."
const legacyDigestNotice = `{"systemMessage":"` + legacyDigestMessage + `"}`

// legacyDigestDecoration is called only after publication proof and the active
// attempt recheck. An optional notice cannot block the original Digest.
func legacyDigestDecoration(legacy bool, root home.Root, driver core.DriverName, session string) func(context.Context, []byte) []byte {
	if !legacy {
		return nil
	}
	return func(ctx context.Context, payload []byte) []byte {
		withNotice := encodeLegacyDigestNotice(payload)
		if withNotice == nil {
			return payload
		}
		if claimed, err := digest.ClaimLegacyNotice(ctx, root, driver, session); err == nil && claimed {
			return withNotice
		}
		return payload
	}
}

func encodeLegacyDigestNotice(payload []byte) []byte {
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(payload, &fields); err != nil || fields == nil {
		return nil
	}
	if _, exists := fields["systemMessage"]; exists {
		return nil
	}
	fields["systemMessage"] = jsontext.Value(`"` + legacyDigestMessage + `"`)
	encoded, err := json.Marshal(fields, json.Deterministic(true))
	if err != nil {
		return nil
	}
	return encoded
}

func finishLegacyDigestNotice(ctx context.Context, root home.Root, out *os.File, driver core.DriverName,
	session string, proved bool, proofErr error, prior core.DigestLearningOutcome,
) core.DigestLearningOutcome {
	outcome, _ := publishLegacyDigestNotice(ctx, root, out, driver, session, proved, proofErr, prior)
	return outcome
}

// The second result records an output attempt even when the bounded write fails.
func publishLegacyDigestNotice(ctx context.Context, root home.Root, out *os.File, driver core.DriverName,
	session string, proved bool, proofErr error, prior core.DigestLearningOutcome,
) (core.DigestLearningOutcome, bool) {
	var refusal hookDigestRefusal
	if errors.As(proofErr, &refusal) {
		return core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: string(refusal)}, false
	}
	if proofErr != nil || !proved {
		return prior, false
	}
	claimed, err := digest.ClaimLegacyNotice(ctx, root, driver, session)
	if err != nil {
		return core.DigestLearningOutcome{Kind: core.DigestLearningRefused, Name: "notice_unavailable"}, false
	}
	if !claimed {
		return prior, false
	}
	// The marker is spent before output, even if the write fails. An
	// attempted notice suppresses the earlier empty diagnostic, as native does.
	_, _ = process.WriteHandoff(ctx, out, []byte(legacyDigestNotice))
	return core.DigestLearningOutcome{}, true
}

// digestSettleWindow bounds the settlement of a Stop Digest attempt after the
// work deadline: within the provider's 3 s hook timeout (work budget 2 s).
const digestSettleWindow = 600 * time.Millisecond

// settleDeliveredStopDigest records a completely printed attempt. It must not
// stay claimed (#7989): the settlement has its own window past the work
// deadline and retries a failed write within it, and the caller never prints
// again. A settlement still failing at the end is returned; the next claim
// reaps that attempt as uncertain.
func settleDeliveredStopDigest(ctx context.Context, store ports.DigestStore, settlement core.DigestSettlement) error {
	deadline, ok := ctx.Deadline()
	if !ok || deadline.Before(time.Now()) {
		deadline = time.Now()
	}
	ctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline.Add(digestSettleWindow))
	defer cancel()
	for {
		_, err := store.Settle(ctx, settlement)
		if err == nil {
			return nil
		}
		retry := time.NewTimer(25 * time.Millisecond)
		select {
		case <-retry.C:
		case <-ctx.Done():
			retry.Stop()
			return err
		}
	}
}
