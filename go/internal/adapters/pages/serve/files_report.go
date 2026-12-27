package serve

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

const (
	storedFilesPath   = local + "storage/files"
	storedFilesWithin = 20 * time.Second // of one page
)

// FileCounts are one page's stored files. NotChecked says why there is no
// count: a number would be a guess.
type FileCounts struct {
	Page       string     `json:"pageId"`
	Title      *string    `json:"title"`
	NotChecked *string    `json:"notChecked"`
	Counts     *FileCount `json:"files"`
}

// FileCount counts stored files. Its three parts add up to Stored.
type FileCount struct {
	Stored      uint64 `json:"stored"`
	StoredBytes uint64 `json:"storedBytes"`
	InUse       uint64 `json:"inUse"`
	InUseBytes  uint64 `json:"inUseBytes"`
	// TakenOff were on the page once. An earlier version can still name them.
	TakenOff uint64 `json:"takenOff"`
	// Unused is what nothing names that this computer can read.
	Unused uint64 `json:"unused"`
}

// countFiles compares what Remote stores for a page with what names a file
// there. It changes nothing.
func (s *Server) countFiles(ctx context.Context, id string) (*FileCount, string) {
	ctx, cancel := context.WithTimeout(ctx, storedFilesWithin)
	defer cancel()
	client, _ := s.objects.Current()
	if client == nil {
		return nil, "remote-away"
	}
	if s.owner.Away.Has(id) {
		return nil, "shared-online"
	}
	v, err := s.owner.Read(ctx, id)
	if err != nil {
		return nil, "unreadable"
	}
	if v.OpenToReaders() {
		return nil, "public"
	}
	before, err := client.Usage(ctx, id, s.deletedPolicy)
	if err != nil {
		return nil, "remote-away"
	}
	if before.Entries == 0 {
		return &FileCount{StoredBytes: before.ChargedBytes}, ""
	}
	named, err := s.owner.NamedFiles(ctx, id)
	if err != nil {
		return nil, "unreadable"
	}
	// A file that arrives is stored before anything names it.
	slots, err := s.slots()
	if err != nil {
		return nil, "unreadable"
	}
	pending, err := slots.Pending()
	if err != nil {
		return nil, "unreadable"
	}
	after, err := client.Usage(ctx, id, s.deletedPolicy)
	if err != nil {
		return nil, "remote-away"
	}
	if after != before || after.ActiveUploads > 0 || slices.ContainsFunc(pending, func(p objectchannel.Pending) bool { return p.Page == id }) {
		return nil, "changing"
	}
	c := &FileCount{Stored: uint64(after.Entries), StoredBytes: after.ChargedBytes, InUse: uint64(len(named.InUse))}
	if c.InUse > c.Stored {
		return nil, "files-missing"
	}
	for _, size := range named.InUse {
		c.InUseBytes += size
	}
	c.TakenOff = min(uint64(named.TakenOff), c.Stored-c.InUse)
	c.Unused = c.Stored - c.InUse - c.TakenOff
	return c, ""
}

func (s *Server) storedFiles(ctx context.Context, body []byte) (any, error) {
	var req struct {
		Version int    `json:"version"`
		Page    string `json:"page"`
	}
	if strict(body, &req) != nil || req.Version != 1 || !pagemodel.ValidGeneratedID(req.Page) {
		return nil, page.ErrInvalid
	}
	count, reason := s.countFiles(ctx, req.Page)
	out := FileCounts{Page: req.Page, Counts: count}
	if count == nil {
		out.NotChecked = &reason
	}
	return out, nil
}

// StoredFilesReport is the answer of `storage files`.
type StoredFilesReport struct {
	Version int          `json:"version"`
	Space   string       `json:"space"`
	Pages   []FileCounts `json:"pages"`
}

// ReadStoredFiles asks the running serve about each page in turn. It needs the
// serve, which alone reaches the stored files.
func ReadStoredFiles(ctx context.Context, root, exe string) (StoredFilesReport, error) {
	report := StoredFilesReport{Version: 1, Pages: []FileCounts{}}
	err := ReadLocal(ctx, root, exe, func(o *page.Owner) error {
		space, pages, err := storagePages(ctx, o)
		if err != nil {
			return err
		}
		report.Space = space
		for _, u := range pages {
			report.Pages = append(report.Pages, FileCounts{Page: u.Page, Title: u.Title})
		}
		return nil
	})
	if err != nil {
		return StoredFilesReport{}, err
	}
	for i := range report.Pages {
		row := &report.Pages[i]
		body, err := json.Marshal(object{"version": 1, "page": row.Page})
		if err != nil {
			return StoredFilesReport{}, err
		}
		code, raw, err := Post(ctx, root, storedFilesPath, body)
		if err != nil {
			return StoredFilesReport{}, err
		}
		var got FileCounts
		if code != 200 || strict(raw, &got) != nil || got.Page != row.Page || (got.Counts == nil) == (got.NotChecked == nil) {
			return StoredFilesReport{}, errors.New("The running page service gave no count. Restart it with `tmt page stop` and `tmt page serve --background`.")
		}
		row.Counts, row.NotChecked = got.Counts, got.NotChecked
	}
	return report, nil
}
