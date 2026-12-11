package ops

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
}

// Progress is the notice shown while the job runs; empty for quiet work.
func (j LaneJob) Progress() string { return j.progress }

// Run does the job's Core work; the result is applied on the loop.
func (j LaneJob) Run(core *Core) BoardEvent {
	if j.work == nil {
		return BoardEvent{}
	}
	return BoardEvent{apply: j.work(core)}
}

// BoardEvent is a finished job's result for the loop.
type BoardEvent struct{ apply func(a *boardApp) }

// submit queues a job for the loop to hand to the lane.
func (a *boardApp) submit(progress string, work func(core *Core) func(a *boardApp)) {
	a.jobs = append(a.jobs, LaneJob{progress: progress, work: work})
	if progress != "" {
		a.notice = &boardNotice{text: progress}
	}
}

// TakeJobs is every job due, in order: what the person asked for, then
// what the board offers on its own (a terminal list when it is due).
func (a *boardApp) TakeJobs() []LaneJob {
	a.offerTerminals()
	a.offerOfflineResume()
	jobs := a.jobs
	a.jobs = nil
	return jobs
}

// Apply applies a finished job on the loop.
func (a *boardApp) Apply(event BoardEvent) {
	if event.apply != nil {
		event.apply(a)
	}
}
