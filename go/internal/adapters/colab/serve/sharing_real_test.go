//go:build colabshare

package serve

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// withFiles is a Colab whose page 1 takes files, as with a running Remote.
func withFiles(t *testing.T) (f *fixture, attach func(name string, data []byte) string) {
	t.Helper()
	core := filepath.Join(t.TempDir(), "core")
	must(t, clitest.LinkScript(core, `#!/bin/sh
case "$*" in
"remote status --machine --json") echo '{"running":true,"origin":"http://127.0.0.1:51234","path":"/r/abcdefghijklmnop","machineId":"00000000-0000-4000-8000-000000000099"}';;
"ls --json") echo '{"identities":[]}' ;;
*) exit 1;;
esac
`))
	withPageStore(t)
	ctx := t.Context()
	f = startWithCore(t, core)
	f.register(t, 4)
	must(t, f.owner.Create(ctx, id(1), f.local, object{"html": "", "meta": object{"title": "Plan", "pageType": "blocks"}, "blocks": object{}}))
	f.command(t, object{"op": "insert", "id": id(typedBlock), "type": "paragraph", "text": "Start."})
	client := f.remoteFiles(t)
	return f, func(name string, data []byte) string {
		t.Helper()
		slots, err := f.slots()
		must(t, err)
		slot, err := slots.Stage(id(1), name, "", data, uint64(time.Now().UnixMilli()))
		must(t, err)
		digest := sha256.Sum256(data)
		file, err := slots.Attach(ctx, slot, &digest, nativePage{f.Server}, client)
		must(t, err)
		return file.Descriptor.AttachmentID
	}
}

// remoteFiles runs the part of Remote that keeps the files, for this data folder.
func (f *fixture) remoteFiles(t *testing.T) *objectchannel.Client {
	t.Helper()
	store, err := remotestore.OpenServing(t.Context(), f.root)
	must(t, err)
	t.Cleanup(func() { must(t, store.Close()) })
	hub, err := objecthub.Open(t.Context(), store, "127.0.0.1:51234", "/r/abcdefghijklmnop")
	must(t, err)
	t.Cleanup(func() { must(t, hub.Close()) })
	_, err = hub.Activate(t.Context(), "colab")
	must(t, err)
	client := settle(func() *objectchannel.Client { c, _ := f.objects.Current(); return c }, func(c *objectchannel.Client) bool { return c != nil })
	if client == nil {
		t.Fatal("no object peer")
	}
	return client
}

// mcp calls a tool as a client does that has only the address.
func mcpAnswer(t *testing.T, url, tool string, arguments object, want int) string {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), "POST", url, bytes.NewReader(wire(t, object{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": object{"name": tool, "arguments": arguments}})))
	must(t, err)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", "2025-11-25")
	resp, err := http.DefaultClient.Do(r)
	must(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	must(t, err)
	if resp.StatusCode != want {
		t.Fatal(resp.StatusCode, string(raw))
	}
	return string(raw)
}

// mcp makes a call that the service must take.
func mcp(t *testing.T, url, tool string, arguments object, want int) string {
	t.Helper()
	said := mcpAnswer(t, url, tool, arguments, want)
	if strings.Contains(said, `"isError":true`) {
		t.Fatal(said)
	}
	return said
}

// opens is a browser that got the address.
func (s *sharer) opens(page, secret string, person, writer int) *guestTab {
	s.t.Helper()
	c, _, err := websocket.Dial(s.t.Context(), strings.Replace(s.base, "http", "ws", 1)+"/api/guest/"+page, &websocket.DialOptions{Subprotocols: []string{guestProtocol}})
	must(s.t, err)
	s.t.Cleanup(func() { c.CloseNow() })
	g := &guestTab{t: s.t, c: c, pending: map[string][]json.RawMessage{}}
	g.put(object{"type": "open", "secret": secret, "person": id(person)})
	g.joinAs(id(writer))
	return g
}

func TestTwoBrowsersAndAnAgentWriteThroughAKillAndThePageComesHome(t *testing.T) {
	f, attach := withFiles(t)
	shown, unshown := attach("plan.png", picture), attach("private.txt", []byte("on no block"))
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": fileProps(shown)})
	s := &sharer{t: t, dir: newShareFolder(t)}
	kill := s.killedShare()
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		return w.Add(shares.Workspace{Name: "home", Address: s.base, Key: s.ownerKey})
	})
	must(t, err)

	if goes := f.guestAction(t, 100, "share.read", object{}, 200)["share"].(object)["goes"].(object); goes["bytes"] != float64(len(picture)) || goes["pictures"].(float64)+goes["files"].(float64) != 1 {
		t.Fatal(goes)
	}
	started := f.guestAction(t, 101, "share.start", object{"workspace": "home"}, 200)["share"].(object)["shared"].(object)
	browser := started["addresses"].([]any)[0].(object)["id"]
	browserURL := f.guestAction(t, 102, "share.copy", object{"address": browser}, 200)["url"].(string)
	rows := f.guestAction(t, 103, "share.address", object{"right": "edit", "client": "mcp", "name": "Robin"}, 200)["share"].(object)["shared"].(object)["addresses"].([]any)
	agentURL := f.guestAction(t, 104, "share.copy", object{"address": rows[1].(object)["id"]}, 200)["url"].(string)

	remote, secret, _ := strings.Cut(strings.TrimPrefix(browserURL, s.base+"/"), "#")
	if code, raw := s.ask("GET", "/api/guest/"+remote+"/files/"+shown, secret, nil, nil); code != 200 || !bytes.Equal(raw, picture) {
		t.Fatal(code)
	}
	if code, _ := s.ask("GET", "/api/guest/"+remote+"/files/"+unshown, secret, nil, nil); code != 404 {
		t.Fatal(code)
	}
	if text := mcp(t, agentURL, "read_page", object{}, 200); !strings.Contains(text, "Start.") {
		t.Fatal(text)
	}
	mcp(t, agentURL, "edit_blocks", object{"ops": []any{object{"op": "insert", "type": "paragraph", "text": "From an agent."}}}, 200)
	mcp(t, agentURL, "comment", object{"body": "I added this.", "block": id(typedBlock)}, 200)

	for want, op := range map[string]object{
		"FILE_NOT_FOUND": {"op": "insert", "type": "image", "props": object{"images": []any{object{"src": "colab-attachment:" + id(77), "alt": "None"}}}},
		"64 KiB":         {"op": "insert", "type": "paragraph", "text": strings.Repeat("x", 100_000)},
		"at most 1 MiB":  {"op": "insert", "type": "paragraph", "text": strings.Repeat("x", 2_000_000)},
	} {
		if said := mcpAnswer(t, agentURL, "edit_blocks", object{"ops": []any{op}}, 200); !strings.Contains(said, want) || !strings.Contains(said, `"isError":true`) {
			t.Errorf("%s: %.500v", want, said)
		}
	}
	first, second := s.opens(remote, secret, sam, 81), s.opens(remote, secret, kim, 82)
	first.send(typed("Sam. "))
	first.changed()
	if got := second.changed(); got.Writer != id(81) {
		t.Fatalf("%+v", got)
	}

	// The service is killed. The page here stays closed, and nothing is lost.
	kill()
	if shared := f.guestAction(t, 105, "share.read", object{}, 200)["share"].(object)["shared"].(object); shared["reachable"] != false {
		t.Fatal(shared)
	}
	f.guestAction(t, 106, "share.stop", object{}, 503)
	if err := f.try(t, object{"op": "insert", "id": id(32), "type": "paragraph", "text": "No."}); err != pageowner.ErrShared {
		t.Fatal(err)
	}
	before := s.base
	s.killedShare()
	agentURL = strings.Replace(agentURL, before, s.base, 1)
	_, err = shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error { w.List[0].Address = s.base; return nil }) // the test's port is another one
	must(t, err)
	if text := mcp(t, agentURL, "read_page", object{}, 200); !strings.Contains(text, "Sam. Start.") || !strings.Contains(text, "From an agent.") {
		t.Fatal(text)
	}

	stopped := f.guestAction(t, 110, "share.stop", object{}, 200)
	if stopped["saved"] != nil || stopped["share"].(object)["shared"] != nil {
		t.Fatal(stopped)
	}
	mcp(t, agentURL, "read_page", object{}, 404)
	var pages struct{ Pages []any }
	must(t, json.Unmarshal(s.owner("GET", "pages", nil, 200), &pages))
	if len(pages.Pages) != 0 {
		t.Fatal(pages)
	}
	blocks := f.blocks(t)
	said := []string{}
	for _, b := range blocks {
		if s := text(b); s != "" {
			said = append(said, s)
		}
	}
	slices.Sort(said)
	if len(said) != 4 || said[0] != "Comments made while this page was shared" || said[1] != "From an agent." || !strings.HasPrefix(said[2], "Robin, ") || !strings.HasSuffix(said[2], ": I added this.") || said[3] != "Sam. Start." {
		t.Fatal(said)
	}
	// The file is still the page's own, and so is the one on no block.
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if list := v.AttachmentCandidates(); len(list) != 2 || !slices.ContainsFunc(list, func(c page.AttachmentCandidate) bool { return c.Descriptor.AttachmentID == shown }) {
		t.Fatal(list)
	}
	f.command(t, object{"op": "insert", "id": id(35), "type": "paragraph", "text": "Mine again."})

	// Shared again, it is a new page there: the old addresses stay ended.
	again := f.guestAction(t, 120, "share.start", object{"workspace": "home"}, 200)["share"].(object)["shared"].(object)["addresses"].([]any)
	if len(again) != 1 || again[0].(object)["id"] == browser {
		t.Fatal(again)
	}
	mcp(t, agentURL, "read_page", object{}, 404)
	url := f.guestAction(t, 121, "share.copy", object{"address": again[0].(object)["id"]}, 200)["url"].(string)
	page, key, _ := strings.Cut(strings.TrimPrefix(url, s.base+"/"), "#")
	if page == remote {
		t.Fatal(page)
	}
	if code, raw := s.ask("GET", "/api/guest/"+page+"/files/"+shown, key, nil, nil); code != 200 || !bytes.Equal(raw, picture) {
		t.Fatal(code)
	}
	if code, _ := s.ask("GET", "/api/guest/"+remote+"/files/"+shown, secret, nil, nil); code != 401 {
		t.Fatal(code)
	}
	third := s.opens(page, key, kim, 81)
	third.send(typed("Again. "))
	third.changed()
	f.guestAction(t, 122, "share.stop", object{}, 200)
	blocks = f.blocks(t)
	if len(blocks) != 6 || text(blocks[id(typedBlock)]) != "Again. Sam. Start." || text(blocks[id(35)]) != "Mine again." {
		t.Fatal(blocks)
	}
}
