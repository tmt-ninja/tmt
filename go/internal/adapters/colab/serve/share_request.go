//go:build colabshare

package serve

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
)

const (
	// shareWorkWithin bounds one start or stop, with all its rounds.
	shareWorkWithin = 5 * time.Minute
	// shareResultKept is for the request that asks again just after the end.
	shareResultKept = 15 * time.Second
)

// sharingRequest is applySharing for the panel. Its requests come through
// Remote, which ends each one after a while, and a page with large files takes
// longer to go out or to come home. So the serve does that by itself, to the
// end, also when nobody asks again. A request that does not see the end is told
// COLAB_SHARE_UNFINISHED; the same request again waits for the same work.
func (s *Server) sharingRequest(ctx context.Context, operation, id string, payload []byte) (object, error) {
	if operation != "share.start" && operation != "share.stop" {
		return s.applySharing(ctx, operation, id, payload)
	}
	job := s.shareJob(operation, id, string(payload))
	if job == nil {
		return nil, errOtherWork
	}
	wait := time.NewTimer(s.shareAnswer)
	defer wait.Stop()
	select {
	case <-job.done:
		s.forgetShareJob(id, job) // its end is told once
		return maps.Clone(job.out), job.err
	case <-wait.C:
	case <-ctx.Done():
	}
	return nil, errUnfinished
}

// shareJob is the work that a request asks for: what runs already or has just
// ended, or a new one. It is nil while the page has other work.
func (s *Server) shareJob(operation, id, payload string) *shareJob {
	w := &s.shareWork
	w.Lock()
	defer w.Unlock()
	if job := w.pages[id]; job != nil {
		same := job.operation == operation && job.payload == payload
		select {
		case <-job.done:
			if same && (job.err != nil || s.stillSo(operation, id)) {
				return job
			}
		default:
			if same {
				return job
			}
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), shareWorkWithin)
	job := &shareJob{operation: operation, payload: payload, cancel: cancel, done: make(chan struct{})}
	if w.pages == nil {
		w.pages = map[string]*shareJob{}
	}
	w.pages[id] = job
	w.running.Add(1)
	// The same timer-started worker as watchRelease.
	time.AfterFunc(0, func() {
		defer w.running.Done()
		defer cancel()
		for {
			job.out, job.err = s.applySharing(ctx, operation, id, []byte(payload))
			if !errors.Is(job.err, errUnfinished) || ctx.Err() != nil {
				break
			}
		}
		if view, ok := job.out["share"].(object); ok {
			delete(view, "working")
		}
		close(job.done)
		time.AfterFunc(shareResultKept, func() { s.forgetShareJob(id, job) })
	})
	return job
}

func (s *Server) forgetShareJob(id string, job *shareJob) {
	s.shareWork.Lock()
	defer s.shareWork.Unlock()
	if s.shareWork.pages[id] == job {
		delete(s.shareWork.pages, id)
	}
}

// stillSo: the command may have changed the page's sharing since.
func (s *Server) stillSo(operation, id string) bool {
	list, err := shares.Read(s.root)
	if err != nil {
		return false
	}
	_, err = list.Page(id)
	return (err == nil) == (operation == "share.start")
}

// sharingAtWork is "start" or "stop" while the serve is at it.
func (s *Server) sharingAtWork(id string) string {
	s.shareWork.Lock()
	defer s.shareWork.Unlock()
	job := s.shareWork.pages[id]
	if job == nil {
		return ""
	}
	select {
	case <-job.done:
		return ""
	default:
		return strings.TrimPrefix(job.operation, "share.")
	}
}
