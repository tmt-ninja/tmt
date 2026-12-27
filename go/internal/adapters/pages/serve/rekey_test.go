package serve

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"os"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
)

// The re-seal's repair moves an HTML page's image sources to the
// replacement, as the owner, and only on the page the swap saw.
func TestRekeyRepairMovesImageReferencesOnlyOnTheSeenPage(t *testing.T) {
	f := start(t)
	f.create(t)
	const source = `<p>é</p><img src="colab-attachment:0123abcd" alt="short">🦀`
	body := wire(t, Management{Space: f.Space(), Page: id(2), Revision: "2", ID: id(34), Operation: "page.create", Payload: encode(wire(t, Create{Page: id(2), Title: "Images", Source: source}))})
	if code, _, err := Post(t.Context(), f.root, ManagementPath, body); err != nil || code != 200 {
		t.Fatal(code, err)
	}
	page := nativePage{f.Server}
	read := func(n int) (string, string) {
		v, err := f.owner.Read(t.Context(), id(n))
		must(t, err)
		return v.Revision, v.Content["html"].(string)
	}
	revision, html := read(1)
	if err := page.Repair(t.Context(), id(1), revision, sha256.Sum256([]byte(html)), "0123abcd-0000-4000-8000-000000000001", id(77), true); err != nil {
		t.Fatal(err)
	}
	if err := page.Repair(t.Context(), id(1), "v1:"+revision, sha256.Sum256([]byte(html)), "", "", true); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal("a moved page was not stale", err)
	}
	revision, html = read(2)
	if err := page.Repair(t.Context(), id(2), revision, [32]byte{}, "0123abcd-0000-4000-8000-000000000001", id(77), true); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal("a changed source was not stale", err)
	}
	if err := page.Repair(t.Context(), id(2), revision, sha256.Sum256([]byte(html)), "0123abcd-0000-4000-8000-000000000001", id(77), true); err != nil {
		t.Fatal(err)
	}
	if _, got := read(2); got != `<p>é</p><img src="colab-attachment:`+id(77)+`" alt="short">🦀` {
		t.Fatal(got)
	}
}

// With no object channel a pass reads no page and asks for a short
// re-check, never the doubling backoff of a failed re-seal.
func TestARekeyPassWithNoChannelWaitsOnlyForTheChannel(t *testing.T) {
	f := start(t)
	f.create(t)
	if got := f.rekeyPass(t.Context()); got != rekeyNoChannel {
		t.Fatal(got)
	}
}

func TestRekeyThroughLocalObjectPeer(t *testing.T) {
	core := t.TempDir() + "/core"
	must(t, os.WriteFile(core, []byte(`#!/bin/sh
case "$*" in
"remote status --machine --json") echo '{"running":true,"origin":"http://127.0.0.1:51234","path":"/r/abcdefghijklmnop","machineId":"00000000-0000-4000-8000-000000000099"}';;
"ls --json") echo '{"identities":[]}' ;;
api) echo '{"person":null}' ;;
*) exit 1;;
esac
`), 0700))
	ctx := t.Context()
	f := startWithCore(t, core)
	f.create(t)
	f.register(t, 2)
	f.register(t, 3)
	store, err := remotestore.OpenServing(ctx, f.root)
	must(t, err)
	defer func() { must(t, store.Close()) }()
	hub, err := objecthub.Open(ctx, store, "127.0.0.1:51234", "/r/abcdefghijklmnop")
	must(t, err)
	defer func() { must(t, hub.Close()) }()
	_, err = hub.Activate(ctx, "colab")
	must(t, err)
	src := bytes.Repeat([]byte{33}, 40960)
	slots, err := f.slots()
	must(t, err)
	slot, err := slots.Stage(id(1), "notes.txt", "", src, uint64(time.Now().UnixMilli()))
	must(t, err)
	// Negotiation can finish just before the extension installs its peer.
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	ready := time.NewTimer(3 * time.Second)
	defer ready.Stop()
	client, _ := f.objects.Current()
	for client == nil {
		select {
		case <-ready.C:
			t.Fatal("no peer")
		case <-tick.C:
			client, _ = f.objects.Current()
		}
	}
	checkStorage := func() uint64 {
		t.Helper()
		// Attachment usage is an optional Remote read with its own budget.
		report := settle(func() StorageReport {
			report, err := ReadStorage(ctx, f.root, f.exe)
			must(t, err)
			return report
		}, func(r StorageReport) bool { return len(r.Pages) == 1 && r.Pages[0].Attachments != nil })
		if len(report.Pages) != 1 {
			t.Fatal(report)
		}
		u := report.Pages[0]
		// Local v5 reports charged bytes but has no inventory method.
		if client.ListsObjects() {
			t.Fatal("expected local v5 without object listing")
		}
		want, err := client.Usage(ctx, id(1), f.deletedPolicy)
		must(t, err)
		if u.Attachments == nil || uint64(*u.Attachments) != want.ChargedBytes || u.Total == nil || *u.Total != u.Content+u.History+u.Comments+*u.Attachments || u.Unused != nil || u.RemoveAt != nil {
			t.Fatalf("usage %+v want %+v", u, want)
		}
		return want.ChargedBytes
	}
	if empty := checkStorage(); empty != 0 {
		t.Fatal(empty)
	}
	digest := sha256.Sum256(src)
	before, err := slots.Attach(ctx, slot, &digest, nativePage{f.Server}, client)
	must(t, err)
	if charged := checkStorage(); charged == 0 {
		t.Fatal("no allocation after attach")
	}
	html := func(full, short string) string {
		return `<h1>Rekey</h1>é<img src="colab-attachment:` + full + `"><img src="colab-attachment:` + short + `">🦀`
	}
	old := before.Descriptor.AttachmentID
	_, err = Edit(ctx, f.root, f.exe, id(1), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Source: html(old, old[:8])}, nil
	})
	must(t, err)
	mounts := mount.New(mount.Config{Root: f.root, Origin: "http://127.0.0.1:51234", Prefix: "/r/abcdefghijklmnop"})
	defer mounts.Shutdown()
	if !mounts.DeviceEvent(ctx, object{"type": "device.revoked", "deviceId": id(2), "grantRevision": 2}) {
		t.Fatal("Remote callback refused")
	}
	// A file is sealed again once the page has its new key, never before.
	if got := f.rekeyPass(ctx); got != rekeySettled {
		t.Fatal(got)
	}
	_, err = f.owner.FreshKey(ctx, id(1))
	must(t, err)
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		v, err := f.attachmentView(ctx, id(1))
		must(t, err)
		cut, err := v.NativeAttachment(f.local.ID)
		must(t, err)
		if cut.Epoch != "2" || len(cut.Listed) != 1 {
			t.Fatal("expected a single descriptor throughout rotation")
		}
		current := cut.Listed[0]
		if current.Epoch == "2" {
			if current.AttachmentID == before.Descriptor.AttachmentID {
				t.Fatal("attachment ID reused")
			}
			if v.Content["html"] == html(current.AttachmentID, current.AttachmentID) {
				got, err := f.readAttachment(ctx, wire(t, AttachReadRequest{Version: 1, Page: id(1), Attachment: current.AttachmentID}))
				must(t, err)
				if got.(AttachmentRead).Bytes != encode(src) {
					t.Fatal("rekey changed file bytes")
				}
				break
			}
		} else if current != before.Descriptor {
			t.Fatal("unexpected intermediate descriptor")
		}
		select {
		case <-deadline.C:
			t.Fatal("attachment never moved to epoch 2")
		case <-tick.C:
		}
	}
}
