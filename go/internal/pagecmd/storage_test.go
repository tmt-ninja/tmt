package pagecmd

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
)

func TestStorageReportReadsExistingSpace(t *testing.T) {
	c, run := testLocalCommand(t)
	if err := c.local(t.Context(), []string{"storage"}); err == nil {
		t.Fatal("accepted absent space")
	}
	if entries, err := os.ReadDir(c.root); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	id := run("create", "--title", "Local", "--no-open")["pageId"].(string)
	archived := run("create", "--title", "Archived", "--no-open")["pageId"].(string)
	deleted := run("create", "--title", "Deleted", "--no-open")["pageId"].(string)
	run("archive", archived)
	run("delete", deleted, "--yes")
	before := run("read", id)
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
	after := run("read", id)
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
			shared := run("create", "--title", "Shared", "--no-open")["pageId"].(string)
			id := run("create", "--title", "Before", "--no-open")["pageId"].(string)
			run("share", "history", id, "current")
			run("title", id, "After")
			if mode == "served" {
				serveLocalCommand(t, c)
			}
			before := run("storage")["pages"]
			read := run("read", id)
			preview := run("storage", "reclaim", "--dry-run")
			if preview["dryRun"] != true || preview["freed"].(object)["history"] != float64(0) || len(preview["pages"].([]any)) != 2 || !reflect.DeepEqual(before, run("storage")["pages"]) {
				t.Fatal(preview)
			}
			if got := run("reclaim", shared); got["skipped"] != "shared-history" || got["skipDetail"] != sharedHistoryNote {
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
			if got := run("reclaim", id); got["skipped"] != "no-tail" {
				t.Fatal(got)
			}
			after := run("read", id)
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

func TestPageReclaimPreview(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("<p>Keep this.</p>")
	id := run("create", "--html", "--reason", "Preview", "--layout", "column", "--title", "Preview", "--file", "-", "--no-open")["pageId"].(string)
	run("title", id, "Retained")
	run("share", "mode", id, "link", "--yes")
	before := run("read", id)
	usage := run("storage")["pages"]
	db := filepath.Join(c.root, "colab", "space.db")
	original, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	preview := run("reclaim", id, "--dry-run")
	p := preview["historyPreview"].(object)
	if preview["dryRun"] != true || p["blocked"] != nil || p["writeFits"] != nil || p["changesHistoryPolicy"] != false || p["affectedRecipients"] != float64(0) || p["estimatedWholeRewrites"] == nil || p["discard"].(object)["updates"].(float64) < 1 {
		t.Fatal(preview)
	}
	c.stdin = strings.NewReader("<p>Proposed rewrite.</p>")
	proposed := run("reclaim", id, "--source", "-", "--dry-run")["historyPreview"].(object)
	if proposed["writeFits"] != true || proposed["afterGzipBytes"] != p["afterGzipBytes"] {
		t.Fatal(proposed, p)
	}
	file := filepath.Join(t.TempDir(), "candidate.html")
	if err := os.WriteFile(file, []byte("<p>From file.</p>"), 0600); err != nil {
		t.Fatal(err)
	}
	var human bytes.Buffer
	cmd := command{root: c.root, exe: c.exe, core: c.core, out: &human}
	if err := cmd.local(t.Context(), []string{"reclaim", id, "--dry-run", "--source=" + file}); err != nil || !strings.Contains(human.String(), "The supplied source fits the candidate.") || !strings.Contains(human.String(), "Would discard") {
		t.Fatal(err, human.String())
	}
	if !reflect.DeepEqual(usage, run("storage")["pages"]) || !reflect.DeepEqual(before, run("read", id)) {
		t.Fatal("preview changed stored page")
	}
	if data, err := os.ReadFile(db); err != nil || !bytes.Equal(original, data) {
		t.Fatal("preview changed database", err)
	}
	actual := run("reclaim", id, "--discard-content-history", "--yes")
	if actual["beforeGzipBytes"] != p["beforeGzipBytes"] || actual["afterGzipBytes"] != p["afterGzipBytes"] {
		t.Fatal(actual, p)
	}
}

func TestPreviewBlockedAndInvalidInputs(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Blocks", "--no-open")["pageId"].(string)
	serveLocalCommand(t, c)
	for _, args := range [][]string{{"--source", "-"}, {"--dry-run", "--yes"}, {"--dry-run", "--discard-content-history", "--yes"}, {"--source", "--dry-run"}, {"--dry-run", "--dry-run"}} {
		if err := c.local(t.Context(), append([]string{"reclaim", id}, args...)); err == nil {
			t.Fatal(args)
		}
	}
	check := func(reason string) {
		t.Helper()
		p := run("reclaim", id, "--dry-run")["historyPreview"].(object)
		if p["blocked"] != reason || p["discard"] != nil || p["afterGzipBytes"] != nil || p["writeFits"] != nil {
			t.Fatal(p)
		}
	}
	check("This preview supports HTML pages only.")
	run("archive", id)
	check("Page is archived or deleted.")
}

func TestStoredFilesSaysWhatWasNotChecked(t *testing.T) {
	plan, shared, away, newer := "Plan", "Shared", "shared-online", "of-a-newer-serve"
	got := storedFilesText(serve.StoredFilesReport{Pages: []serve.FileCounts{
		{Page: "a", Title: &plan, Counts: &serve.FileCount{Stored: 6, StoredBytes: 4096, InUse: 3, InUseBytes: 2048, TakenOff: 2, Unused: 1}},
		{Page: "b", Title: &shared, NotChecked: &away},
		{Page: "c", NotChecked: &newer},
		{Page: "d", Counts: &serve.FileCount{}},
	}})
	want := `PAGE                      STORED  IN USE  TAKEN OFF  UNUSED      SIZE  IN USE
Plan                           6       3          2       1     4 KiB   2 KiB
Shared                    not checked: it is shared online
c                         not checked: of-a-newer-serve
All checked pages              6       3          2       1     4 KiB   2 KiB
2 of 4 pages were not checked. Nothing was removed.
Taken off: once on the page; an earlier version can still show it. Unused: nothing here names it now. That can also be a file that a browser is still adding, so this is no list of what is safe to remove.
`
	if got != want {
		t.Fatal(got)
	}
}
