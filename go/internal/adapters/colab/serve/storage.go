package serve

import (
	"context"
	"net/http"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func (s *Server) storage(ctx context.Context, w http.ResponseWriter, body []byte, reclaim, private bool, device colabstore.DeviceContext) {
	// The combine budget includes waiting for the writer. Recheck admission
	// under the same lock that protects policy and the resulting cuts.
	until := time.Now().Add(4 * colabdecoder.Deadline)
	s.writer.Lock()
	defer s.writer.Unlock()
	if !private && (!device.Owner || s.owner.Store.AdmitDevice(ctx, s.owner.Key, device, colabmodel.SpaceScopePage, 0) != nil) {
		deny(w, 403)
		return
	}
	var req struct {
		Version int    `json:"version"`
		Page    string `json:"page"`
		DryRun  *bool  `json:"dryRun"`
	}
	req.DryRun = new(bool) // Omitted means false. An explicit null must never authorize a write.
	if strict(body, &req) != nil || req.DryRun == nil || req.Version != 1 || !colabmodel.ValidGeneratedID(req.Page) {
		deny(w, 400)
		return
	}
	usage, err := s.owner.Store.Usage(ctx, s.owner.Key, req.Page)
	if err != nil {
		result(w, nil, err)
		return
	}
	var v *page.View
	if usage.Skipped == nil || *usage.Skipped != "archived" {
		v, err = s.owner.Read(ctx, req.Page)
		if err != nil {
			result(w, nil, err)
			return
		}
		meta, _ := v.Content["meta"].(object)
		title, _ := meta["title"].(string)
		usage.Title = &title
	}
	if !reclaim {
		respond(w, 200, usage)
		return
	}
	freed := object{"history": int64(0), "files": 0}
	report := object{"version": 1, "page": req.Page, "dryRun": *req.DryRun, "freeable": usage.Freeable, "freed": freed, "kept": []string{"comments", "threads", "archive"}, "skipped": usage.Skipped}
	if *req.DryRun {
		respond(w, 200, report)
		return
	}
	status := 200
	if usage.Skipped == nil {
		// Never discard history here. Merge only admitted owner streams and
		// announce each durable pair just like the explicit compact operation.
		combine, cancel := context.WithDeadline(ctx, until)
		combined, combineErr := s.owner.CompactPage(combine, v, s.local, s.notifyCheckpoint)
		cancel()
		if combineErr != nil {
			report["error"] = object{"code": "COLAB_UNAVAILABLE", "message": "Cleanup stopped before all streams could be processed."}
		} else if combined["compacted"] != true {
			report["skipped"] = "not-combined"
			if combined["skipped"] == "nothing-to-combine" {
				report["skipped"] = "no-tail"
			}
		}
		// The combine may have committed a prefix. Measure again even on error,
		// without treating a failed measurement as a zero saving.
		after, measureErr := s.owner.Store.Usage(ctx, s.owner.Key, req.Page)
		if measureErr != nil {
			freed["history"] = nil
			if combineErr == nil {
				report["error"] = object{"code": "COLAB_UNAVAILABLE", "message": "Cleanup completed, but its freed bytes could not be measured."}
			}
		} else {
			freed["history"] = max(usage.Content+usage.History-after.Content-after.History, 0)
		}
		if report["error"] != nil {
			s.disconnect(req.Page)
			status = 503
		}
	}
	s.owner.Store.ReclaimFreePages(ctx)
	respond(w, status, report)
}
