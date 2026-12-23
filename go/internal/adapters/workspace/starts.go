package workspace

import (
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
	// startConfirmWithin bounds waiting for every started member together.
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
	// here says that a binding is for the place this restore started it in. A
	// new server hands out the pane IDs of the old one again.
	here func(core.Binding) bool
	// before is the agent recorded before the start, which is never the new one.
	before *core.ProcessIncarnation
	// ended says that the start command is over. Nil when the host cannot say.
	ended func() bool
	// answered marks a start that the host has already confirmed.
	answered bool
	// look tells where the reason can be read, and retry is the command that
	// starts the member again with one more flag.
	look  string
	retry func(flag string) string

	alive core.ProcessIncarnation
	since time.Time
}

// startResult is what was seen of one started member.
type startResult struct {
	Status, Message string
	Retry           *string // only for a start that failed
}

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
			return startEnded
		}
	}
	if m.ended != nil && m.ended() {
		return startEnded
	}
	return startPending
}

// confirmStarts reads each started member's own record until its agent has
// stayed alive in its new place, the start has ended, or the time is up. Each
// change is told once, so a person sees who is waited for.
func confirmStarts(ctx context.Context, root home.Root, started []startedMember, tell func(row int, message string)) map[int]startResult {
	results := make(map[int]startResult, len(started))
	if len(started) == 0 {
		return results
	}
	ctx, cancel := context.WithTimeout(ctx, startConfirmWithin)
	defer cancel()
	started = slices.Clone(started)
	observer := runtime.Observer{Process: process.Runner{}}
	settle := func(member startedMember, result startResult) {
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
				record := current[member.id]
				switch member.phase(ctx, observer, record.Binding, now) {
				case startRuns:
					settle(member, startResult{Status: "started", Message: "resumed"})
					continue
				case startEnded:
					settle(member, member.failure(record.Remembered))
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
		if len(started) == 0 || !pause(ctx, startConfirmPoll) {
			break
		}
	}
	for _, member := range started {
		message := "still starting (not seen running yet; check tmt ls)"
		if waiting[member.row] {
			message = "still starting (its old agent has not ended yet, so do not start it again; check tmt ls)"
		}
		settle(member, startResult{Status: "unconfirmed", Message: message})
	}
	return results
}

func (m startedMember) failure(remembered *core.ResumeSession) startResult {
	why, flag := "it did not start", ""
	if m.answered || !m.since.IsZero() {
		why = "it did not stay running"
	}
	instead := ""
	if remembered != nil && remembered.StaleAtMs != nil {
		// A busy computer can cause this too, so the conversation comes first.
		why, flag = "its conversation could not be opened", "--retry"
		instead = "; if that fails too, " + m.retry("--new") + " starts a new conversation"
	}
	retry := m.retry(flag)
	return startResult{Status: "failed", Message: "failed (" + why + "; " + m.look + "; " + retry + instead + ")", Retry: &retry}
}
