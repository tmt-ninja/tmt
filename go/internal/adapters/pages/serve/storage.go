package serve

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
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
	report := cleanupEstimate(usage, *req.DryRun)
	if !*req.DryRun {
		s.combineStorage(ctx, usage, v, &report, until)
		s.owner.Store.ReclaimFreePages(ctx)
	}
	status := 200
	if report.Error != nil {
		status = 503
	}
	respond(w, status, report)
	return nil
}

type CleanupBytes struct {
	Files   int64  `json:"files"`
	History *int64 `json:"history"`
}

type CleanupError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type CleanupPage struct {
	DryRun   bool             `json:"dryRun"`
	Error    *CleanupError    `json:"error,omitempty"`
	Freeable map[string]int64 `json:"freeable"`
	Freed    CleanupBytes     `json:"freed"`
	Kept     []string         `json:"kept"`
	Page     string           `json:"page"`
	Skipped  *string          `json:"skipped"`
	Version  int              `json:"version"`
}

func cleanupEstimate(usage *colabstore.Usage, dry bool) CleanupPage {
	return CleanupPage{Version: 1, Page: usage.Page, DryRun: dry, Freeable: usage.Freeable, Freed: CleanupBytes{History: new(int64)}, Kept: []string{"comments", "threads", "archive"}, Skipped: usage.Skipped}
}

func (s *Server) combineStorage(ctx context.Context, usage *colabstore.Usage, v *page.View, report *CleanupPage, until time.Time) {
	if usage.Skipped == nil {
		// Never discard history here. Merge only admitted owner streams and
		// announce each durable pair just like the explicit compact operation.
		// notifyCheckpoint reads the page sockets under the hub, as the
		// explicit compact routes hold it.
		combine, cancel := context.WithDeadline(ctx, until)
		s.hub.Lock()
		combined, combineErr := s.compactPage(combine, v)
		s.hub.Unlock()
		cancel()
		if combineErr != nil {
			report.Error = &CleanupError{Code: "COLAB_UNAVAILABLE", Message: "Cleanup stopped before all streams could be processed."}
		} else if combined["compacted"] != true {
			reason := "not-combined"
			report.Skipped = &reason
			if combined["skipped"] == "nothing-to-combine" {
				reason = "no-tail"
			}
		}
		// The combine may have committed a prefix. Measure again even on error,
		// without treating a failed measurement as a zero saving.
		after, measureErr := s.owner.Store.Usage(ctx, s.owner.Key, usage.Page)
		if measureErr != nil {
			report.Freed.History = nil
			if combineErr == nil {
				report.Error = &CleanupError{Code: "COLAB_UNAVAILABLE", Message: "Cleanup completed, but its freed bytes could not be measured."}
			}
		} else {
			*report.Freed.History = max(usage.Content+usage.History-after.Content-after.History, 0)
		}
		if report.Error != nil {
			s.disconnect(usage.Page)
		}
	}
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
		space, pages, err := storagePages(ctx, o)
		if err != nil {
			return err
		}
		report.Space, report.Pages = space, pages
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
	nameUsage(u, v)
	return u, v, nil
}

func nameUsage(u *colabstore.Usage, v *page.View) {
	meta, _ := v.Content["meta"].(object)
	title, _ := meta["title"].(string)
	u.Title = &title
}

// storagePages measures every page as the space was at one moment.
func storagePages(ctx context.Context, o *page.Owner) (string, []*colabstore.Usage, error) {
	var space string
	pages := []*colabstore.Usage{}
	snapshots := []*colabstore.PageSnapshot{}
	err := o.Store.Consistent(ctx, o.Key, func(r *colabstore.Reading) error {
		catalog, err := r.Catalog(ctx)
		if err != nil {
			return err
		}
		space = catalog.Space
		for _, p := range catalog.Pages {
			u, snapshot, err := r.Usage(ctx, p.ID)
			if err != nil {
				return err
			}
			pages, snapshots = append(pages, u), append(snapshots, snapshot)
		}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	// Decoding names each page. An archived page is not decoded.
	for i, u := range pages {
		if u.Skipped != nil && *u.Skipped == "archived" {
			continue
		}
		v, err := o.Fold(ctx, snapshots[i])
		if err != nil {
			return "", nil, err
		}
		nameUsage(u, v)
	}
	return space, pages, nil
}

// EstimateCleanup says what Cleanup would free, from one state of the space.
// It changes nothing, so it needs no writer.
func EstimateCleanup(ctx context.Context, root, exe string) ([]CleanupPage, error) {
	pages := []CleanupPage{}
	err := ReadLocal(ctx, root, exe, func(o *page.Owner) error {
		_, usage, err := storagePages(ctx, o)
		if err != nil {
			return err
		}
		for _, u := range usage {
			pages = append(pages, cleanupEstimate(u, true))
		}
		return nil
	})
	return pages, err
}

// Cleanup uses one writer for the entire batch. It never repeats a request
// after an uncertain socket outcome. A failed page with a known outcome
// remains in the returned prefix.
func Cleanup(ctx context.Context, root, exe string, ids []string) ([]CleanupPage, error) {
	pages := make([]CleanupPage, 0, len(ids))
	s, err := openOwner(ctx, root, exe, false)
	if err == nil {
		defer s.release()
		for _, id := range ids {
			u, v, err := storagePage(ctx, s.owner, id)
			if err != nil {
				return pages, err
			}
			item := cleanupEstimate(u, false)
			s.combineStorage(ctx, u, v, &item, time.Now().Add(4*colabdecoder.Deadline))
			pages = append(pages, item)
			if item.Error != nil {
				return pages, nil
			}
		}
		s.owner.Store.ReclaimFreePages(ctx)
		return pages, nil
	}
	if !errors.Is(err, colabstore.ErrAlreadyServing) {
		return pages, err
	}
	for _, id := range ids {
		body, err := json.Marshal(object{"version": 1, "page": id, "dryRun": false})
		if err != nil {
			return pages, err
		}
		code, raw, err := Post(ctx, root, local+"reclaim", body)
		if err != nil {
			return pages, err
		}
		var item CleanupPage
		if strict(raw, &item) != nil || !item.valid(code, id) {
			return pages, ErrUnavailable
		}
		pages = append(pages, item)
		if item.Error != nil {
			break
		}
	}
	return pages, nil
}

// valid checks a serve's reply to one page's cleanup.
func (p CleanupPage) valid(code int, id string) bool {
	if p.Page != id || p.Version != 1 || p.DryRun || !slices.Equal(p.Kept, []string{"comments", "threads", "archive"}) {
		return false
	}
	estimate, ok := p.Freeable["history"]
	files, hasFiles := p.Freeable["files"]
	if !ok || estimate < 0 || !hasFiles || files != 0 || p.Freed.Files != 0 || p.Freed.History != nil && *p.Freed.History < 0 {
		return false
	}
	if p.Error != nil {
		return code == 503 && p.Error.Code == "COLAB_UNAVAILABLE"
	}
	return code == 200 && p.Freed.History != nil
}

// PreviewCleanup measures both estimates from one state of the space.
func PreviewCleanup(ctx context.Context, root, exe, id string, source *string) (CleanupPage, *page.HistoryPreview, error) {
	var r CleanupPage
	var preview *page.HistoryPreview
	err := ReadLocal(ctx, root, exe, func(o *page.Owner) error {
		writer, err := o.Key.LocalWriterID()
		if err != nil {
			return err
		}
		var u *colabstore.Usage
		var snapshot *colabstore.PageSnapshot
		var stored colabstore.StoredHistory
		err = o.Store.Consistent(ctx, o.Key, func(read *colabstore.Reading) error {
			if u, snapshot, err = read.Usage(ctx, id); err != nil {
				return err
			}
			stored, err = read.History(ctx, snapshot, writer)
			return err
		})
		if err != nil {
			return err
		}
		r = cleanupEstimate(u, true)
		v, err := o.Fold(ctx, snapshot)
		if err != nil {
			return err
		}
		preview, err = o.PreviewHistory(ctx, v, stored, source)
		return err
	})
	if err != nil {
		return CleanupPage{}, nil, err
	}
	return r, preview, nil
}
