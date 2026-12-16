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
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"os"
	"path/filepath"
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

func TestPageCreateOpenLaunchesThroughTheRunningDoor(t *testing.T) {
	c, run := testLocalCommand(t)
	c.core = filepath.Join(t.TempDir(), "fixture-core")
	launched := c.core + ".launched"
	if err := os.WriteFile(c.core, []byte(`#!/bin/sh
case "$1 $2" in
 "remote status") echo '{"running":true,"origin":"http://127.0.0.1:8888","path":"/r/abcdefghijklmnop","machineId":"55555555-5555-4555-8555-555555555555"}' ;;
 "remote members") echo '{"members":[],"nextCursor":null}' ;;
 "remote launch") echo "$3" > "`+launched+`"; echo '{"version":1,"link":"http://127.0.0.1:8888/remote/pair#auto=x","state":"opened","opened":true}' ;;
 *) exit 1 ;;
esac
`), 0o700); err != nil {
		t.Fatal(err)
	}
	c.stdin = strings.NewReader("<p>Open me.</p>")
	out := run("page", "create", "--html", "--reason", "Open", "--layout", "column", "--title", "Opened", "--file", "-", "--open")
	if out["opened"] != true || out["shortLink"] != "http://127.0.0.1:8888"+out["path"].(string) {
		t.Fatal(out)
	}
	if got, err := os.ReadFile(launched); err != nil || strings.TrimSpace(string(got)) != out["path"] {
		t.Fatal("launch target", string(got), err)
	}
	// A page with no discussion lists an empty thread array, not null.
	if threads, ok := run("threads", out["pageId"].(string))["threads"].([]any); !ok || len(threads) != 0 {
		t.Fatal("threads", threads)
	}
	if err := c.local(t.Context(), []string{"page", "create", "--title", "Both", "--open", "--no-open"}); err == nil {
		t.Fatal("--open with --no-open")
	}
}

func TestAnUndrawableDiagramIsRefusedWithItsFinding(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Diagrams", "--no-open")["pageId"].(string)
	run("block", "insert", id, "--type", "diagram", "--text", "flowchart LR\n  A --> B")
	err := c.local(t.Context(), []string{"block", "insert", id, "--type", "diagram", "--text", "pie\n  \"A\": 1"})
	var refused *colabschema.DiagramRefused
	if !errors.As(err, &refused) || refused.Findings[0].Code != "diagram-kind" {
		t.Fatal(err)
	}
}

func TestOpenDescribesALaunchInRustsWords(t *testing.T) {
	if row, warning := described("http://x/colab/p/1", nil); row != "opened in your browser: http://x/colab/p/1" || warning != "" {
		t.Fatal(row, warning)
	}
	if row, warning := described("http://x/colab/p/1", errors.New("no opener.\ndetail")); row != "http://x/colab/p/1" || warning != "Could not open the browser. no opener. Open the link above yourself" {
		t.Fatal(row, warning)
	}
}

func TestReadLiteralContextFeedsAnExactRangePatch(t *testing.T) {
	c, run := testLocalCommand(t)
	const source = "head\r\nélan\nmiddle\nélan\ntail\n"
	c.stdin = strings.NewReader(source)
	id := run("page", "create", "--html", "--reason", "Review", "--layout", "column", "--title", "Example", "--file", "-", "--no-open")["pageId"].(string)
	found := run("page", "read", id, "--grep", "élan", "--context", "1")
	blocks := found["blocks"].([]any)
	if len(blocks) != 1 || found["matches"] != float64(2) || found["source"] != nil || blocks[0].(object)["source"] != source {
		t.Fatal(found)
	}
	match := run("page", "read", id, "--grep", "middle\nélan")["blocks"].([]any)[0].(object)
	slice := run("page", "read", id, "--lines", "3:4")
	const selected = "middle\nélan\n"
	if slice["source"] != selected || match["lineStart"] != float64(3) || match["lineEnd"] != float64(4) || match["rangeSha256"] != slice["rangeSha256"] || slice["rangeSha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(selected))) {
		t.Fatal(match, slice)
	}
	if literal := run("page", "read", id, "--grep", ".*"); literal["matches"] != float64(0) || len(literal["blocks"].([]any)) != 0 {
		t.Fatal(literal)
	}
	c.stdin = strings.NewReader("changed\n")
	run("page", "patch", id, "--lines", "3:4", "--range-sha256", slice["rangeSha256"].(string), "--file", "-")
	if got := run("page", "read", id)["source"]; got != "head\r\nélan\nchanged\ntail\n" {
		t.Fatal(got)
	}
}

func TestSourceSearchRefusesInvalidAndExcessiveRequests(t *testing.T) {
	for _, args := range [][]string{{"--grep", ""}, {"--context", "1"}, {"--grep", "x", "--context", "1001"}, {"--lines", "1:2", "--grep", "x"}, {"--grep", strings.Repeat("x", 4097)}} {
		if _, err := parseReadSelection(args); err == nil {
			t.Fatal(args)
		}
	}
	if _, _, err := (readSelection{pattern: "a"}).blocks(strings.Repeat("a", 1001)); !errors.Is(err, errReadLimit) {
		t.Fatal(err)
	}
}
