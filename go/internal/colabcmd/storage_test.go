package colabcmd

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
