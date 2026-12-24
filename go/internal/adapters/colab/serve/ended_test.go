package serve

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

func (f *fixture) database(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

func (f *fixture) removeDevice(t *testing.T, n int) {
	t.Helper()
	f.request(t, "POST", "/.tmt/remote/device-events", wire(t, object{"type": "device.revoked", "deviceId": id(n), "grantRevision": 2}), http.Header{"Tmt-Device-Event": {"1"}}, 200)
}

func (f *fixture) unsigned(t *testing.T) int {
	t.Helper()
	list, err := f.owner.Store.Unsigned(t.Context(), f.owner.Key)
	must(t, err)
	return len(list)
}

func (f *fixture) signed(t *testing.T) {
	t.Helper()
	if settle(func() int { return f.unsigned(t) }, func(n int) bool { return n == 0 }) != 0 {
		t.Fatal("the statement never followed")
	}
}

// refusesStatements keeps the log as it is, as a stop after the first
// transaction of a removal does.
func (f *fixture) refusesStatements(t *testing.T) (allow func()) {
	t.Helper()
	db := f.database(t)
	_, err := db.Exec("CREATE TRIGGER full BEFORE INSERT ON membership_log BEGIN SELECT RAISE(ABORT,'full'); END")
	must(t, err)
	return func() {
		_, err := db.Exec("DROP TRIGGER full")
		must(t, err)
	}
}

func (f *fixture) epochOf(t *testing.T, page string) string {
	t.Helper()
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, page)
	must(t, err)
	return number(snap.Authority.Policy.Epoch)
}

// holders lists who was given a page's current key.
func (f *fixture) holders(t *testing.T, page string) (ids []string) {
	t.Helper()
	rows, err := f.database(t).Query("SELECT w.recipient FROM wraps w JOIN pages p ON p.page=w.page AND w.epoch=printf('%020d',p.epoch) WHERE p.page=?", page)
	must(t, err)
	defer rows.Close()
	for rows.Next() {
		var id string
		must(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	must(t, rows.Err())
	return ids
}

func (f *fixture) context(t *testing.T, n int) (c colabstore.DeviceContext) {
	t.Helper()
	must(t, json.Unmarshal([]byte(device(t, n).Get("Tmt-Device-Context")), &c))
	return c
}

// openedBy has devices open a page. That gives them the keys of every page.
func (f *fixture) openedBy(t *testing.T, page string, devices ...int) {
	t.Helper()
	for _, n := range devices {
		_, err := f.owner.Store.BootstrapOwner(t.Context(), f.owner.Key, f.context(t, n), page, 1, 0)
		must(t, err)
	}
}

func (f *fixture) refusesDevice(t *testing.T, n int) {
	t.Helper()
	f.request(t, "GET", "/api/pages", nil, device(t, n), 403)
	f.request(t, "POST", "/api/storage", []byte("{}"), device(t, n), 403)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if conn, _, err := websocket.Dial(ctx, "ws://localhost/sync", &websocket.DialOptions{HTTPClient: f.client, HTTPHeader: device(t, n), Subprotocols: []string{protocol}}); err == nil {
		conn.CloseNow()
		t.Fatal("a socket opened")
	}
}

// One statement names at most 512 stream ends, two for each page a device
// wrote. Removing a device that wrote more takes effect at once all the same,
// and the statement follows when a few pages have new keys.
func TestRemovingADeviceThatWroteMorePagesThanOneStatementHolds(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.register(t, 4)
	content, err := f.owner.NewContent(t.Context(), object{"html": "text", "meta": object{"title": "Page"}})
	must(t, err)
	const pages = colabstore.StatementCuts/2 + 3
	for n := range pages {
		must(t, f.owner.CreateChecked(t.Context(), id(1000+n), page.Writer{ID: id(2), Seed: [32]byte{2}}, content))
	}
	f.openedBy(t, id(1000), 2, 4)
	at := time.Now()
	f.removeDevice(t, 2)
	t.Log("answered after", time.Since(at))
	f.refusesDevice(t, 2)
	f.signed(t)
	catalog, err := f.Catalog(t.Context())
	must(t, err)
	epochs := map[string]int{}
	for _, p := range catalog.Pages {
		epochs[p.Epoch]++
	}
	if epochs["2"] != 3 || epochs["1"] != pages-3 {
		t.Fatal("only the pages that did not fit change their keys now", epochs)
	}
	for _, n := range []int{1000, 1002, 1003, 1000 + pages - 1} {
		v, err := f.owner.Read(t.Context(), id(n))
		if err != nil || v.Content["html"] != "text" {
			t.Fatal("a page lost what the device wrote", n, err)
		}
	}
	last := id(1000 + pages - 1)
	_, err = Edit(t.Context(), f.root, f.exe, last, colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Source: "next"}, nil
	})
	must(t, err)
	if held := f.holders(t, last); f.epochOf(t, last) != "2" || slices.Contains(held, id(2)) || !slices.Contains(held, id(4)) {
		t.Fatal("the edit was not stored under a new key", held)
	}
}

// The statement follows the removal in the background and moves the revision of
// every page. Whoever read the page or the list before it is told: an edit that
// was prepared on the old revision is refused, stores nothing and goes in when
// it is made again, and the list has another token.
func TestARemovalSignedLaterLosesNoEditAndNoListChange(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	f.register(t, 4)
	// The worker signs as a writer, so it waits for this lock.
	sign := sync.OnceFunc(f.writer.Unlock)
	f.writer.Lock()
	defer sign()
	f.removeDevice(t, 2)
	if changed, err := f.owner.FreshKey(t.Context(), id(1)); err != nil || !changed {
		t.Fatal(changed, err)
	}
	listed, err := f.Catalog(t.Context())
	must(t, err)
	if f.unsigned(t) != 1 {
		t.Fatal("the fixture signed the statement")
	}
	edit := func(meanwhile func()) error {
		_, err := Edit(t.Context(), f.root, f.exe, id(1), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
			meanwhile()
			return colabdecoder.ContentEdit{Source: "next"}, nil
		})
		return err
	}
	holds := func(html string) colabstore.CatalogPage {
		t.Helper()
		list, err := f.Catalog(t.Context())
		must(t, err)
		view, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		if view.Content["html"] != html || view.Revision != list.Pages[0].Revision || list.Token == listed.Token {
			t.Fatal("the page or the list is behind", view.Content["html"])
		}
		return list.Pages[0]
	}
	if err := edit(func() { sign(); f.signed(t) }); !errors.Is(err, ErrStaleBase) {
		t.Fatal("the edit is not told that the page moved", err)
	}
	moved := holds("first")
	if moved.Revision == listed.Pages[0].Revision || moved.ContentRevision != listed.Pages[0].ContentRevision {
		t.Fatal("the statement moves the revision and not the content")
	}
	must(t, edit(func() {}))
	holds("next")
	raw := wire(t, Management{Space: f.Space(), Page: id(1), Revision: listed.Revision, ID: colabmodel.NewGeneratedID(), Operation: "page.archive", Payload: encode([]byte(`{"pageId":"` + id(1) + `"}`))})
	if _, err := f.Server.manage(t.Context(), raw, ""); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal("a request for the old list was taken", err)
	}
	if holds("next").Archived {
		t.Fatal("a refused request changed the page")
	}
}

// A page that cannot change its key takes no edits. It stops neither the
// removal nor another page, and works again once its trouble is over.
func TestOnePageThatCannotChangeItsKeyHoldsUpNothingElse(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	f.register(t, 4)
	f.otherPage(t, 70)
	f.openedBy(t, id(70), 2, 4)
	db := f.database(t)
	_, err := db.Exec("UPDATE streams SET frozen=1 WHERE page=?", id(1))
	must(t, err)
	f.removeDevice(t, 2)
	f.refusesDevice(t, 2)
	f.signed(t)
	edit := func(id, text string) error {
		_, err := Edit(t.Context(), f.root, f.exe, id, colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
			return colabdecoder.ContentEdit{Source: text}, nil
		})
		return err
	}
	must(t, edit(id(70), "next"))
	if _, err := f.owner.FreshKey(t.Context(), id(1)); !errors.Is(err, page.ErrKeyStuck) || f.epochOf(t, id(1)) != "1" {
		t.Fatal("the page is not reported", err)
	}
	if err := edit(id(1), "next"); !errors.Is(err, page.ErrKeyStuck) {
		t.Fatal("the page took an edit, or does not say why not", err)
	}
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	f.send(t, c, "save", object{"operationId": id(82), "source": encode([]byte("next")), "baseSha256": digest([]byte("first")), "sourceSha256": digest([]byte("next"))})
	if got := receive(t, c, "saveresult"); got["state"] != "rejected" || got["code"] != "COLAB_UNAVAILABLE" {
		t.Fatal(got)
	}
	_, err = db.Exec("UPDATE streams SET frozen=0 WHERE page=?", id(1))
	must(t, err)
	must(t, edit(id(1), "next"))
	if f.epochOf(t, id(1)) != "2" || f.epochOf(t, id(70)) != "2" {
		t.Fatal("an edit kept an old key")
	}
}

// The first transaction of a removal is enough by itself. The statement that
// follows says how far the device had written, and nothing came in between.
func TestARemovalHoldsBeforeItsStatement(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	f.register(t, 4)
	w := page.Writer{ID: id(2), Seed: [32]byte{2}}
	opened := f.snapshot(t)
	append := func(seq uint64) error {
		fields := f.citing(t, opened, w, number(opened.Authority.PageHead.Revision))
		e := envelopeOf(t, fields, 1)
		e.Sequence = seq
		_, _, err := f.owner.Store.AppendDevice(t.Context(), f.owner.Key, f.context(t, 2), e, false)
		return err
	}
	must(t, append(1))
	ends := func() (cuts []colabmodel.StreamCut) {
		for _, cut := range f.snapshot(t).Cuts {
			if cut.StreamID == id(2) {
				cuts = slices.Concat(cuts, []colabmodel.StreamCut{cut})
			}
		}
		return cuts
	}
	wrote := ends()
	allow := f.refusesStatements(t)
	f.removeDevice(t, 2)
	f.refusesDevice(t, 2)
	if err := append(2); !errors.Is(err, colabstore.ErrDenied) {
		t.Fatal("a write was taken", err)
	}
	if f.unsigned(t) != 1 {
		t.Fatal("the fixture signed the statement")
	}
	allow()
	f.nudgeEnded()
	f.signed(t)
	snap := f.snapshot(t)
	if len(wrote) != 2 || !reflect.DeepEqual(ends(), wrote) || !snap.Authority.RevokedDevice(id(2)) {
		t.Fatal("something came in after the removal", wrote)
	}
	var raw []byte
	must(t, f.database(t).QueryRow("SELECT * FROM (SELECT envelope FROM membership_log ORDER BY revision DESC LIMIT 1)").Scan(&raw))
	statement, err := colabmodel.ParseStatementJSON(raw)
	must(t, err)
	signed, err := statement.VerifyNext(f.Space(), f.owner.Key.OwnerPublic(), &opened.Authority.Head)
	must(t, err)
	var cuts []string
	for _, cut := range wrote {
		raw, err := cut.Encode()
		must(t, err)
		cuts = slices.Concat(cuts, []string{encode(raw)})
	}
	var named []colabmodel.StatementCut
	must(t, json.Unmarshal(signed.Payload.(colabmodel.StatementDeviceRevoke).Cuts, &named))
	if len(named) != 2 || named[0].Cut != cuts[0] || named[1].Cut != cuts[1] {
		t.Fatal("the statement names other ends", named, cuts)
	}
	if err := append(2); !errors.Is(err, colabstore.ErrDenied) {
		t.Fatal("a write was taken", err)
	}
}

// The same for a sharing link: a reader's session, its open socket, its writes
// and every new key are refused while the log still lists the link, after the
// next start too, and in a backup made meanwhile.
func TestALinkIsRefusedBeforeItsStatement(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.create(t)
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	seed := [32]byte{5}
	reader := f.addLink(t, id(50), seed)
	granted := f.session(t, reader, 200)
	socket := f.dialReader(t, granted["token"].(string))
	must(t, socket.Write(t.Context(), websocket.MessageText, wire(t, object{"version": 1, "space": f.Space(), "page": id(1), "epoch": "1", "type": "hello", "device": granted["principal"], "membershipRevision": "0", "cursors": []any{}})))
	receive(t, socket, "catchup")
	writes := [32]byte{51}
	ack := f.manage(t, "link.add", object{"linkId": id(51), "role": "commenter", "pages": []string{id(1)}, "seed": encode(writes[:])})
	head := ack["membershipHead"].(object)
	hash, _ := colabmodel.Binary(head["statementHash"].(string), 32)
	chain, err := colabmodel.LinkDeviceChain(writes, f.Space(), id(51), head["revision"].(string), [32]byte(hash), colabmodel.LinkDoor)
	must(t, err)
	link, sign, err := colabmodel.LinkDevice(writes, f.Space(), id(51), colabmodel.LinkDoor)
	must(t, err)
	comment := func(f *fixture) error {
		opened := f.snapshot(t)
		a := opened.Authority
		obj, err := colabmodel.SealObject(colabmodel.ObjectContext{Space: a.Space, Page: a.Page, Epoch: number(a.Policy.Epoch), Kind: "update", Namespace: "own", AuthorDevice: link, MembershipRevision: a.Citation().Revision, StreamSeq: "1"}, opened.Secret, sign, []byte{0, 0})
		must(t, err)
		hash, err := obj.Hash()
		must(t, err)
		_, err = f.owner.Store.AppendLink(t.Context(), f.owner.Key, chain, colabstore.Envelope{Stream: colabstore.Stream{Page: a.Page, ID: link, Epoch: a.Policy.Epoch}, Namespace: colabstore.Own, Sequence: 1, Hash: hash, Bytes: obj.Bytes()}, readerNow())
		return err
	}
	must(t, comment(f))

	allow := f.refusesStatements(t)
	remove := func(link string) {
		t.Helper()
		c, err := f.Catalog(t.Context())
		must(t, err)
		code, body, err := Post(t.Context(), f.root, ManagementPath, wire(t, Management{Space: f.Space(), Page: id(1), Revision: c.Revision, ID: newTestID(t), Operation: "link.remove", Payload: encode(wire(t, object{"linkId": link, "pages": []string{id(1)}, "replacement": nil}))}))
		must(t, err)
		var answer struct{ Code string }
		must(t, json.Unmarshal(body, &answer))
		if code != 409 || answer.Code != "STOPPED" {
			t.Fatal("the answer does not say that the link has stopped", code, string(body))
		}
	}
	remove(id(50))
	remove(id(51))
	read, done := context.WithTimeout(t.Context(), 5*time.Second)
	defer done()
	for {
		if _, _, err := socket.Read(read); err != nil {
			if read.Err() != nil {
				t.Fatal("the open socket stayed")
			}
			break
		}
	}
	refused := func(f *fixture) {
		t.Helper()
		f.session(t, reader, 403)
		if err := comment(f); !errors.Is(err, colabstore.ErrDenied) {
			t.Fatal("a write was taken", err)
		}
		if n := f.unsigned(t); n != 2 {
			t.Fatal("unsigned removals", n)
		}
	}
	refused(f)
	saved := filepath.Join(t.TempDir(), "saved")
	_, err = backupOf(t, f.root, saved)
	must(t, err)

	f.Stop()
	must(t, <-f.done)
	f = serveAt(t, f.root, f.exe, "")
	refused(f)

	restored, err := os.MkdirTemp("/tmp", "cs-")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(restored) })
	must(t, os.Rename(filepath.Join(saved, "colab"), filepath.Join(restored, "colab")))
	copied := serveAt(t, restored, f.exe, "")
	refused(copied)
	if changed, err := copied.owner.FreshKey(t.Context(), id(1)); err == nil || changed {
		t.Fatal("the fixture signed the key change")
	}

	allow()
	// A page can change its key before the log says that the links are gone.
	changed, err := f.owner.FreshKey(t.Context(), id(1))
	must(t, err)
	if held := f.holders(t, id(1)); !changed || slices.Contains(held, id(50)) || slices.Contains(held, id(51)) || slices.Contains(held, link) || !slices.Contains(held, id(4)) {
		t.Fatal("who has the new key", changed, held)
	}
	f.nudgeEnded()
	f.signed(t)
	f.session(t, reader, 403)
	if _, err := f.owner.Read(t.Context(), id(1)); err != nil {
		t.Fatal("the page does not read after the statement", err)
	}
}

// Files are sealed with a page's key before the edit that names them.
func TestAFileForAPageThatChangesItsKeyIsSealedWithTheNewOne(t *testing.T) {
	for _, from := range []string{"command", "browser"} {
		t.Run(from, func(t *testing.T) {
			f := start(t)
			f.create(t)
			f.register(t, 2)
			f.register(t, 4)
			head := f.snapshot(t).Authority.PageHead
			f.removeDevice(t, 2)
			if from == "command" {
				cut, err := nativePage{f.Server}.Capture(t.Context(), id(1))
				must(t, err)
				if cut.Writer.Context.Epoch != "2" {
					t.Fatal("sealed with the old key")
				}
				return
			}
			p := peer{server: f.Server, device: f.context(t, 4)}
			check := p.objectAuthority(scope{f.Space(), id(1), "1"})
			if _, err := check(t.Context(), extobjects.MethodConfig, colabmodel.AttachmentDescriptor{}, ""); err != nil || f.epochOf(t, id(1)) != "1" {
				t.Fatal("reading changed the key", err)
			}
			base, err := colabmodel.MessageAttachmentFence(f.Space(), id(1), "1", number(head.Revision), head.Hash, id(4))
			must(t, err)
			d := colabmodel.AttachmentDescriptor{Space: f.Space(), Page: id(1), AuthorDevice: id(4), Epoch: "1", MembershipRevision: number(head.Revision), Source: colabmodel.AttachmentSource{Kind: "message", WriterID: id(4)}}
			if _, err := check(t.Context(), extobjects.MethodBegin, d, base); !errors.Is(err, objectchannel.ErrStale) || f.epochOf(t, id(1)) != "2" {
				t.Fatal("the upload went on under the old key", err)
			}
		})
	}
}

// Every way to store something with a page's key refuses a page that is due,
// whoever calls it.
func TestTheStoreTakesNothingUnderAKeyThatIsDue(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	f.register(t, 4)
	ctx := t.Context()
	for n := range 3 {
		_, err := Edit(ctx, f.root, f.exe, id(1), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
			return colabdecoder.ContentEdit{Source: fmt.Sprint("text ", n)}, nil
		})
		must(t, err)
	}
	f.removeDevice(t, 2)
	f.signed(t)
	v, err := f.owner.Read(ctx, id(1))
	must(t, err)
	pub, err := f.owner.PrepareContent(ctx, v, f.local, colabmodel.NewGeneratedID(), colabdecoder.ContentEdit{Source: "next"})
	must(t, err)
	_, _, publish := f.owner.Commit(ctx, pub)
	_, compact := f.owner.Compact(ctx, v, f.local, f.local.ID)
	opened := f.snapshot(t)
	_, _, appended := f.owner.Store.AppendDevice(ctx, f.owner.Key, f.context(t, 4), envelopeOf(t, f.citing(t, opened, page.Writer{ID: id(4), Seed: [32]byte{4}}, opened.Authority.Citation().Revision), 1), false)
	for name, err := range map[string]error{"publish": publish, "compact": compact, "append": appended, "discard history": f.owner.DiscardHistory(ctx, v, f.local, readerNow())} {
		if !errors.Is(err, colabstore.ErrKeyDue) {
			t.Errorf("%s: %v", name, err)
		}
	}
	db := f.database(t)
	_, err = db.Exec("DELETE FROM page_views")
	must(t, err)
	views := func() (n int) {
		t.Helper()
		snap := f.snapshot(t)
		must(t, f.owner.Store.RecordPageView(ctx, f.owner.Key, snap, "content", []byte("view")))
		must(t, db.QueryRow("SELECT count(*) FROM page_views").Scan(&n))
		return n
	}
	if views() != 0 {
		t.Error("a decoded copy was stored")
	}
	if changed, err := f.owner.FreshKey(ctx, id(1)); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if views() != 1 {
		t.Error("no decoded copy under the new key")
	}
}

// A page that is archived meanwhile still changes its key once it can be
// written again.
func TestAnArchivedPageChangesItsKeyAfterItIsBack(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	f.register(t, 4)
	f.manage(t, "page.archive", object{"pageId": id(1)})
	f.removeDevice(t, 2)
	f.signed(t)
	if changed, err := f.owner.FreshKey(t.Context(), id(1)); err != nil || changed {
		t.Fatal(changed, err)
	}
	f.manage(t, "page.unarchive", object{"pageId": id(1)})
	_, err := Edit(t.Context(), f.root, f.exe, id(1), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Source: "next"}, nil
	})
	must(t, err)
	if f.epochOf(t, id(1)) != "2" || slices.Contains(f.holders(t, id(1)), id(2)) {
		t.Fatal("the edit kept the old key")
	}
}

// Text that somebody typed before a removal, and that is not written back yet,
// is written back under the page's new key.
func TestTypedTextIsWrittenBackUnderTheNewKey(t *testing.T) {
	f := typedFixture(t)
	f.register(t, 2)
	f.openedBy(t, id(1), 2, 4)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(colabmodel.NewGeneratedID(), true)
	before := f.epochOf(t, id(1))
	tab.send(typing("Typed. "))
	tab.changed()
	f.removeDevice(t, 2)
	must(t, f.settle(t.Context(), ""))
	if got := f.reads(t, f.root); got != "Typed. Start." || formatOf(t, f.root) != colabstore.SchemaVersion {
		t.Fatal("the text was not written back", got)
	}
	if held := f.holders(t, id(1)); f.epochOf(t, id(1)) == before || slices.Contains(held, id(2)) || !slices.Contains(held, id(4)) {
		t.Fatal("the text was not stored under a new key", held)
	}
}

// A statement also names at most 512 checkpoints that a device made for
// others. Nothing makes them fewer, so such a removal is never signed. It holds
// without that, and the next removal is signed.
func TestARemovalThatIsNeverSignedHolds(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	f.register(t, 4)
	f.register(t, 5)
	f.openedBy(t, id(1), 2, 4, 5)
	db := f.database(t)
	for n := range colabstore.StatementCuts + 1 {
		hash := sha256.Sum256([]byte(strconv.Itoa(n)))
		_, err := db.Exec(`INSERT INTO checkpoints(page,epoch,stream,namespace,seq,hash,digest,head,payload,signer) VALUES(?,'1',?,'own',?,?,?,?,x'00',?)`,
			id(999), id(998), fmt.Sprintf("%020d", n+1), hash[:], hash[:], hash[:], id(2))
		must(t, err)
	}
	f.removeDevice(t, 2)
	f.removeDevice(t, 5)
	if n := settle(func() int { return f.unsigned(t) }, func(n int) bool { return n == 1 }); n != 1 {
		t.Fatal("the next removal is not signed", n)
	}
	f.refusesDevice(t, 2)
	f.refusesDevice(t, 5)
	_, err := Edit(t.Context(), f.root, f.exe, id(1), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Source: "next"}, nil
	})
	must(t, err)
	if held := f.holders(t, id(1)); slices.Contains(held, id(2)) || slices.Contains(held, id(5)) || !slices.Contains(held, id(4)) {
		t.Fatal("the edit was not stored under a new key", held)
	}
	due, err := f.owner.Store.KeyDue(t.Context(), id(1))
	must(t, err)
	if due || f.unsigned(t) != 1 {
		t.Fatal("the page is still due, or the fixture signed the removal")
	}
}

// A replacement that stopped halfway goes on when the same request comes again,
// or is refused as outdated once the removal's statement has followed by itself.
func TestReplacingALinkGoesOnAfterAStop(t *testing.T) {
	for name, followed := range map[string]bool{"before the statement": false, "after the statement": true} {
		t.Run(name, func(t *testing.T) {
			f := start(t)
			f.register(t, 2)
			f.create(t)
			f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
			reader := f.addLink(t, id(50), [32]byte{5})
			seed := [32]byte{6}
			c, err := f.Catalog(t.Context())
			must(t, err)
			replacement := object{"linkId": id(51), "role": "viewer", "pages": []string{id(1)}, "seed": encode(seed[:])}
			operation := newTestID(t)
			request := wire(t, Management{Space: f.Space(), Page: id(1), Revision: c.Revision, ID: operation, Operation: "link.remove", Payload: encode(wire(t, object{
				"linkId": id(50), "pages": []string{id(1)}, "replacement": replacement}))})
			ask := func() (int, string) {
				t.Helper()
				code, body, err := Post(t.Context(), f.root, ManagementPath, request)
				must(t, err)
				var answer struct{ Code string }
				must(t, json.Unmarshal(body, &answer))
				f.session(t, reader, 403)
				return code, answer.Code
			}
			added := func() bool {
				t.Helper()
				link, ok := f.snapshot(t).Authority.Principal("link", id(51))
				return ok && !link.Revoked
			}
			allow := f.refusesStatements(t)
			// Asked of the owner itself, so that the worker is not told and
			// the test says which of the two comes first.
			expected, _ := colabmodel.Decimal(c.Revision, false)
			if _, err := f.owner.ChangeLink(t.Context(), operation, expected, id(50), &colabstore.LinkSpec{ID: id(51), Role: "viewer", Pages: []string{id(1)}, Seed: seed}); !errors.Is(err, colabstore.ErrUnsigned) {
				t.Fatal("the fixture signed the statement", err)
			}
			allow()
			if !followed {
				if status, code := ask(); status != 200 || !added() {
					t.Fatal("the request did not go on", status, code)
				}
				return
			}
			f.nudgeEnded()
			f.signed(t)
			if status, code := ask(); status != 409 || code != "CONFLICT" || added() {
				t.Fatal("an outdated request was taken", status, code)
			}
			f.manage(t, "link.add", replacement)
			if !added() {
				t.Fatal("the owner cannot make a new link")
			}
		})
	}
}
