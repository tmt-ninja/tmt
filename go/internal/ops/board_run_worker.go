package ops

import (
	"sync"
	"sync/atomic"
)

// The run session's worker (standalone/worker.rs): its lane alone holds the
// session between Run and Keep; live output is coalesced so the loop sees
// one update per batch.

type runWorker struct {
	// session is touched only by the run lane's jobs.
	session *runSession
	// latest is the newest run's stop flag; Stop sets it from the loop.
	latest *atomic.Bool
}

type liveRunOutput struct {
	mu     sync.Mutex
	chunks []runOutputLine
	legacy bool
	queued bool
}

// update holds one piece; true when the loop must be told.
func (o *liveRunOutput) update(stderr bool, text string, legacy bool) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if legacy {
		o.legacy = true
	} else if last := len(o.chunks) - 1; last >= 0 && o.chunks[last].stderr == stderr {
		o.chunks[last].text += text
	} else {
		o.chunks = append(o.chunks, runOutputLine{text: text, stderr: stderr})
	}
	queued := o.queued
	o.queued = true
	return !queued
}

func (o *liveRunOutput) take() ([]runOutputLine, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	chunks, legacy := o.chunks, o.legacy
	o.chunks, o.legacy, o.queued = nil, false, false
	return chunks, legacy
}

// runJobs turns the queued session tasks into run-lane jobs; Stop acts at once.
func (a *boardApp) runJobs() []LaneJob {
	tasks := a.standalone.session
	a.standalone.session = nil
	if a.runWorker == nil {
		a.runWorker = &runWorker{}
	}
	worker := a.runWorker
	var jobs []LaneJob
	for _, task := range tasks {
		switch task.kind {
		case taskStop:
			if worker.latest != nil {
				worker.latest.Store(true)
			}
		case taskDiscard:
			jobs = append(jobs, LaneJob{work: func(*Core) func(*boardApp) {
				if worker.session != nil {
					worker.session.close()
					worker.session = nil
				}
				return nil
			}})
		case taskKeep:
			runID := task.runID
			jobs = append(jobs, LaneJob{work: func(*Core) func(*boardApp) {
				var result *Object
				err := newError("API_UNAVAILABLE", "The result session has closed.")
				if worker.session != nil {
					if result, err = worker.session.keep(runID); err == nil {
						worker.session.close()
						worker.session = nil
					}
				}
				return func(a *boardApp) { a.standaloneKept(result, err) }
			}})
		case taskRun:
			stopped := &atomic.Bool{}
			// A queued run keeps its flag when the next one is submitted.
			worker.latest = stopped
			run, request := task.run, task.request
			jobs = append(jobs, LaneJob{stream: func(core *Core, emit func(func(*boardApp))) func(*boardApp) {
				if worker.session != nil {
					worker.session.close()
					worker.session = nil
				}
				stop := func() bool { return stopped.Load() || core.stop != nil && core.stop() }
				output := &liveRunOutput{}
				session, err := core.runSession(stop)
				var result *Object
				if err == nil {
					result, err = session.run(request, stop, func(stderr bool, text string, legacy bool) {
						if output.update(stderr, text, legacy) {
							emit(func(a *boardApp) {
								chunks, legacy := output.take()
								a.standaloneOutput(run, chunks, legacy)
							})
						}
					})
					if err == nil && session.channel != nil {
						worker.session = session
					} else {
						session.close()
					}
				}
				return func(a *boardApp) {
					if chunks, legacy := output.take(); len(chunks) > 0 || legacy {
						a.standaloneOutput(run, chunks, legacy)
					}
					a.standaloneFinished(run, result, err)
				}
			}})
		}
	}
	return jobs
}
