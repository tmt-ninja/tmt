package serve

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func (s *Server) storage(ctx context.Context, w http.ResponseWriter, body []byte, reclaim, private bool, device colabstore.DeviceContext) {
	usage := s.storageLocked(ctx, w, body, reclaim, private, device)
	if usage != nil {
		s.addAttachmentUsage(ctx, usage)
		respond(w, 200, usage)
	}
}

func (s *Server) storageLocked(ctx context.Context, w http.ResponseWriter, body []byte, reclaim, private bool, device colabstore.DeviceContext) *colabstore.Usage {
	// The combine budget includes waiting for the writer. Recheck admission
	// under the same lock that protects policy and the resulting cuts.
	until := time.Now().Add(4 * colabdecoder.Deadline)
	s.writer.Lock()
	defer s.writer.Unlock()
	if !private && (!device.Owner || s.owner.Store.AdmitDevice(ctx, s.owner.Key, device, colabmodel.SpaceScopePage, 0) != nil) {
		deny(w, 403)
		return nil
	}
	var req struct {
		Version int    `json:"version"`
		Page    string `json:"page"`
		DryRun  *bool  `json:"dryRun"`
	}
	req.DryRun = new(bool) // Omitted means false. An explicit null must never authorize a write.
	if strict(body, &req) != nil || req.DryRun == nil || req.Version != 1 || !colabmodel.ValidGeneratedID(req.Page) {
		deny(w, 400)
		return nil
	}
	usage, v, err := storagePage(ctx, s.owner, req.Page)
	if err != nil {
		result(w, nil, err)
		return nil
	}
	if !reclaim {
		return usage
	}
	freed := object{"history": int64(0), "files": 0}
	report := object{"version": 1, "page": req.Page, "dryRun": *req.DryRun, "freeable": usage.Freeable, "freed": freed, "kept": []string{"comments", "threads", "archive"}, "skipped": usage.Skipped}
	if *req.DryRun {
		respond(w, 200, report)
		return nil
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
	return nil
}

// Optional Remote reads happen after the writer lock is released.
func (s *Server) addAttachmentUsage(ctx context.Context, u *colabstore.Usage) {
	client, _ := s.objects.Current()
	if client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if remote, err := client.Usage(ctx, u.Page, s.deletedPolicy); err == nil && remote.ChargedBytes <= math.MaxInt64 {
		bytes := int64(remote.ChargedBytes)
		u.Attachments = &bytes
		measureTotal(u)
	}
	if client.ListsObjects() {
		if bytes, since, err := s.owner.Store.UnusedAttachments(ctx, u.Page); err == nil {
			u.Unused = &bytes
			if since != nil {
				u.RemoveAt = objectchannel.RemovalTime(*since)
			}
		}
	}
}

type StorageReport struct {
	Version int                 `json:"version"`
	Space   string              `json:"space"`
	Bytes   int64               `json:"dbBytes"`
	Free    int64               `json:"dbFreeBytes"`
	Pages   []*colabstore.Usage `json:"pages"`
}

func ReadStorage(ctx context.Context, root, exe string) (StorageReport, error) {
	report := StorageReport{Version: 1, Pages: []*colabstore.Usage{}}
	err := ReadLocal(ctx, root, exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		report.Space = catalog.Space
		for _, p := range catalog.Pages {
			u, _, err := storagePage(ctx, o, p.ID)
			if err != nil {
				return err
			}
			report.Pages = append(report.Pages, u)
		}
		report.Bytes, report.Free, err = o.Store.DatabaseBytes(ctx)
		return err
	})
	if err != nil {
		return StorageReport{}, err
	}
	// A missing or slow owner never starts a service or turns unknown into zero.
	budget, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for _, u := range report.Pages {
		body, err := json.Marshal(object{"version": 1, "page": u.Page})
		if err != nil {
			return StorageReport{}, err
		}
		code, raw, err := Post(budget, root, local+"storage", body)
		if errors.Is(err, ErrNotServing) || budget.Err() != nil {
			break
		}
		var remote colabstore.Usage
		if err == nil && code == 200 && strict(raw, &remote) == nil && remote.Page == u.Page {
			u.Attachments, u.Unused, u.RemoveAt = remote.Attachments, remote.Unused, remote.RemoveAt
			measureTotal(u)
		}
	}
	return report, ctx.Err()
}

func measureTotal(u *colabstore.Usage) {
	if u.Attachments == nil {
		return
	}
	total := *u.Attachments
	for _, n := range []int64{u.Content, u.History, u.Comments} {
		if total < 0 || n < 0 || total > math.MaxInt64-n {
			return
		}
		total += n
	}
	u.Total = &total
}

func storagePage(ctx context.Context, o *page.Owner, id string) (*colabstore.Usage, *page.View, error) {
	u, err := o.Store.Usage(ctx, o.Key, id)
	if err != nil || u.Skipped != nil && *u.Skipped == "archived" {
		return u, nil, err
	}
	v, err := o.Read(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	meta, _ := v.Content["meta"].(object)
	title, _ := meta["title"].(string)
	u.Title = &title
	return u, v, nil
}
