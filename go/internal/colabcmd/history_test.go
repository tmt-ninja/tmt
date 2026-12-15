package colabcmd

import (
	"crypto/sha256"
	"crypto/sha3"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"strings"
	"testing"
)

func TestCapacityRecoveryAndReclaimKeepThePageEditable(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("<p>First source.</p>")
	id := run("page", "create", "--html", "--reason", "Capacity", "--layout", "column", "--title", "Audit", "--file", "-", "--no-open")["pageId"].(string)
	source := "<p>First source.</p>"
	replace := func(next string) object {
		t.Helper()
		lines := strings.Count(source, "\n") + 1
		c.stdin = strings.NewReader(next)
		out := run("page", "patch", id, "--lines", fmt.Sprintf("1:%d", lines), "--range-sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(source))), "--file", "-")
		source = next
		return out
	}
	var reclaimed any
	for revision := 0; revision < 20 && reclaimed == nil; revision++ {
		payload := sha3.SumSHAKE256([]byte(fmt.Sprint(revision)), 337_500)
		reclaimed = replace(fmt.Sprintf("<p>Capacity fixture revision %d</p><pre>%s</pre>", revision, base64.StdEncoding.EncodeToString(payload)))["historyReclaimedAtMs"]
	}
	if reclaimed == nil {
		t.Fatal("writes past the page limits never reclaimed history")
	}
	if got := run("page", "read", id)["source"]; got != source {
		t.Fatal("source changed")
	}
	listed := false
	for _, row := range run("ls")["pages"].([]any) {
		listed = listed || row.(object)["pageId"] == id && row.(object)["historyReclaimedAtMs"] != nil
	}
	if !listed {
		t.Fatal("no dated audit in the page list")
	}
	if next := replace(source + "<p>The next save works.</p>"); next["count"].(float64) < 1 || next["seq"] == nil || next["envelopeHash"] == nil || next["streamId"] == nil {
		t.Fatal("publication receipt", next)
	}
	if err := c.local(t.Context(), []string{"page", "reclaim", id, "--discard-content-history"}); err == nil || err.Error() != "COLAB_CONFIRMATION_REQUIRED" {
		t.Fatal(err)
	}
	report := run("page", "reclaim", id, "--discard-content-history", "--yes")
	if report["page"] != id || report["freedGzipBytes"].(float64) <= 0 {
		t.Fatal(report)
	}
	if got := run("page", "read", id)["source"]; got != source {
		t.Fatal("reclaim changed the source")
	}
}

func TestAWriteThePageMovedUnderIsRefusedAsStale(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("<p>Base.</p>")
	id := run("page", "create", "--html", "--layout", "column", "--reason", "Stale", "--title", "Stale", "--file", "-", "--no-open")["pageId"].(string)
	ctx := t.Context()
	_, err := serve.Publish(ctx, c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		first, err := o.PrepareContent(ctx, v, w, newID(), colabdecoder.ContentEdit{Source: "<p>First.</p>"})
		if err != nil {
			return nil, err
		}
		// A competing write commits from the same base before this one.
		competing, err := o.PrepareContent(ctx, v, w, newID(), colabdecoder.ContentEdit{Source: "<p>Competing.</p>"})
		if err == nil {
			_, _, err = o.Commit(ctx, competing)
		}
		return first, err
	})
	if !errors.Is(err, serve.ErrStaleBase) {
		t.Fatalf("stale write: %v", err)
	}
	if got := run("page", "read", id)["source"]; got != "<p>Competing.</p>" {
		t.Fatal("stale write landed", got)
	}
}
