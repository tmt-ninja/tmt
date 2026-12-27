package pagecmd

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

func storageSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	unit, suffix := 1024.0, " KiB"
	if n >= 1<<20 {
		unit, suffix = 1<<20, " MiB"
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/unit), ".0") + suffix
}

func storageTitle(u *spacestore.Usage) string {
	if u.Title == nil {
		return u.Page
	}
	return clistyle.Escape(*u.Title)
}

func retentionInterval(ms int64) string {
	switch {
	case ms >= 2*86400000:
		return fmt.Sprintf("%d days", ms/86400000)
	case ms >= 86400000:
		return "1 day"
	case ms >= 3600000:
		return fmt.Sprintf("%d h", ms/3600000)
	default:
		return "less than an hour"
	}
}

func lastEditText(at, now int64) string {
	d := now - at
	if d < 0 {
		d = -d
	}
	if d < 60000 {
		if at > now {
			return "in less than a minute"
		}
		return "just now"
	}
	interval := retentionInterval(d)
	if d < 3600000 {
		interval = fmt.Sprintf("%d min", d/60000)
	}
	if at > now {
		return "in " + interval
	}
	return interval + " ago"
}

func (c *command) storage(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "reclaim" || len(args) == 2 && args[0] == "reclaim" && args[1] == "--dry-run" {
		return c.cleanSpace(ctx, len(args) == 2)
	}
	if len(args) == 1 && args[0] == "files" {
		return c.storedFiles(ctx)
	}
	if len(args) != 0 {
		return errInputInvalid
	}
	report, err := serve.ReadStorage(ctx, c.root, c.exe)
	if err != nil {
		return err
	}
	if c.json {
		return c.print(report)
	}
	if _, err = fmt.Fprintf(c.out, "SPACE  %s   space.db %s (%s free inside, returned on next cleanup)\nPAGE                      CONTENT  HISTORY  FILES  FREEABLE\n", report.Space, storageSize(report.Bytes), storageSize(report.Free)); err != nil {
		return err
	}
	for _, row := range report.Pages {
		files := "—"
		if row.Attachments != nil {
			files = storageSize(*row.Attachments)
		}
		if _, err = fmt.Fprintf(c.out, "%-25s %8s %8s %8s %8s\n", storageTitle(row), storageSize(row.Content), storageSize(row.History), files, storageSize(row.Freeable["history"])); err != nil {
			return err
		}
	}
	now := time.Now().UnixMilli()
	for _, row := range report.Pages {
		if row.Unused == nil || *row.Unused == 0 || row.RemoveAt == nil {
			continue
		}
		when := lastEditText(*row.RemoveAt, min(*row.RemoveAt, now))
		if _, err = fmt.Fprintf(c.out, "%s: %s not in use, removed %s\n", storageTitle(row), storageSize(*row.Unused), when); err != nil {
			return err
		}
	}
	return nil
}

// notChecked says a page's reason in words.
var notChecked = map[string]string{
	"remote-away":   "Remote did not answer",
	"shared-online": "it is shared online",
	"public":        "people outside can open it",
	"unreadable":    "a part of it could not be read",
	"changing":      "a file was just arriving",
	"files-missing": "it names more files than are stored",
}

// storedFiles counts the stored files of each page. It removes nothing.
func (c *command) storedFiles(ctx context.Context) error {
	report, err := serve.ReadStoredFiles(ctx, c.root)
	if err != nil {
		return err
	}
	if c.json {
		return c.print(report)
	}
	_, err = fmt.Fprint(c.out, storedFilesText(report))
	return err
}

func storedFilesText(report serve.StoredFilesReport) string {
	var all serve.FileCount
	out := "PAGE                      STORED  IN USE  TAKEN OFF  UNUSED      SIZE  IN USE\n"
	unchecked := 0
	line := func(title string, n serve.FileCount) {
		out += fmt.Sprintf("%-25s %6d %7d %10d %7d %9s %7s\n", title, n.Stored, n.InUse, n.TakenOff, n.Unused, storageSize(int64(n.StoredBytes)), storageSize(int64(n.InUseBytes)))
	}
	for _, row := range report.Pages {
		title := row.Page
		if row.Title != nil {
			title = clistyle.Escape(*row.Title)
		}
		if n := row.Counts; n == nil {
			why := notChecked[*row.NotChecked]
			if why == "" {
				why = *row.NotChecked
			}
			out += fmt.Sprintf("%-25s not checked: %s\n", title, why)
			unchecked++
		} else if n.Stored > 0 {
			line(title, *n)
			all.Stored, all.StoredBytes = all.Stored+n.Stored, all.StoredBytes+n.StoredBytes
			all.InUse, all.InUseBytes = all.InUse+n.InUse, all.InUseBytes+n.InUseBytes
			all.TakenOff, all.Unused = all.TakenOff+n.TakenOff, all.Unused+n.Unused
		}
	}
	line("All checked pages", all)
	out += fmt.Sprintf("%d of %d pages were not checked. Nothing was removed.\nTaken off: once on the page; an earlier version can still show it. Unused: nothing here names it now. That can also be a file that a browser is still adding, so this is no list of what is safe to remove.\n", unchecked, len(report.Pages))
	return out
}

type cleanupFailure struct {
	report  any
	message string
}

func (e *cleanupFailure) Error() string { return e.message }

func measuredSize(n *int64) string {
	if n == nil {
		return "unknown"
	}
	return storageSize(*n)
}

func (c *command) cleanSpace(ctx context.Context, dry bool) error {
	var rows []serve.CleanupPage
	var err error
	if dry {
		// Nothing was begun, so a failed estimate is only its own error.
		if rows, err = serve.EstimateCleanup(ctx, c.root, c.exe); err != nil {
			return err
		}
	} else {
		var ids []string
		err = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
			catalog, err := o.Store.Catalog(ctx, o.Key)
			if err != nil {
				return err
			}
			for _, p := range catalog.Pages {
				ids = append(ids, p.ID)
			}
			return nil
		})
		if err != nil {
			return err
		}
		rows, err = serve.Cleanup(ctx, c.root, c.exe, ids)
	}
	report, err := spaceSummary(rows, dry, err)
	if err != nil {
		return err
	}
	if c.json {
		return c.print(report)
	}
	if dry {
		_, err = fmt.Fprintf(c.out, "would free %s across %d pages; nothing visible changes\n", storageSize(report.Freeable["history"]), len(rows))
	} else {
		_, err = fmt.Fprintf(c.out, "reclaimed %s across %d pages; pages unchanged\n", measuredSize(report.Freed.History), len(rows))
	}
	return err
}

type spaceCleanup struct {
	Version  int                 `json:"version"`
	DryRun   bool                `json:"dryRun"`
	Pages    []serve.CleanupPage `json:"pages"`
	Freeable map[string]int64    `json:"freeable"`
	Freed    serve.CleanupBytes  `json:"freed"`
	Before   *serve.CleanupBytes `json:"freedBeforeUnknown,omitempty"`
	Error    *serve.CleanupError `json:"error,omitempty"`
}

func spaceSummary(rows []serve.CleanupPage, dry bool, uncertain error) (*spaceCleanup, error) {
	var estimate int64
	freed := serve.CleanupBytes{History: new(int64)}
	for _, r := range rows {
		if r.Freeable["history"] > math.MaxInt64-estimate {
			return nil, spacestore.ErrInvalid
		}
		estimate += r.Freeable["history"]
		switch {
		case r.Freed.History == nil:
			freed.History = nil
		case freed.History != nil:
			if *r.Freed.History > math.MaxInt64-*freed.History {
				return nil, spacestore.ErrInvalid
			}
			*freed.History += *r.Freed.History
		}
	}
	report := &spaceCleanup{Version: 1, DryRun: dry, Pages: rows, Freeable: map[string]int64{"history": estimate, "files": 0}, Freed: freed}
	var msg string
	if uncertain != nil {
		report.Before = &freed
		report.Freed = serve.CleanupBytes{}
		msg = fmt.Sprintf("Cleanup stopped after %d completed pages (freed %s); the current page outcome is unknown: %v", len(rows), measuredSize(freed.History), uncertain)
	} else if len(rows) > 0 && rows[len(rows)-1].Error != nil {
		msg = fmt.Sprintf("Cleanup stopped after %d pages. Freed %s before the error. Pages are unchanged.", len(rows), measuredSize(freed.History))
	}
	if msg != "" {
		report.Error = &serve.CleanupError{Code: "COLAB_UNAVAILABLE", Message: msg}
		return nil, &cleanupFailure{report, msg}
	}
	return report, nil
}

const sharedHistoryNote = "Ordinary reclaim skips shared history. Automatic compaction can still remove replaced text and blocks deleted over seven days ago. Copies already received stay with their readers."

func (c *command) cleanPage(ctx context.Context, selector string) error {
	id, err := c.pageID(ctx, selector)
	if err != nil {
		return err
	}
	rows, err := serve.Cleanup(ctx, c.root, c.exe, []string{id})
	if err != nil {
		return err
	}
	return c.printCleanup(rows[0], nil)
}

func (c *command) printCleanup(r serve.CleanupPage, preview *page.HistoryPreview) error {
	var err error
	if r.Error != nil {
		msg := r.Error.Message
		if r.Freed.History != nil && *r.Freed.History > 0 {
			msg += " Freed " + measuredSize(r.Freed.History) + " before the error."
		}
		r.Error.Message = msg + " The page is unchanged."
		return &cleanupFailure{r, r.Error.Message}
	}
	var detail string
	if r.Skipped != nil && *r.Skipped == "shared-history" {
		detail = sharedHistoryNote
	}
	if c.json {
		return c.print(struct {
			serve.CleanupPage
			Detail  string               `json:"skipDetail,omitempty"`
			Preview *page.HistoryPreview `json:"historyPreview,omitempty"`
		}{r, detail, preview})
	}
	if r.Skipped != nil {
		if _, err = fmt.Fprintln(c.out, "skipped ", *r.Skipped); err == nil && detail != "" {
			_, err = fmt.Fprintln(c.out, detail)
		}
	} else if r.DryRun {
		_, err = fmt.Fprintf(c.out, "would free %s  page unchanged\n", storageSize(r.Freeable["history"]))
	} else {
		_, err = fmt.Fprintf(c.out, "reclaimed  %s  page unchanged\n", measuredSize(r.Freed.History))
	}
	if err != nil || preview == nil {
		return err
	}
	return c.printPreview(preview)
}

func (c *command) previewPage(ctx context.Context, selector string, args []string) error {
	var file string
	var dry bool
	for len(args) > 0 {
		switch {
		case args[0] == "--dry-run" && !dry:
			dry = true
		case args[0] == "--source" && file == "" && len(args) > 1 && args[1] != "" && !strings.HasPrefix(args[1], "--"):
			file = args[1]
			args = args[1:]
		case strings.HasPrefix(args[0], "--source=") && file == "" && args[0] != "--source=":
			file = strings.TrimPrefix(args[0], "--source=")
		default:
			return errInputInvalid
		}
		args = args[1:]
	}
	if !dry {
		return errInputInvalid
	}
	id, err := c.pageID(ctx, selector)
	if err != nil {
		return err
	}
	var source *string
	if file != "" {
		text, err := readSource(c.stdin, file)
		if err != nil {
			return err
		}
		source = &text
	}
	r, p, err := serve.PreviewCleanup(ctx, c.root, c.exe, id, source)
	if err != nil {
		return err
	}
	return c.printCleanup(r, p)
}

func (c *command) printPreview(p *page.HistoryPreview) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Stored page now: %d compressed bytes.\n", p.Before)
	if p.Blocked != nil {
		fmt.Fprintf(&b, "Preview unavailable: %s\n", *p.Blocked)
	} else {
		fmt.Fprintf(&b, "Candidate: %d compressed bytes, %d bytes of headroom.\n", *p.After, *p.Headroom)
		if p.Rewrites != nil {
			fmt.Fprintf(&b, "About %d whole rewrites of the current source at similar compression (estimate).\n", *p.Rewrites)
		}
		d := p.Discard
		fmt.Fprintf(&b, "Would discard %d content checkpoints (%d bytes) and %d content updates (%d bytes).\n", d.Checkpoints, d.CheckpointBytes, d.Updates, d.UpdateBytes)
		fmt.Fprintln(&b, "Existing sharing recipients affected: 0.")
		fmt.Fprintln(&b, p.Detail)
		fmt.Fprintln(&b, p.Loss)
	}
	_, err := fmt.Fprint(c.out, b.String())
	return err
}
