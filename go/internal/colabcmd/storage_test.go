package colabcmd

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
)

func TestStorageReportReadsExistingSpace(t *testing.T) {
	c, run := testLocalCommand(t)
	if err := c.local(t.Context(), []string{"storage"}); err == nil {
		t.Fatal("accepted absent space")
	}
	if entries, err := os.ReadDir(c.root); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	id := run("page", "create", "--title", "Local", "--no-open")["pageId"].(string)
	archived := run("page", "create", "--title", "Archived", "--no-open")["pageId"].(string)
	deleted := run("page", "create", "--title", "Deleted", "--no-open")["pageId"].(string)
	run("archive", archived)
	run("delete", deleted, "--yes")
	before := run("page", "read", id)
	check := func() {
		t.Helper()
		report := run("storage")
		info, err := os.Stat(filepath.Join(c.root, "colab", "space.db"))
		if err != nil {
			t.Fatal(err)
		}
		rows := report["pages"].([]any)
		if report["version"] != float64(1) || report["space"] != before["spaceId"] || report["dbBytes"] != float64(info.Size()) || report["dbFreeBytes"].(float64) < 0 || len(rows) != 2 {
			t.Fatal(report)
		}
		for _, v := range rows {
			row := v.(object)
			if row["attachmentsBytes"] != nil || row["totalBytes"] != nil || row["unusedAttachmentBytes"] != nil || row["freeable"].(object)["files"] != float64(0) {
				t.Fatal(row)
			}
			switch row["pageId"] {
			case id:
				if row["title"] != "Local" || row["contentBytes"].(float64) <= 0 || row["skipped"] != "shared-history" {
					t.Fatal(row)
				}
			case archived:
				if row["title"] != nil || row["skipped"] != "archived" {
					t.Fatal(row)
				}
			default:
				t.Fatal(row)
			}
		}
	}
	check()
	serveLocalCommand(t, c)
	check()
	after := run("page", "read", id)
	if !reflect.DeepEqual(before["membershipHead"], after["membershipHead"]) || before["revision"] != after["revision"] {
		t.Fatal("storage changed page")
	}
	c.json = false
	var out bytes.Buffer
	c.out = &out
	if err := c.local(t.Context(), []string{"storage"}); err != nil || !strings.Contains(out.String(), "Local") || !strings.Contains(out.String(), "—") || !strings.Contains(out.String(), archived) {
		t.Fatal(err, out.String())
	}
}

func TestStorageCleanup(t *testing.T) {
	for _, mode := range []string{"offline", "served"} {
		t.Run(mode, func(t *testing.T) {
			c, run := testLocalCommand(t)
			shared := run("page", "create", "--title", "Shared", "--no-open")["pageId"].(string)
			id := run("page", "create", "--title", "Before", "--no-open")["pageId"].(string)
			run("share", "history", id, "current")
			run("page", "title", id, "After")
			if mode == "served" {
				serveLocalCommand(t, c)
			}
			before := run("storage")["pages"]
			read := run("page", "read", id)
			preview := run("storage", "reclaim", "--dry-run")
			if preview["dryRun"] != true || preview["freed"].(object)["history"] != float64(0) || len(preview["pages"].([]any)) != 2 || !reflect.DeepEqual(before, run("storage")["pages"]) {
				t.Fatal(preview)
			}
			if got := run("page", "reclaim", shared); got["skipped"] != "shared-history" || got["skipDetail"] != sharedHistoryNote {
				t.Fatal(got)
			}
			report := run("storage", "reclaim")
			if report["dryRun"] != false || !reflect.DeepEqual(report["freeable"], preview["freeable"]) {
				t.Fatal(report)
			}
			size := func(rows any) float64 {
				for _, row := range rows.([]any) {
					r := row.(object)
					if r["pageId"] == id {
						return r["contentBytes"].(float64) + r["historyBytes"].(float64)
					}
				}
				t.Fatal("missing page")
				return 0
			}
			freed := size(before) - size(run("storage")["pages"])
			if freed <= 0 || report["freed"].(object)["history"] != freed {
				t.Fatal(freed, report)
			}
			if got := run("page", "reclaim", id); got["skipped"] != "no-tail" {
				t.Fatal(got)
			}
			after := run("page", "read", id)
			for _, key := range []string{"membershipHead", "source", "title"} {
				if read[key] == nil || !reflect.DeepEqual(read[key], after[key]) {
					t.Fatalf("%s: %v -> %v", key, read[key], after[key])
				}
			}
		})
	}
}

func TestStorageCleanupPartialResults(t *testing.T) {
	saved := int64(123)
	rows := []serve.CleanupPage{{Page: "first", Freed: serve.CleanupBytes{History: &saved}}}
	failure := func(err error) *spaceCleanup {
		t.Helper()
		var f *cleanupFailure
		if !errors.As(err, &f) {
			t.Fatal(err)
		}
		report := f.report.(*spaceCleanup)
		if report.Error.Code != "COLAB_UNAVAILABLE" || report.Error.Message != f.Error() {
			t.Fatal(report)
		}
		return report
	}
	_, err := spaceSummary(rows, false, io.ErrUnexpectedEOF)
	uncertain := failure(err)
	if uncertain.Freed.History != nil || uncertain.Before == nil || *uncertain.Before.History != saved || len(uncertain.Pages) != 1 {
		t.Fatal(uncertain)
	}
	partial := int64(45)
	rows = append(rows, serve.CleanupPage{Page: "second", Freed: serve.CleanupBytes{History: &partial}, Error: &serve.CleanupError{Code: "COLAB_UNAVAILABLE", Message: "partial combine"}})
	_, err = spaceSummary(rows, false, nil)
	known := failure(err)
	if known.Before != nil || *known.Freed.History != saved+partial || len(known.Pages) != 2 {
		t.Fatal(known)
	}
	rows[1].Freed.History = nil
	_, err = spaceSummary(rows, false, nil)
	if got := failure(err); got.Freed.History != nil || got.Before != nil {
		t.Fatal(got)
	}
}
