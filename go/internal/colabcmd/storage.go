package colabcmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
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

func storageTitle(u *colabstore.Usage) string {
	if u.Title == nil {
		return u.Page
	}
	return clistyle.Escape(*u.Title)
}

func (c *command) storage(ctx context.Context, args []string) error {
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
		wait := *row.RemoveAt - now
		when := "just now"
		switch {
		case wait >= 2*86400000:
			when = fmt.Sprintf("in %d days", wait/86400000)
		case wait >= 86400000:
			when = "in 1 day"
		case wait >= 3600000:
			when = fmt.Sprintf("in %d h", wait/3600000)
		case wait >= 60000:
			when = fmt.Sprintf("in %d min", wait/60000)
		case wait > 0:
			when = "in less than a minute"
		}
		if _, err = fmt.Fprintf(c.out, "%s: %s not in use, removed %s\n", storageTitle(row), storageSize(*row.Unused), when); err != nil {
			return err
		}
	}
	return nil
}
