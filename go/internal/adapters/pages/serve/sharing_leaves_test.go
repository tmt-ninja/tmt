//go:build colabshare

package serve

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/shares"
)

// Everything that is sent is looked at, whatever part it is in.
func TestOnlyWhatThePageShowsIsSent(t *testing.T) {
	f, attach := withFiles(t)
	h := &fakeShare{pages: map[string]object{}, receipts: map[string]string{}, open: map[string][]object{}}
	var sent bytes.Buffer
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		sent.WriteString(r.Method + " " + r.URL.String() + "\n") // one request at a time
		sent.Write(body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(service.Close)
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		return w.Add(shares.Workspace{Name: "home", Address: service.URL, Key: strings.Repeat("A", 43)})
	})
	must(t, err)

	shown, deleted := attach("shown.txt", []byte("Bytes that show.")), attach("deleted.txt", []byte("Bytes of a deleted block."))
	attach("unused.txt", []byte("Bytes on no block."))
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": fileProps(shown)})
	f.command(t, object{"op": "insert", "id": id(13), "type": "image", "props": fileProps(deleted)})
	f.command(t, object{"op": "delete", "id": id(13)})
	f.launch(t)
	f.topic(t, "archive", false, 200)
	f.commentOn(t, id(typedBlock), 80) // "Is it ready?"
	f.commitPage(t, func(v *page.View) (*page.Publication, error) {
		chat := f.local.ID
		return f.owner.PrepareOwn(t.Context(), v, f.local, id(62), []page.Record{{Root: "threads", Key: chat + ":1", Value: object{"version": json.Number("1"), "kind": "thread", "spaceId": f.Space(), "pageId": id(1), "epoch": "1",
			"senderDevice": chat, "revision": "1", "deleted": false, "deviceName": "Laptop", "at": "1", "threadId": chat, "anchor": nil, "resolved": false}}})
	})
	f.comment(t, f.local, 60) // "hello", in that Chat
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if here := string(wire(t, v.Conversations())); !strings.Contains(here, "Is it ready?") || !strings.Contains(here, "hello") || len(v.AttachmentCandidates()) != 3 {
		t.Fatal("the page here has not all that has to stay:", here, len(v.AttachmentCandidates()))
	}

	start := func(page string) error {
		_, err := f.applySharing(t.Context(), "share.start", page, []byte(`{"workspace":"home"}`))
		return err
	}
	// The page of an archived topic, and an archived page.
	must(t, f.owner.Create(t.Context(), id(5), f.local, object{"html": "", "meta": object{"title": "Old", "pageType": "blocks"}, "blocks": object{}}))
	f.managePage(t, id(5), "page.archive", object{"pageId": id(5)})
	for _, other := range []string{id(71), id(5)} {
		if err := start(other); err == nil {
			t.Fatal("shared:", other)
		}
	}
	if len(h.pages) != 0 || strings.Contains(sent.String(), "POST") {
		t.Fatal("something was sent:", sent.String())
	}

	must(t, start(id(1)))
	all := sent.String()
	for _, want := range []string{"Start.", "shown.txt", "Bytes that show."} {
		if !strings.Contains(all, want) {
			t.Errorf("%q was not sent", want)
		}
	}
	for _, stays := range []string{"Bytes of a deleted block.", "deleted.txt", deleted, "Bytes on no block.", "unused.txt", "Is it ready?", "hello", "Two levels down.", "Ship?", f.Space(), id(1)} {
		if strings.Contains(all, stays) {
			t.Errorf("%q was sent", stays)
		}
	}
}
