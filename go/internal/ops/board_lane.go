package ops

import (
	"strings"
	"time"
	"unicode/utf8"
)

// The action lane (board/lane.rs): a key or click that needs Core never
// waits on it. The loop takes the board's LaneJobs, internal/ops/run runs
// them one at a time in the order taken, and the loop applies each
// BoardEvent that comes back. A job's work holds only values it was given;
// only its BoardEvent touches the board, on the loop.

// LaneJob is one unit of Core work the lane runs off the loop.
type LaneJob struct {
	// progress is the placeholder notice while it runs; empty for quiet work.
	progress string
	work     func(core *Core) func(a *boardApp)
	// stream is work that hands the loop updates while it runs.
	stream func(core *Core, emit func(func(a *boardApp))) func(a *boardApp)
	// result is work that decides whether its completion needs a frame.
	// Even a bookkeeping-only completion must apply on the loop.
	result func(core *Core) BoardEvent
	// slot names selection-driven work where only the latest counts: a
	// newer job of the same slot replaces a queued one and stops a running
	// one, whose result is never applied (#7784).
	slot string
	// aside is a job that waits for long: it runs next to the others, which do
	// not wait for it, and holds nothing back on the board.
	aside bool
}

// AsideJob is a job that runs next to the lane's order.
func AsideJob(work func(core *Core) BoardEvent) LaneJob { return LaneJob{aside: true, result: work} }

// Aside reports a job that runs next to the lane's order.
func (j LaneJob) Aside() bool { return j.aside }

// Slot is the job's latest-wins slot; empty for ordinary work.
func (j LaneJob) Slot() string { return j.slot }

// selectedSlot is the selected conversation's reads.
const selectedSlot = "selected"

// Progress is the notice shown while the job runs; empty for quiet work.
func (j LaneJob) Progress() string { return j.progress }

// Run does the job's Core work; the result is applied on the loop.
func (j LaneJob) Run(core *Core) BoardEvent { return j.RunEmitting(core, func(BoardEvent) {}) }

// RunEmitting is Run for a lane that delivers a streaming job's updates.
func (j LaneJob) RunEmitting(core *Core, emit func(BoardEvent)) BoardEvent {
	switch {
	case j.stream != nil:
		return BoardEvent{apply: j.stream(core, func(apply func(*boardApp)) { emit(BoardEvent{apply: apply}) })}
	case j.result != nil:
		return j.result(core)
	case j.work == nil:
		return BoardEvent{}
	}
	return BoardEvent{apply: j.work(core)}
}

// BoardEvent is a finished job's result for the loop. An unchanged event
// still applies but needs no frame.
type BoardEvent struct {
	apply     func(a *boardApp)
	unchanged bool
}

// submit queues a job for the loop to hand to the lane.
func (a *boardApp) submit(progress string, work func(core *Core) func(a *boardApp)) {
	a.jobs = append(a.jobs, LaneJob{progress: progress, work: work})
}

// TakeJobs is every job due, in order: what the person asked for, then
// what the board offers on its own (a terminal list when it is due).
func (a *boardApp) TakeJobs() []LaneJob {
	a.offerTerminals()
	a.offerOfflineResume()
	a.offerStartedBeside()
	a.offerWorkRead()
	a.offerSkillsRead()
	a.offerLocalUnread()
	a.recallReads()
	if job, ok := a.unread.writer.offer(time.Now()); ok {
		a.jobs = append(a.jobs, job)
	}
	jobs := a.track(a.jobs)
	a.jobs = nil
	return jobs
}

// track counts each job in flight until its result is applied, which a
// reload waits for (lane.rs in_flight). The loop paints a job's progress while
// the person waits on it, and the job's end takes it away: its result may show
// somewhere else, such as in an open form.
func (a *boardApp) track(jobs []LaneJob) []LaneJob {
	for i, job := range jobs {
		var progress *boardNotice
		if job.progress != "" {
			progress = &boardNotice{text: job.progress}
			a.notice = progress
		}
		work := job.work
		if work == nil {
			continue
		}
		a.inFlight++
		jobs[i].work = func(core *Core) func(a *boardApp) {
			apply := work(core)
			return func(a *boardApp) {
				a.inFlight = max(a.inFlight-1, 0)
				if progress != nil && a.notice == progress {
					a.notice = nil
				}
				if apply != nil {
					apply(a)
				}
				// A public Talk run that finished while this job was in
				// flight queued its result; send it once the board is idle.
				if a.inFlight == 0 && a.standalone.resultSend == resultQueued {
					a.dispatchQueuedRunResult()
					a.syncTalkRunCard()
				}
			}
		}
	}
	return jobs
}

// Apply applies a finished job on the loop.
func (a *boardApp) Apply(event BoardEvent) {
	if event.apply != nil {
		event.apply(a)
	}
}

type copyFeedback int

const (
	copyDestination copyFeedback = iota
	copySelection
	copyRunOutput
)

// copyJob sends the text through copyText on the action lane.
func (a *boardApp) copyJob(text string, feedback copyFeedback) {
	a.copyThen(text, feedback, nil)
}

func (a *boardApp) copyThen(text string, feedback copyFeedback, success func(*boardApp)) {
	program := a.clipboard
	page := a.standalone.page
	a.submit("Copying…", func(*Core) func(a *boardApp) {
		copied, err := copyText(text, program, tmuxSocket())
		return func(a *boardApp) {
			switch {
			case err == nil && feedback == copySelection:
				a.notice = &boardNotice{text: "⧉ Copied " + itoa(utf8.RuneCountInString(text)) + " characters"}
			case err == nil:
				a.notice = &boardNotice{text: copied.describe()}
			case feedback == copySelection && !strings.HasPrefix(err.Error(), "Copy failed: "):
				a.notice = &boardNotice{text: "Could not copy: " + err.Error(), failed: true}
			default:
				a.notice = &boardNotice{text: err.Error(), failed: true}
			}
			if feedback == copyRunOutput && a.standalone.page == page && a.standalone.shown {
				if err == nil {
					page.copiedUntil = a.nowMS + copyFlashMS
				} else {
					a.standalone.notice = &a.notice.text
				}
			}
			if err == nil && success != nil {
				success(a)
			}
		}
	})
}
