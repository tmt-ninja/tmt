package serve

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/extobjects"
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
	// TakenOff have a record and are not on the list. An earlier version can name
	// them, or a browser is about to list them.
	TakenOff uint64 `json:"takenOff"`
	// Unused is what nothing that this computer can read names now. A file that
	// a browser is adding is here too: it is stored before anything names it.
	Unused uint64 `json:"unused"`
}

// countFiles compares what Remote stores for a page with what names a file
// there, and names row, which says the page. It reads through its own
// connection, on which SQLite refuses every write.
func (s *Server) countFiles(ctx context.Context, row *FileCounts) (*FileCount, string) {
	ctx, cancel := context.WithTimeout(ctx, storedFilesWithin)
	defer cancel()
	client, _ := s.objects.Current()
	if client == nil {
		return nil, "remote-away"
	}
	if s.owner.Away.Has(row.Page) {
		return nil, "shared-online"
	}
	db, err := spacestore.Read(ctx, s.root)
	if err != nil {
		return nil, "unreadable"
	}
	defer db.Close()
	reader := &page.Owner{Key: s.owner.Key, Store: db, Decoder: s.owner.Decoder}
	policy := func(ctx context.Context, id string) (objectchannel.Policy, error) {
		return deletedPolicy(ctx, reader, id)
	}
	return s.countStored(ctx, reader, row, func() (extobjects.Usage, error) { return client.Usage(ctx, row.Page, policy) })
}

func (s *Server) countStored(ctx context.Context, reader *page.Owner, row *FileCounts, usage func() (extobjects.Usage, error)) (*FileCount, string) {
	id := row.Page
	slots, err := s.slots()
	if err != nil {
		return nil, "unreadable"
	}
	attaching, err := slots.Watch(id)
	if err != nil {
		return nil, "unreadable"
	}

	defer attaching()
	before, err := usage()
	if err != nil {
		return nil, "remote-away"
	}
	v, err := reader.Stored(ctx, id)
	if err != nil {
		return nil, "unreadable"
	}
	if title, _ := object(v.Content)["meta"].(object)["title"].(string); title != "" {
		row.Title = &title
	}
	if v.OpenToReaders() {
		return nil, "public"
	}
	named, err := reader.NamedFiles(ctx, id, v)
	if err != nil {
		return nil, "unreadable"
	}
	after, err := usage()
	if err != nil {
		return nil, "remote-away"
	}
	// An attach of this computer is known for the whole time. The rest is for
	// other changes of the page, such as a message that a browser sends.
	now, err := reader.Store.Snapshot(ctx, reader.Key, id)
	if err != nil {
		return nil, "unreadable"
	}
	if attaching() || after != before || after.ActiveUploads > 0 || now.Revision != v.Revision {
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
	out := FileCounts{Page: req.Page}
	var reason string
	if out.Counts, reason = s.countFiles(ctx, &out); out.Counts == nil {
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
// serve, which alone reaches the stored files. The list of pages is read without
// decoding one, so a page that cannot be read costs only its own count, and
// without writing back newest text, as other local reads do.
func ReadStoredFiles(ctx context.Context, root string) (StoredFilesReport, error) {
	key, err := spacestore.ReadKeyring(root)
	if err != nil {
		return StoredFilesReport{}, err
	}
	defer key.Close()
	db, err := spacestore.Read(ctx, root)
	if err != nil {
		return StoredFilesReport{}, err
	}
	defer db.Close()
	if err = db.RequireCurrentSchema(ctx); err != nil {
		return StoredFilesReport{}, err
	}
	catalog, err := db.Catalog(ctx, key)
	if err != nil {
		return StoredFilesReport{}, err
	}
	report := StoredFilesReport{Version: 1, Space: catalog.Space, Pages: []FileCounts{}}
	for _, p := range catalog.Pages {
		row := FileCounts{Page: p.ID}
		if p.Title != "" {
			row.Title = &p.Title
		}
		report.Pages = append(report.Pages, row)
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
		if got.Title == nil {
			got.Title = row.Title
		}
		*row = got
	}
	return report, nil
}
