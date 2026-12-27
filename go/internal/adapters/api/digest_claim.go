package api

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"os/exec"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/gemini"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type claimInput struct {
	IdentityID  core.IdentityID        `json:"identityId"`
	Opportunity core.DigestOpportunity `json:"opportunity"`
}

type flushInput struct {
	IdentityID core.IdentityID `json:"identityId"`
	WhenBusy   bool            `json:"whenBusy"`
}

func decodeClaim(input jsontext.Value) (claimInput, bool) {
	var wire claimInput
	ok := decodeObject(input, &wire) && core.ValidUUID(string(wire.IdentityID)) && wire.Opportunity.Valid()
	return wire, ok
}

func decodeFlush(input jsontext.Value) (flushInput, bool) {
	var wire struct {
		IdentityID core.IdentityID `json:"identityId"`
		WhenBusy   jsontext.Value  `json:"whenBusy"`
	}
	if !decodeObject(input, &wire) || !core.ValidUUID(string(wire.IdentityID)) {
		return flushInput{}, false
	}
	switch string(wire.WhenBusy) {
	case "", "false", "true":
		return flushInput{IdentityID: wire.IdentityID, WhenBusy: string(wire.WhenBusy) == "true"}, true
	default:
		return flushInput{}, false
	}
}

func (s *requestSession) claimChecklist(ctx context.Context, in claimInput, now uint64) (any, error) {
	query := digest.ClaimInput{IdentityID: in.IdentityID, Opportunity: in.Opportunity, AllowSummary: true, NowMs: now}
	if in.Opportunity == core.DigestOpportunityIdle {
		idle, err := s.prepareIdle(ctx, in.IdentityID)
		if idle == nil || err != nil {
			return map[string]any{"claimed": false}, err
		}
		query.Launch = &idle.Launch
	}
	claim, err := digest.ClaimChecklist(ctx, s.store, query)
	if claim == nil || err != nil {
		return map[string]any{"claimed": false}, err
	}
	return orderedObject{
		{"claimed", true}, {"checklist", checklistDocument(&claim.Batch)},
		{"page", checklistPageDocument(core.DigestChecklistQuery{IdentityID: in.IdentityID, ChecklistID: &claim.Batch.ID}, claim.Page)},
		{"text", claim.Text},
	}, nil
}

// flushChecklist is native digest::flush: every paste waits the configured
// paste-enter delay before its submit.
func (s *requestSession) flushChecklist(ctx context.Context, in flushInput, now uint64, delay time.Duration) (any, error) {
	doc := map[string]any{"identityId": in.IdentityID, "state": "nothing_due"}
	stats, err := s.store.ReadStats(ctx, core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{in.IdentityID}, NowMs: now})
	if err != nil {
		return nil, err
	}
	// A claimed checklist suppresses dueCount even when the due watermark
	// covers later arrivals. Close only a stranded full idle attempt and
	// end this offer. The next tick evaluates independent items afresh.
	if stats[0].HeldCount > 0 && stats[0].DueCount == 0 && stats[0].NextEligibleAtMs == nil {
		closed, err := s.store.SettleStalledIdle(ctx, in.IdentityID, now)
		if err != nil {
			return nil, err
		}
		if closed {
			doc["state"] = "uncertain"
			doc["reason"] = "stale_idle_claim"
			return doc, nil
		}
	}
	pending, err := s.store.WakePending(ctx, in.IdentityID)
	if err != nil || (stats[0].DueCount == 0 && !pending) {
		return doc, err
	}
	doc["state"] = "not_idle"
	wakes, err := s.store.DigestHeldWakes(ctx, core.DigestDueQuery{IdentityID: in.IdentityID, NowMs: now})
	if err != nil {
		return nil, err
	}
	if !wakes {
		// A pending orchestration wake can reach this preflight even
		// when nothing is held but quiet replies.
		doc["state"] = "nothing_due"
		return doc, nil
	}
	input := digest.ClaimInput{IdentityID: in.IdentityID, Opportunity: core.DigestOpportunityIdle, NowMs: now}
	send, err := s.prepareOrdinaryTmuxFlush(ctx, in.IdentityID, delay)
	if err != nil {
		return nil, err
	}
	var target *digest.PreparedDelivery
	if send == nil {
		target, err = s.prepareIdleFlush(ctx, in.IdentityID, delay)
		if err != nil {
			return nil, err
		}
		if target == nil {
			target, err = s.prepareFirstTurn(ctx, in.IdentityID, delay)
			if err != nil {
				return nil, err
			}
		}
		input.AllowSummary = target != nil
		if target == nil {
			target, err = s.prepareLive(ctx, in, delay)
			if err != nil || target == nil {
				return doc, err
			}
		}
		input.Launch, send = &target.Launch, target.Send
		input.PromptWake = digest.PromptWakeDriver(s.root, target.Launch)
	}
	var outcome *ports.DeliveryOutcome
	if input.AllowSummary {
		outcome, err = digest.DeliverIdleChecklist(ctx, s.store, input, target)
	} else {
		outcome, err = digest.DeliverChecklist(ctx, s.store, input, send)
	}
	if outcome == nil {
		return doc, err
	}
	switch *outcome {
	case ports.DeliveryNotStarted:
		doc["state"] = "unavailable"
	case ports.DeliveryDelivered:
		doc["state"] = "delivered"
	default:
		doc["state"] = "uncertain"
	}
	return doc, err
}

// Native digest::flush permits a full checklist for a ready recipient that
// cannot report idle. On this path there is no managed launch fence to claim.
func (s *requestSession) prepareOrdinaryTmuxFlush(ctx context.Context, id core.IdentityID, delay time.Duration) (digest.SendIdle, error) {
	snapshot, err := s.readFlushTarget(ctx, id)
	if err != nil || !unmanagedTmuxDigestTarget(snapshot) {
		return nil, err
	}
	client, err := digestTmuxClient()
	if err != nil || client == nil {
		return nil, err
	}
	binding := snapshot.PriorBinding
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	probe, err := client.ProbeBinding(ctx, pane)
	if err != nil {
		return nil, nil
	}
	state, observed := core.EvaluateBinding(snapshot.Identity, binding, probe)
	if state != core.BindingActive || observed.Incarnation == nil || *observed.Incarnation != *binding.PaneIncarnation {
		return nil, nil
	}
	return func(ctx context.Context, text string) (ports.DeliveryOutcome, bool, error) {
		current, err := s.readFlushTarget(ctx, id)
		if err != nil || !unmanagedTmuxDigestTarget(current) || current.Identity != snapshot.Identity ||
			!reflect.DeepEqual(current.PriorBinding, binding) {
			return ports.DeliveryNotStarted, false, err
		}
		outcome, _, err := delivery.GuardedPaste(ctx, *client, client.Process, s.root,
			delivery.PasteTarget{Identity: snapshot.Identity, Binding: binding, Pane: pane},
			ports.DeliveryInput{Text: text, Submit: drivers.Enter(), BeforeSubmit: delay})
		return outcome, false, err
	}, nil
}

func unmanagedTmuxDigestTarget(snapshot *core.ResumeSnapshot) bool {
	return snapshot != nil && snapshot.PriorBinding != nil && snapshot.PriorBinding.Server.Host == "tmux" &&
		snapshot.Selected == nil && digest.CanSendKeylessChecklist(snapshot.PriorBinding, snapshot.PreferredDriver)
}

func (s *requestSession) readFlushTarget(ctx context.Context, id core.IdentityID) (*core.ResumeSnapshot, error) {
	var snapshot *core.ResumeSnapshot
	err := s.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		snapshot, err = tx.Bindings().ReadResume(id)
		return err
	})
	return snapshot, err
}

// prepareIdle serves claim and wake.step, which native runs with no delay.
func (s *requestSession) prepareIdle(ctx context.Context, id core.IdentityID) (*digest.PreparedDelivery, error) {
	if target, handled, err := s.prepareNonTmuxIdle(ctx, id, 0); handled || err != nil {
		return target, err
	}
	client, err := digestTmuxClient()
	if err != nil || client == nil {
		return nil, err
	}
	return digest.TmuxLaunchGuard(s.root, *client, s.store.DigestIdleBinding, 0).Prepare(ctx, id)
}

// A member on the built-in or an approved external host is proved idle and
// sent its checklist through that host, as named check does.
func (s *requestSession) prepareIdleFlush(ctx context.Context, id core.IdentityID, delay time.Duration) (*digest.PreparedDelivery, error) {
	if target, handled, err := s.prepareNonTmuxIdle(ctx, id, delay); handled || err != nil {
		return target, err
	}
	client, err := digestTmuxClient()
	if err != nil || client == nil {
		return nil, err
	}
	return digest.TmuxIdleLaunchGuard(s.root, *client, s.store.DigestIdleBinding, s.readFlushTarget, delay).Prepare(ctx, id)
}

// prepareFirstTurn serves a resumed Codex before its first turn. Codex sends
// its first hook with that turn, so it cannot report idle. The start that TMT
// admitted and an empty input line on its screen stand in for the report; a
// dialog, a draft, a running turn or an unknown screen keeps the messages.
// The guard reads both again directly before it sends.
func (s *requestSession) prepareFirstTurn(ctx context.Context, id core.IdentityID, delay time.Duration) (*digest.PreparedDelivery, error) {
	first, err := s.store.DigestFirstTurnBinding(ctx, id)
	if err != nil || first == nil {
		return nil, err
	}
	var client *tmux.Client
	if first.Expected.Server.Host == "tmux" {
		if client, err = digestTmuxClient(); err != nil || client == nil {
			return nil, err
		}
	}
	read := func(ctx context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
		launch, err := s.store.DigestFirstTurnBinding(ctx, id)
		if err != nil || !reflect.DeepEqual(launch, first) {
			return nil, err
		}
		// A screen that cannot be read proves nothing.
		text, err := s.memberScreen(ctx, client, launch.Expected)
		if err != nil || (codex.Driver{}).Classify(ports.Screen{Text: text}) != ports.DriverIdle {
			return nil, ctx.Err()
		}
		return launch, nil
	}
	if client != nil {
		return digest.TmuxIdleLaunchGuard(s.root, *client, read, s.readFlushTarget, delay).Prepare(ctx, id)
	}
	readTarget := func(ctx context.Context) (*core.ResumeSnapshot, error) { return s.readFlushTarget(ctx, id) }
	target, err := readTarget(ctx)
	if err != nil || target == nil {
		return nil, err
	}
	return digest.NonTmuxLaunchGuard(s.root, target.Identity, read, readTarget, "", delay).Prepare(ctx, id)
}

func (s *requestSession) memberScreen(ctx context.Context, client *tmux.Client, b core.Binding) (string, error) {
	switch b.Server.Host {
	case "tmux":
		screen, err := client.Capture(ctx, ports.PaneRef{Server: b.Server.Socket, PaneID: b.PaneID}, ports.CaptureOpts{})
		return screen.Text, err
	case core.BuiltinHost:
		return pty.CapturePane(ctx, b.Server.Socket, b.PaneID, 0)
	default:
		return host.CaptureExternalPane(ctx, s.root, process.Runner{}, b.Server, b.PaneID, 0)
	}
}

// prepareNonTmuxIdle serves a member on the built-in or an approved external
// host through the host guard named check uses. It returns (nil, false, nil)
// for a tmux or unbound identity.
func (s *requestSession) prepareNonTmuxIdle(ctx context.Context, id core.IdentityID, delay time.Duration) (*digest.PreparedDelivery, bool, error) {
	snapshot, err := s.readFlushTarget(ctx, id)
	if err != nil {
		return nil, false, err
	}
	if snapshot == nil || snapshot.PriorBinding == nil || snapshot.PriorBinding.Server.Host == "tmux" {
		return nil, false, nil
	}
	binding := *snapshot.PriorBinding
	read := func(ctx context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
		launch, err := s.store.DigestIdleBinding(ctx, id)
		if err != nil || launch == nil || !reflect.DeepEqual(launch.Expected, binding) {
			return nil, err
		}
		return launch, nil
	}
	readTarget := func(ctx context.Context) (*core.ResumeSnapshot, error) { return s.readFlushTarget(ctx, id) }
	target, err := digest.NonTmuxLaunchGuard(s.root, snapshot.Identity, read, readTarget, "", delay).Prepare(ctx, id)
	return target, true, err
}

func (s *requestSession) prepareLive(ctx context.Context, in flushInput, delay time.Duration) (*digest.PreparedDelivery, error) {
	client, err := digestTmuxClient()
	if err != nil || client == nil {
		return nil, err
	}
	read := func(ctx context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
		launch, err := s.store.DigestLiveBinding(ctx, id)
		if err != nil || launch == nil {
			return nil, err
		}
		if launch.Driver == core.DriverGemini {
			b := &launch.Expected
			if b.Server.Host != "tmux" {
				return nil, nil
			}
			screen, err := client.Capture(ctx, ports.PaneRef{Server: b.Server.Socket, PaneID: b.PaneID}, ports.CaptureOpts{})
			if err != nil || (gemini.Driver{}).Classify(screen) != ports.DriverIdle {
				return nil, err
			}
		} else if !in.WhenBusy {
			return nil, nil
		}
		return launch, nil
	}
	return digest.TmuxLaunchGuard(s.root, *client, read, delay).Prepare(ctx, in.IdentityID)
}

func digestTmuxClient() (*tmux.Client, error) {
	path, err := exec.LookPath("tmux")
	if errors.Is(err, exec.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &tmux.Client{Path: path, Process: process.Runner{}}, nil
}
