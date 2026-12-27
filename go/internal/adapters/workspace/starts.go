package workspace

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	// startConfirmWithin is how long nothing may change before the members that
	// have not been seen yet are given up. Each change begins it again, so a slow
	// computer that brings them back one by one gets the time it needs (#8948).
	startConfirmWithin = 30 * time.Second
	startConfirmPoll   = 200 * time.Millisecond
	// startSettle is how long an agent has to stay alive before it counts as
	// back: one whose conversation is missing runs for a moment and ends.
	startSettle = 3 * time.Second
)

// startedMember is one start that was asked for and whose result is still to
// be read. Asking is not a result: the agent may never run, or end at once.
type startedMember struct {
	row int
	id  core.IdentityID
	// name is what the start was asked for with.
	name string
	// here says that a binding is for the place this restore started it in. A
	// new server hands out the pane IDs of the old one again.
	here func(core.Binding) bool
	// before is the agent recorded before the start, which is never the new one.
	before *core.ProcessIncarnation
	// ended says that the start command is over. Nil when the host cannot say.
	ended func() bool
	// closing says that the agent is gone, but the command that started it is
	// not over: until then the place still counts as running, and the same
	// restore would leave the member there. Nil when nothing asks the place.
	closing func(context.Context, core.Binding) bool
	// answered marks a start that the host has already confirmed.
	answered bool
	// look tells where the reason can be read, and retry is the command that
	// starts the member again with one more flag.
	look  string
	retry func(flag string) string
	steps StartSteps

	alive core.ProcessIncarnation
	since time.Time
	gone  time.Time // when the agent was first seen to be gone
}

// startResult is what was seen of one started member.
type startResult struct {
	Status, Message string
	Retry           *string // only for a start that failed
	Steps           *StartSteps
}

// StartSteps are the times at which a restore saw each step of one start. An
// absent step was not seen, so the first absent one names where a start stands.
type StartSteps struct {
	PaneOpenedAtMs    uint64 `json:"paneOpenedAtMs,omitzero"`
	CommandSentAtMs   uint64 `json:"commandSentAtMs,omitzero"`
	LaunchBegunAtMs   uint64 `json:"launchBegunAtMs,omitzero"`
	AgentRecordedAtMs uint64 `json:"agentRecordedAtMs,omitzero"`
}

func stepTime(at time.Time) uint64 { return uint64(at.UnixMilli()) }

type startPhase uint8

const (
	startPending startPhase = iota
	startWaiting            // an older agent of this member has not ended yet
	startRuns
	startEnded
)

// phase reads one member's record against the live processes.
func (m *startedMember) phase(ctx context.Context, observer runtime.Observer, binding *core.Binding, now time.Time) startPhase {
	seen := m.answered || !m.since.IsZero()
	if binding != nil && binding.Session.Runtime != nil {
		agent := *binding.Session.Runtime
		state := runtime.Unknown
		if agent.PID <= 1<<31-1 {
			observed, _ := observer.Observe(ctx, int(agent.PID))
			state = observed.Match(runtime.Incarnation{PID: int(agent.PID), Start: agent.StartIdentity})
		}
		switch here := m.here(*binding) && (m.before == nil || *m.before != agent); {
		case !here && state == runtime.Alive:
			return startWaiting
		case here && state == runtime.Alive && binding.Session.RuntimeState == "running":
			if m.alive != agent || m.since.IsZero() {
				m.alive, m.since = agent, now
			}
			if now.Sub(m.since) >= startSettle {
				return startRuns
			}
			return startPending
		case here && seen && (state == runtime.Gone || binding.Session.RuntimeState == "ended"):
			if m.gone.IsZero() {
				m.gone = now
			}
			if m.closing != nil && now.Sub(m.gone) < startSettle && m.closing(ctx, *binding) {
				return startPending
			}
			return startEnded
		}
	}
	if m.ended != nil && m.ended() {
		return startEnded
	}
	return startPending
}

// confirmStarts reads each started member's own record until its agent has
// stayed alive in its new place, the start has ended, or nothing has changed
// for startConfirmWithin. Each change is told once, so a person sees who is
// waited for. When ctx ends, what is known by then is the result.
func confirmStarts(ctx context.Context, root home.Root, started []startedMember, tell func(row int, message string)) map[int]startResult {
	results := make(map[int]startResult, len(started))
	if len(started) == 0 {
		return results
	}
	asked := started
	started = slices.Clone(started)
	changed := time.Now()
	observer := runtime.Observer{Process: process.Runner{}}
	settle := func(member startedMember, result startResult) {
		result.Steps = &member.steps
		results[member.row] = result
		if tell != nil {
			tell(member.row, result.Message)
		}
	}
	waiting := make(map[int]bool)
	for {
		ids := make([]core.IdentityID, 0, len(started))
		for _, member := range started {
			ids = append(ids, member.id)
		}
		// A read that met a write is taken again with the next round.
		if records, err := storage.ReadWorkspacePreview(ctx, root, ids); err == nil {
			current := make(map[core.IdentityID]storage.WorkspaceIdentity, len(records))
			for _, record := range records {
				current[record.Identity.ID] = record
			}
			now, open := time.Now(), started[:0]
			for _, member := range started {
				record, seen, waited := current[member.id], member.since, waiting[member.row]
				phase := member.phase(ctx, observer, record.Binding, now)
				if member.steps.AgentRecordedAtMs == 0 && !member.since.IsZero() {
					member.steps.AgentRecordedAtMs = stepTime(member.since)
				}
				if phase == startRuns || phase == startEnded || member.since != seen || (phase == startWaiting) != waited {
					changed = now
				}
				switch phase {
				case startRuns:
					settle(member, startResult{Status: "started", Message: "resumed"})
					continue
				case startEnded:
					settle(member, member.failure(record.Remembered, startRefusal(root, member.name, member.steps.CommandSentAtMs)))
					continue
				case startWaiting:
					if !waiting[member.row] && tell != nil {
						tell(member.row, "waiting for its old agent to end")
					}
					waiting[member.row] = true
				default:
					waiting[member.row] = false
				}
				open = append(open, member)
			}
			started = open
		}
		if len(started) == 0 || time.Since(changed) >= startConfirmWithin || !pause(ctx, startConfirmPoll) {
			break
		}
	}
	launches := readLaunches(root, asked)
	for _, member := range asked {
		if result, settled := results[member.row]; settled {
			result.Steps.LaunchBegunAtMs = member.launchBegun(launches)
		}
	}
	for _, member := range started {
		launch := launches[member.id]
		member.steps.LaunchBegunAtMs = member.launchBegun(launches)
		message := "still starting (not seen running yet; check tmt ls)"
		switch {
		case waiting[member.row]:
			message = "still starting (its old agent has not ended yet, so do not start it again; check tmt ls)"
		case member.steps.LaunchBegunAtMs != 0 && launch.Pending && launcherLives(observer, launch.Owner):
			message = "still starting (its agent may run already, but is not recorded yet, so do not start it again; check tmt ls)"
		}
		settle(member, startResult{Status: "unconfirmed", Message: message})
	}
	return results
}

// readLaunches is what is known of the newest launch of each member. It is
// told only, so a store that cannot be read now leaves it out.
func readLaunches(root home.Root, members []startedMember) map[core.IdentityID]storage.LaunchBegun {
	ids := make([]core.IdentityID, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.id)
	}
	launches, _ := readSettled(context.Background(), func(ctx context.Context) (map[core.IdentityID]storage.LaunchBegun, error) {
		return storage.ReadLaunchesBegun(ctx, root, ids)
	})
	return launches
}

// launchBegun is 0 unless this start's own launch is recorded.
func (m startedMember) launchBegun(launches map[core.IdentityID]storage.LaunchBegun) uint64 {
	if launch, begun := launches[m.id]; begun && launch.BegunAtMs >= m.steps.CommandSentAtMs {
		return launch.BegunAtMs
	}
	return 0
}

func launcherLives(observer runtime.Observer, owner core.ProcessIncarnation) bool {
	if owner.PID == 0 || owner.PID > 1<<31-1 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), identityReadWithin)
	defer cancel()
	observed, err := observer.Observe(ctx, int(owner.PID))
	return err == nil && observed.Match(runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}) == runtime.Alive
}

// failure tells the reason that the start left, or else where to look for it.
func (m startedMember) failure(remembered *core.ResumeSession, reason string) startResult {
	why := "it did not start"
	if m.answered || !m.since.IsZero() {
		why = "it did not stay running"
	}
	if remembered != nil && remembered.StaleAtMs != nil {
		// A busy computer can cause this too. Resume tries the conversation again,
		// and offers a new one itself when the provider no longer has it.
		why = "its conversation could not be opened"
	}
	retry := m.retry("")
	return startResult{Status: "failed", Message: "failed (" + why + "; " + cmp.Or(reason, m.look) + "; " + retry + ")", Retry: &retry}
}
