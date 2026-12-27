package serve

import (
	"context"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/objectchannel"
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

func TestStoppedAttachesDoNotKeepTheirPlaces(t *testing.T) {
	f := start(t)
	f.create(t)
	slots, err := f.slots()
	must(t, err)
	now := time.Now()
	stage := func(at time.Time) error {
		_, err := slots.Stage(id(1), "notes.txt", "", []byte("text"), uint64(at.UnixMilli()))
		return err
	}
	must(t, stage(now)) // one that still runs
	for !errors.Is(err, objectchannel.ErrFull) {
		must(t, err)
		err = stage(now.Add(-time.Hour))
	}
	f.tendFiles(t.Context(), now)
	left, err := slots.Pending()
	must(t, err)
	if len(left) != 1 {
		t.Fatal(left)
	}
	must(t, stage(now))
}

// Remote is away when the page is deleted. Its files go once it is back.
func TestADeletedPagesFilesGoWhenRemoteIsBack(t *testing.T) {
	f, attach := withFiles(t)
	attach("notes.txt", []byte("text"))
	client, _ := f.objects.Current()
	charged := func(client *objectchannel.Client) uint32 {
		t.Helper()
		used, err := client.Usage(t.Context(), id(1), func(context.Context, string) (objectchannel.Policy, error) {
			return objectchannel.Policy{Space: f.Space()}, nil
		})
		must(t, err)
		return used.Entries
	}
	if charged(client) != 1 {
		t.Fatal("no file")
	}
	f.tendFiles(t.Context(), time.Now())
	if charged(client) != 1 {
		t.Fatal("the file of a page that is there went")
	}
	// Its deletion is on record, and nothing was asked of Remote for it.
	c, err := f.Catalog(t.Context())
	must(t, err)
	_, err = f.commitManagement(t.Context(), wire(t, Management{Space: f.Space(), Page: id(1), Revision: c.Revision, ID: newTestID(t), Operation: "page.delete", Payload: encode(wire(t, object{"pageId": id(1)}))}), "", "")
	must(t, err)
	f.tendFiles(t.Context(), time.Now())
	if left := charged(client); left != 0 {
		t.Fatal(left)
	}
	if after := f.files.after; after == 0 || len(f.files.failed) != 0 {
		t.Fatalf("%+v", f.files)
	}
}

// One page whose files cannot go does not hold up a page that is deleted later.
func TestAFailedRemovalDelaysOnlyItsOwnPage(t *testing.T) {
	f, _ := withFiles(t)
	drop := func(n int) {
		t.Helper()
		must(t, f.owner.Create(t.Context(), id(n), f.local, object{"html": "", "meta": object{"title": "Other", "pageType": "blocks"}, "blocks": object{}}))
		c, err := f.Catalog(t.Context())
		must(t, err)
		_, err = f.commitManagement(t.Context(), wire(t, Management{Space: f.Space(), Page: id(n), Revision: c.Revision, ID: newTestID(t), Operation: "page.delete", Payload: encode(wire(t, object{"pageId": id(n)}))}), "", "")
		must(t, err)
	}
	now := time.Now()
	stuck := map[string]bool{id(61): true, id(63): true, id(64): true}
	pass := func(after time.Duration, want ...string) {
		t.Helper()
		asked := []string{}
		must(t, f.freeDeleted(t.Context(), now.Add(after), func(_ context.Context, page string) string {
			asked = append(asked, page)
			if stuck[page] {
				return "unknown"
			}
			return "freed"
		}))
		if !slices.Equal(asked, want) {
			t.Fatalf("after %v: %v, want %v", after, asked, want)
		}
	}
	drop(61)
	pass(0, id(61))
	drop(62)
	pass(time.Minute, id(62))
	pass(2 * time.Minute)
	// A new failure waits its own hour, just before an older one is due and just then.
	drop(64)
	pass(freeAgain-time.Minute, id(64))
	drop(63)
	pass(freeAgain, id(63), id(61))
	pass(freeAgain + time.Minute)
	clear(stuck)
	pass(2*freeAgain-time.Minute, id(64))
	pass(2*freeAgain, id(63), id(61))
	pass(4 * freeAgain)
}
