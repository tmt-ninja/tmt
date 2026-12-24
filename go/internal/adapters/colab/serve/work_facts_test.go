package serve

import (
	"crypto/ed25519"
	"encoding/json"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestWorkFactsLocalStatusAndQuestionPrecedence(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	seed := [32]byte{2}
	sign := ed25519.NewKeyFromSeed(seed[:])
	raw := wire(t, object{"pageId": newPageID(f.Space(), id(60)), "title": "Empty parent"})
	now := uint64(time.Now().UnixMilli())
	r := colabmodel.ManagementRequest{Space: f.Space(), Page: colabmodel.SpaceScopePage, OperationID: id(60), Operation: "page.new", Payload: raw, SenderDevice: id(2), IssuedAt: now, ExpiresAt: now + 60_000}
	input, err := r.Encode()
	must(t, err)
	f.request(t, "POST", BrowserManagementPath, wire(t, object{"request": encode(input), "payload": encode(raw), "signature": encode(ed25519.Sign(sign, input))}), device(t, 2), 200)
	blocks := newPageID(f.Space(), id(60))
	facts := func(pageID string) map[string]any {
		t.Helper()
		var out map[string]any
		must(t, json.Unmarshal(f.request(t, "POST", "/api/work-facts", wire(t, object{"pageId": pageID}), device(t, 2), 200), &out))
		return out
	}
	edit := func(op string, ops ...any) {
		_, err := Edit(t.Context(), f.root, f.Server.exe, blocks, op, func(*page.View) (colabdecoder.ContentEdit, error) {
			return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}, nil
		})
		must(t, err)
	}
	// An empty block page with no pull request and no agent is discussing,
	// with the page's last activity for the details.
	got := facts(blocks)
	if got["state"] != "discussing" || got["known"] != true || got["activity"] != nil || got["lastActivityAtMs"] == nil || len(got["pulls"].([]any)) != 0 {
		t.Fatal(got)
	}
	// A waiting question needs the reader; the page's own status keeps the rest.
	edit(id(61),
		object{"op": "insert", "id": id(8), "type": "todo", "text": "Ship it"},
		object{"op": "insert", "id": id(9), "type": "question", "text": "Ready?", "after": id(8), "props": object{"kind": "short", "state": "waiting", "description": "Decide."}})
	if got = facts(blocks); got["state"] != "needs-you" || got["ownState"] != "discussing" {
		t.Fatal(got)
	}
	// Every to-do checked is done, ahead of a waiting question.
	edit(id(62), object{"op": "props", "id": id(8), "set": object{"checked": true}})
	if got = facts(blocks); got["state"] != "done" || got["ownState"] != nil {
		t.Fatal(got)
	}
	// A plain HTML page is discussing until it has work to complete.
	if got = facts(id(1)); got["state"] != "discussing" || got["known"] != true {
		t.Fatal(got)
	}
	f.request(t, "POST", "/api/work-facts", []byte(`{"pageId":"x"}`), device(t, 2), 400)

	// The question page still needs the writer to bind answers to forms.
	f.writer.Lock()
	defer f.writer.Unlock()
	if got = facts(blocks); got["known"] != false || got["state"] != "unknown" {
		t.Fatal(got)
	}
}

func TestWorkFactsPullRequests(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("TMT_WORK_SENTINEL", "test")
	must(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(`#!/bin/sh
[ -z "$TMT_WORK_SENTINEL" ] || exit 1
if [ "$1" = pr ]; then
 echo '[{"number":42,"title":"Ship [atlas-1]"},{"number":43,"title":"ATLAS-10 is separate"}]'
 exit
fi
[ "$2" = "--hostname" ] && [ "$3" = "github.com" ] || exit 2
case "$4" in
graphql)
 case "$*" in
 *number=42) echo '{"data":{"repository":{"pullRequest":{"state":"OPEN","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"PENDING"}}}]}}}}}' ;;
 *number=51) echo '{"data":{"repository":{"pullRequest":{"state":"MERGED","mergeCommit":{"oid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}}}}' ;;
 *) exit 3 ;;
 esac ;;
repos/example/project/releases*) echo '["v1.0.0"]' ;;
repos/example/project/compare/v1.0.0...aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa) echo '{"status":"behind"}' ;;
*) exit 4 ;;
esac
`), 0700))
	for _, kind := range []string{"open", "merged", "title"} {
		t.Run(kind, func(t *testing.T) {
			f := start(t)
			f.register(t, 2)
			src := `<script>https://github.com/example/project/pull/41</script><span hidden>https://github.com/example/project/pull/41</span>`
			switch kind {
			case "open":
				src += `<a href="https://github.com/example/project/pull/42#review">Review</a> https://github.com/example/project/pull/42.`
			case "merged":
				src += `<a href="https://github.com/example/project/pull/51">Release</a>`
			}
			create := Create{Page: id(1), Title: "Review", Source: src, Project: "Atlas"}
			_, _, err := Manage(t.Context(), f.root, f.Server.exe, Management{Space: f.Space(), Revision: "1", Page: id(1), Operation: "page.create", ID: id(33), Payload: encode(wire(t, create))})
			must(t, err)
			if kind == "title" {
				repo := "example/project"
				err := SetProject(t.Context(), f.root, f.Server.exe, ProjectSetting{Space: f.Space(), Name: "Atlas", Action: "repo", Value: repo})
				must(t, err)
			}
			facts := func(req object) object {
				req["pageId"] = id(1)
				var out object
				must(t, json.Unmarshal(f.request(t, "POST", "/api/work-facts", wire(t, req), device(t, 2), 200), &out))
				return out
			}
			out := facts(object{})
			pulls := out["pulls"].([]any)
			if len(pulls) != 1 {
				t.Fatal(out)
			}
			fact, _ := pulls[0].(object)["fact"].(object)
			if kind == "merged" {
				if out["state"] != "done" || fact["released"] != true || fact["tag"] != "v1.0.0" {
					t.Fatal(out)
				}
			} else if out["state"] != "waiting-ci" || fact["checks"] != "PENDING" {
				t.Fatal(out)
			}
			row, _, err := f.workRow(t.Context(), id(1))
			must(t, err)
			must(t, f.owner.Store.LoadWorkStatus(t.Context(), &row))
			var saved object
			must(t, json.Unmarshal(row.ComputedStatus, &saved))
			if saved["state"] != out["state"] {
				t.Fatal(saved)
			}
			if kind == "title" {
				if out["titleDiscovery"].(object)["number"] != "ATLAS-1" {
					t.Fatal(out)
				}
				excl := object{"url": githubBase + "example/project/pull/42", "ignore": true}
				if got := facts(object{"exclusion": excl}); got["state"] != "discussing" || len(got["pulls"].([]any)) != 0 {
					t.Fatal(got)
				}
				excl["ignore"] = false
				if got := facts(object{"exclusion": excl}); got["state"] != "waiting-ci" {
					t.Fatal(got)
				}
				// Editing exclusions still requires an available writer.
				f.writer.Lock()
				defer f.writer.Unlock()
				body := wire(t, object{"pageId": id(1), "exclusion": excl})
				f.request(t, "POST", "/api/work-facts", body, device(t, 2), 503)
			}
		})
	}
}

func TestSavedTaskUsesExactRevisionAndRecoversFromLostReply(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	const source = `<h2>Prepare</h2><input type=checkbox checked><input type="checkbox" id="review"><h2>Ship</h2><input type=checkbox checked><h2>Notes</h2>`
	create := Create{Page: id(1), Title: "Tasks", Source: source}
	_, _, err := Manage(t.Context(), f.root, f.Server.exe, Management{Space: f.Space(), Revision: "1", Page: id(1), Operation: "page.create", ID: id(33), Payload: encode(wire(t, create))})
	must(t, err)
	read := func() *page.View {
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		return v
	}
	before := read()
	if got := SectionProgress(before); got["done"] != 1 || got["inProgress"] != 1 || got["total"] != 2 {
		t.Fatal(got)
	}
	c := f.dial(t, 2)
	send := func(op int, base string) {
		f.send(t, c, "metadata", object{"operationId": id(op), "action": "html.checkbox", "expectedRevision": base, "body": object{"input": 1, "checked": true}})
	}
	send(50, "stale")
	if out := receive(t, c, "metadataresult"); out["code"] != "COLAB_STALE_BASE" || read().Content["html"] != source {
		t.Fatal(out)
	}
	send(51, before.Revision)
	committed := receive(t, c, "metadataresult")
	if committed["operationId"] != id(51) || committed["state"] != "committed" {
		t.Fatal(committed)
	}
	c.CloseNow()
	other := f.dial(t, 2)
	f.send(t, other, "savestatus", object{"operationId": id(51)})
	status := receive(t, other, "saveresult")
	after := read()
	if status["operationId"] != id(51) || status["state"] != "committed" ||
		status["revision"] != committed["revision"] || status["revision"] != after.Revision {
		t.Fatalf("receipt %v, status %v, saved revision %s", committed, status, after.Revision)
	}
	if after.Content["html"] != strings.Replace(source, `<input type="`, `<input checked type="`, 1) {
		t.Fatal(after.Content)
	}
	if got := SectionProgress(after); got["done"] != 2 || got["total"] != 2 {
		t.Fatal(got)
	}
	checkFacts := func() {
		t.Helper()
		var facts struct {
			Known    bool
			State    string
			Sections []struct {
				ID, State   string
				Done, Total int
			}
		}
		must(t, json.Unmarshal(f.request(t, "POST", "/api/work-facts", wire(t, object{"pageId": id(1)}), device(t, 2), 200), &facts))
		if !facts.Known || facts.State != "done" || len(facts.Sections) != 2 || facts.Sections[0].ID != "h1" || facts.Sections[0].Done != 2 {
			t.Fatalf("saved task facts: %+v", facts)
		}
	}
	checkFacts()
	// A save can still hold the writer after its receipt. A page with no
	// question forms must report the same committed sections during a write.
	f.writer.Lock()
	defer f.writer.Unlock()
	checkFacts()
}

func TestSaveStatusIsFinalWhileBroadcastIsBlocked(t *testing.T) {
	f, _ := lanePage(t)
	subscriber := f.only(t)
	writer := f.dial(t, 4)
	observer := f.dial(t, 4)

	// Hold fan-out after the writer receives its receipt. The observer is
	// already connected because a new upgrade also needs the broadcast lock.
	subscriber.series.Lock()
	defer subscriber.series.Unlock()
	f.saveText(t, writer, 51, "first", "second")
	receipt := receive(t, writer, "saveresult")
	if receipt["operationId"] != id(51) || receipt["state"] != "committed" || receipt["revision"] == nil {
		t.Fatal(receipt)
	}
	f.send(t, observer, "savestatus", object{"operationId": id(51)})
	status := receive(t, observer, "saveresult")
	if status["operationId"] != id(51) || status["state"] != "committed" || status["revision"] != receipt["revision"] {
		t.Fatal(status)
	}
}

func TestWorkLinksAndStateLimits(t *testing.T) {
	parts := []pagecheck.WorkPart{{Href: githubBase + "example/project/pull/1?view=1"}, {Text: githubBase + "example/project/pull/1."}}
	blocks := object{"a": object{"text": object{"s": githubBase + "example/project/pull/2"}}, "b": object{"text": object{"s": githubBase + "example/project/pull/3"}, "deleted": true}}
	if links, ok := pagePulls(parts, blocks); !ok || len(links) != 2 || links[0].num != "1" || links[1].num != "2" {
		t.Fatal(links)
	}
	for i := 3; i <= 21; i++ {
		parts = append(parts, pagecheck.WorkPart{Href: githubBase + "example/project/pull/" + strconv.Itoa(i)})
	}
	if _, ok := pagePulls(parts, blocks); ok {
		t.Fatal("partial pull list admitted")
	}
	for _, invalid := range []string{"https://other.example/owner/repo/pull/1", githubBase + "../repo/pull/2", githubBase + "owner/repo/pull/0", githubBase + "owner/repo/pull/01", githubBase + "owner/repo/pull/1/files"} {
		if _, ok := parsePull(invalid); ok {
			t.Fatal(invalid)
		}
	}
	no, yes := false, true
	released := &pullObservation{State: "merged", Released: &yes}
	pending := &pullObservation{State: "merged", Released: &no}
	open := &pullObservation{State: "open"}
	for _, tc := range []struct {
		facts          []*pullObservation
		blocked, needs bool
		want           string
	}{
		{[]*pullObservation{released}, true, true, "done"},
		{[]*pullObservation{nil}, true, true, "blocked"},
		{[]*pullObservation{open}, false, true, "needs-you"},
		{[]*pullObservation{open, nil}, false, false, "waiting-ci"},
		{[]*pullObservation{pending}, false, false, "waiting-release"},
		{[]*pullObservation{released, nil}, false, false, "unknown"},
	} {
		if got := workState(0, 0, tc.blocked, tc.needs, tc.facts, nil); got != tc.want {
			t.Fatalf("got %s want %s", got, tc.want)
		}
	}
}
