package serve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

type pageCounts struct {
	Active   int `json:"active"`
	Archived int `json:"archived"`
}

func countPage(counts map[string]pageCounts, kind string, archived bool) {
	n := counts[kind]
	if archived {
		n.Archived++
	} else {
		n.Active++
	}
	counts[kind] = n
}

// PageCheck is safe to share. No titles, paths, IDs, raw errors or page data.
type PageCheck struct {
	failed      []string
	revisions   string
	Pages       int                   `json:"pages"`
	Kinds       map[string]pageCounts `json:"kinds"`
	Failures    map[string]pageCounts `json:"failures"`
	Ready       bool                  `json:"ready"`
	Threads     int                   `json:"threads"`
	Attachments int                   `json:"attachments"`
	Versions    int                   `json:"verifiedVersions,omitempty"`
	ContentHash string                `json:"contentHash,omitempty"`
}

func (r *PageCheck) sameContent(other *PageCheck) bool {
	return r.Ready && other.Ready && r.Pages == other.Pages && r.ContentHash == other.ContentHash && r.Threads == other.Threads && r.Attachments == other.Attachments
}

// PageCheckError identifies the first failing page to the local owner. Only
// the aggregate report, never the identifier, is part of dry-run output.
type PageCheckError struct{ Report *PageCheck }

func (e *PageCheckError) Error() string {
	if len(e.Report.failed) == 0 {
		return "the space still has pending write-back"
	}
	return fmt.Sprintf("page %s cannot be verified: %v", e.Report.failed[0], e.Report.Failures)
}

// CheckPages never calls ReadLocal, which may settle pending typing by
// writing it back. The dry run must not even open pages.db or prepare its key.
func CheckPages(ctx context.Context, root, exe string) (_ *PageCheck, err error) {
	key, err := colabstore.ReadKeyring(root)
	if err != nil {
		return nil, err
	}
	defer key.Close()
	db, err := colabstore.Read(ctx, root)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err = db.RequireCurrentSchema(ctx); err != nil {
		return nil, err
	}
	dec, err := colabdecoder.NewOwner(exe)
	if err != nil {
		return nil, err
	}
	var report *PageCheck
	err = db.AtOneMoment(ctx, func() (err error) {
		report, err = inspectPages(ctx, &page.Owner{Key: key, Store: db, Decoder: dec}, nil, nil)
		return err
	})
	return report, err
}

func pageKind(v *page.View) string {
	if v == nil {
		return "unknown"
	}
	meta, _ := v.Content["meta"].(object)
	switch meta["pageType"] {
	case nil:
		return "html"
	case "blocks":
		return "blocks"
	case "shell":
		return "shell"
	default:
		return "other"
	}
}

func fingerprint(v *page.View) ([32]byte, error) {
	// JSON sorts map keys. Include all writer projections, including answers
	// and Chat. Revisions are checked separately from page content.
	raw, err := json.Marshal([]any{v.Content, v.Own})
	return sha256.Sum256(raw), err
}

// inspectPages checks the entire catalog, including archived pages. Only an
// offline move supplies a destination. Ordinary reads can fall back silently
// to space.db, so they cannot be used to prove a successful import.
func inspectPages(ctx context.Context, o *page.Owner, destination *pageowner.Set, progress func(int)) (*PageCheck, error) {
	catalog, err := o.Store.Catalog(ctx, o.Key)
	if err != nil {
		return nil, err
	}
	pending, err := o.Store.Unwritten(ctx)
	if err != nil {
		return nil, err
	}
	waiting := map[string]bool{}
	for _, id := range pending {
		waiting[id] = true
	}
	report := &PageCheck{Pages: len(catalog.Pages), Kinds: map[string]pageCounts{}, Failures: map[string]pageCounts{}}
	sum := sha256.New()
	revisions := sha256.New()
	for i, p := range catalog.Pages {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		v, reason, err := o.Check(ctx, p.ID)
		kind := pageKind(v)
		countPage(report.Kinds, kind, p.Archived)
		if errors.Is(err, colabstore.ErrInvalid) && reason == "snapshot" {
			reason = "invalid-store-value"
		}
		if waiting[p.ID] {
			reason = "pending-write-back"
		}
		if reason != "" {
			report.failed = append(report.failed, p.ID)
			if destination != nil {
				return nil, fmt.Errorf("page %s failed verification (%s)", p.ID, reason)
			}
			countPage(report.Failures, reason, p.Archived)
			continue
		}
		before, err := fingerprint(v)
		if err != nil {
			return nil, err
		}
		threads, attachments := len(v.Conversations().Threads), len(v.AttachmentCandidates())
		if destination != nil && kind == "blocks" {
			revision, err := v.ContentRevision()
			if err != nil {
				return nil, fmt.Errorf("page %s revision: %w", p.ID, err)
			}
			saved, versions, err := destination.Import(ctx, p.ID, pageowner.Content{Page: v.Content, Revision: revision}, time.Now())
			if err != nil {
				return nil, fmt.Errorf("page %s: %w", p.ID, err)
			}
			report.Versions += versions
			v.Content = saved
			after, err := fingerprint(v)
			if err != nil || after != before || threads != len(v.Conversations().Threads) || attachments != len(v.AttachmentCandidates()) {
				return nil, fmt.Errorf("page %s: %w", p.ID, pageowner.ErrDiffers)
			}
		}
		report.Threads += threads
		report.Attachments += attachments
		sum.Write([]byte(p.ID))
		sum.Write(before[:])
		fmt.Fprintln(revisions, p.ID, v.Revision)
		if progress != nil {
			progress(i + 1)
		}
	}
	report.Ready = len(report.Failures) == 0 && len(pending) == 0
	if report.Ready {
		report.ContentHash = hex.EncodeToString(sum.Sum(nil))
		report.revisions = hex.EncodeToString(revisions.Sum(nil))
	}
	return report, ctx.Err()
}
