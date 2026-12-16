package colabcmd

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestShareLinkAddResetAndRemove(t *testing.T) {
	c, run := testLocalCommand(t)
	buf := c.out.(*bytes.Buffer)
	id := run("page", "create", "--title", "Shared", "--no-open")["pageId"].(string)
	run("share", "mode", id, "link", "--yes")
	buf.Reset()
	if err := c.local(t.Context(), []string{"share", "link", "add", id}); err == nil || err.Error() != "COLAB_CONFIRMATION_REQUIRED" || buf.Len() != 0 {
		t.Fatal("add without --yes", err)
	}
	snapshot := func() *colabmodel.Authority {
		t.Helper()
		var a *colabmodel.Authority
		if err := serve.ReadLocal(t.Context(), c.root, c.exe, func(o *page.Owner) error {
			snap, err := o.Store.Snapshot(t.Context(), o.Key, id)
			if snap != nil {
				a = snap.Authority
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	// The reader link's fragment carries everything a reader derives its device from.
	reader := func(out object) (*colabmodel.CertificateChain, string) {
		t.Helper()
		path := out["readerPath"].(string)
		link := out["linkId"].(string)
		if !strings.HasPrefix(path, "/read/"+link+"#") {
			t.Fatal(path)
		}
		f, err := url.ParseQuery(path[strings.Index(path, "#")+1:])
		if err != nil || f.Get("page") != id || f.Get("link") != link || f.Get("role") != "viewer" || f.Get("rev") != out["membershipHead"].(object)["revision"] {
			t.Fatal(path, err)
		}
		seed, ok := colabmodel.Binary(f.Get("seed"), 32)
		hash, valid := colabmodel.Binary(f.Get("st"), 32)
		if !ok || !valid {
			t.Fatal(path)
		}
		chain, err := colabmodel.LinkDeviceChain([32]byte(seed), f.Get("space"), link, f.Get("rev"), [32]byte(hash), colabmodel.LinkDoor)
		if err != nil {
			t.Fatal(err)
		}
		return chain, link
	}
	now := uint64(time.Now().UnixMilli())
	added := run("share", "link", "add", id[:8], "--yes")
	first, link := reader(added)
	a := snapshot()
	if _, _, err := a.LinkReader(first, now); err != nil {
		t.Fatal("added link does not admit its reader", err)
	}
	epoch := a.Policy.Epoch
	if added["readerUrl"] != nil {
		t.Fatal("a reader URL without a running door", added["readerUrl"])
	}
	// With a door running, the same link is printed under its origin.
	c.core = filepath.Join(t.TempDir(), "fixture-core")
	if err := os.WriteFile(c.core, []byte(`#!/bin/sh
[ "$*" = "remote status --machine --json" ] && echo '{"running":true,"origin":"http://127.0.0.1:8888","path":"/r/abcdefghijklmnop","machineId":"55555555-5555-4555-8555-555555555555"}'
`), 0o700); err != nil {
		t.Fatal(err)
	}
	reset := run("share", "link", "reset", id, link, "--yes")
	if reset["readerUrl"] != "http://127.0.0.1:8888"+reset["readerPath"].(string) {
		t.Fatal("reader URL", reset["readerUrl"])
	}
	second, next := reader(reset)
	a = snapshot()
	if next == link || a.Policy.Epoch != epoch+1 {
		t.Fatal("reset kept the link or the epoch", reset)
	}
	if _, _, err := a.LinkReader(first, now); err == nil {
		t.Fatal("reset link still reads")
	}
	if _, _, err := a.LinkReader(second, now); err != nil {
		t.Fatal("replacement does not read", err)
	}
	for _, verb := range []string{"ls", "list"} {
		listed := run("share", "link", verb, id[:8])
		rows := listed["links"].([]any)
		if len(listed) != 3 || listed["pageId"] != id || listed["membershipHead"].(object)["statementHash"] != reset["membershipHead"].(object)["statementHash"] || len(rows) != 2 {
			t.Fatal("wrong page or membership head")
		}
		seen := map[string]bool{}
		for _, raw := range rows {
			row := raw.(object)
			pages := row["pages"].([]any)
			if len(row) != 4 || row["role"] != "viewer" || len(pages) != 1 || pages[0] != id {
				t.Fatal("unexpected public link fields")
			}
			seen[row["id"].(string)] = row["revoked"].(bool)
		}
		if !seen[link] || seen[next] || len(seen) != 2 {
			t.Fatal("listing lost replacement or revocation")
		}
	}
	removed := run("share", "link", "remove", id, next, "--yes")
	if removed["readerPath"] != nil || removed["linkId"] != next {
		t.Fatal(removed)
	}
	a = snapshot()
	if _, _, err := a.LinkReader(second, now); err == nil || a.Policy.Epoch != epoch+2 {
		t.Fatal("removed link still reads", err)
	}
	if err := c.local(t.Context(), []string{"share", "link", "remove", id, next}); err == nil {
		t.Fatal("removed a link twice")
	}
	// Narrowing to private revokes every live link on the page and advances
	// its epoch in the same change; widening again keeps the epoch.
	third, _ := reader(run("share", "link", "add", id, "--yes"))
	a = snapshot()
	if _, _, err := a.LinkReader(third, now); err != nil {
		t.Fatal("new link does not read", err)
	}
	run("share", "mode", id, "private", "--yes")
	a = snapshot()
	if a.Policy.Epoch != epoch+3 || a.Policy.Link {
		t.Fatal("narrowing kept the epoch", a.Policy.Epoch, epoch)
	}
	run("share", "mode", id, "link", "--yes")
	a = snapshot()
	if _, _, err := a.LinkReader(third, now); err == nil || a.Policy.Epoch != epoch+3 {
		t.Fatal("a narrowed link reads again or widening rotated", err, a.Policy.Epoch)
	}
}
