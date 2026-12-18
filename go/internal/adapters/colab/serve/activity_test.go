package serve

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func TestWorkActivityUsesOnlyCurrentFoldAndRetainsCursorHits(t *testing.T) {
	const path = "/api/work-activity"
	dir := t.TempDir()
	core := dir + "/core"
	script := fmt.Sprintf(`#!/bin/sh
set -eu
test "$*" = api
cd "$(dirname "$0")"
body=$(cat)
echo "$body" >>calls
case "$body" in
*changes.cursor*) cat cursor ;;
*identities.status*) echo '{"identities":[{"id":"%s","found":true,"session":{"activity":{"state":"working","lastActivityMs":345}}},{"id":"%s","found":true,"session":{"activity":{"state":"idle"}}}]}' ;;
*) exit 1 ;;
esac
`, id(81), id(82))
	must(t, os.WriteFile(core, []byte(script), 0700))
	must(t, os.WriteFile(dir+"/cursor", []byte(`{"cursor":42}`), 0600))
	f := startWithCore(t, core)
	f.writer.Lock()
	err := f.owner.Create(t.Context(), id(1), f.local, object{"html": "plan", "meta": object{"title": "Plan", "owner": object{"name": "Reviewer", "id": id(81)}}})
	f.writer.Unlock()
	must(t, err)
	f.register(t, 4)
	header := device(t, 4)
	body := wire(t, object{"owners": []string{id(81), id(82), id(81)}})
	f.request(t, "POST", path, body, nil, 403)
	f.request(t, "POST", path, body, device(t, 8), 403)
	for _, bad := range []object{{}, {"owners": nil}, {"owners": []string{""}}, {"owners": make([]string, 257)}, {"owners": []string{}, "extra": true}} {
		f.request(t, "POST", path, wire(t, bad), header, 400)
	}
	read := func() map[string]observation {
		t.Helper()
		raw := f.request(t, "POST", path, body, header, 200)
		var result struct {
			Owners map[string]observation `json:"owners"`
		}
		must(t, strict(raw, &result))
		if result.Owners == nil {
			t.Fatal(string(raw))
		}
		return result.Owners
	}
	if got := read(); len(got) != 0 {
		t.Fatal(got)
	}
	pages := settle(func() (c colabstore.Catalog) {
		must(t, json.Unmarshal(f.request(t, "GET", "/api/pages", nil, header, 200), &c))
		return c
	}, func(c colabstore.Catalog) bool {
		return len(c.Pages) == 1 && f.folded(c.Pages[0].ID, c.Pages[0].Revision)
	})
	if !f.folded(pages.Pages[0].ID, pages.Pages[0].Revision) {
		t.Fatal("list never folded the page's owner")
	}
	rows := read()
	row := rows[id(81)]
	if len(rows) != 1 || row.State != "working" || row.Last == nil || *row.Last != 345 || row.Observed <= 0 {
		t.Fatal(rows)
	}
	if read()[id(81)].Observed != row.Observed {
		t.Fatal("cursor hit changed age")
	}
	must(t, os.Remove(dir+"/cursor"))
	if read()[id(81)].Observed != row.Observed {
		t.Fatal("lost retained activity")
	}
	c := f.dial(t, 4)
	f.send(t, c, "metadata", object{"operationId": id(78), "expectedRevision": pages.Pages[0].Revision, "action": "page.set", "body": object{"owner": nil}})
	if reply := receive(t, c, "metadataresult"); reply["state"] != "committed" {
		t.Fatal(reply)
	}
	if got := read(); len(got) != 0 {
		t.Fatalf("previous owner still visible: %v", got)
	}
	calls, err := os.ReadFile(dir + "/calls")
	must(t, err)
	if bytes.Contains(calls, []byte(id(82))) || bytes.Count(calls, []byte(id(81))) != 1 || bytes.Count(calls, []byte("changes.cursor")) != 3 || bytes.Count(calls, []byte("identities.status")) != 1 {
		t.Fatal(string(calls))
	}
}
