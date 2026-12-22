package serve

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

func (f *fixture) snapshot(t *testing.T) *colabstore.PageSnapshot {
	t.Helper()
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	return snap
}

func (f *fixture) otherPage(t *testing.T, n int) {
	t.Helper()
	must(t, f.owner.Create(t.Context(), id(n), f.local, object{"html": "x", "meta": object{"title": "Other"}}))
}

// citing seals one comment-stream update of a writer under the given page and
// returns its append fields.
func (f *fixture) citing(t *testing.T, snap *colabstore.PageSnapshot, w page.Writer, revision string) object {
	t.Helper()
	obj, err := colabmodel.SealObject(colabmodel.ObjectContext{Space: f.Space(), Page: id(1), Epoch: number(snap.Authority.Policy.Epoch), Kind: "update", Namespace: "own", AuthorDevice: w.ID, MembershipRevision: revision, StreamSeq: "1"}, snap.Secret, w.Seed, []byte("opaque update"))
	must(t, err)
	hash, err := obj.Hash()
	must(t, err)
	return object{"streamId": w.ID, "seq": "1", "envelopeHash": encode(hash[:]), "envelope": encode(obj.Bytes())}
}

func cited(t *testing.T, frame object) uint64 {
	t.Helper()
	raw, ok := colabmodel.Binary(frame["envelope"].(string), 1<<20)
	if !ok {
		t.Fatal(frame)
	}
	obj, err := colabmodel.ParseObjectBytes(raw)
	must(t, err)
	h, err := obj.Header()
	must(t, err)
	revision, ok := colabmodel.Decimal(h.Context.MembershipRevision, false)
	if !ok {
		t.Fatal(h)
	}
	return revision
}

// An open page holds the log up to the last statement it was sent. After other
// pages are created, an edit still cites a statement that page has, and the
// page's own comment is taken, all on the connection it opened with (#8178).
func TestAnOpenPageFollowsEditsAfterOtherPagesAreCreated(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	opened := f.snapshot(t)
	f.otherPage(t, 70)
	f.otherPage(t, 71)
	f.managePage(t, id(70), "page.history", object{"pageId": id(70), "mode": "current"})
	now := f.snapshot(t)
	if now.Authority.Head.Revision <= opened.Authority.Head.Revision || now.Revision != opened.Revision {
		t.Fatal("other pages moved the page revision", opened.Authority.Head.Revision, now.Authority.Head.Revision)
	}

	f.send(t, c, "save", object{"operationId": id(82), "source": encode([]byte("next")), "baseSha256": digest([]byte("first")), "sourceSha256": digest([]byte("next"))})
	if got := receive(t, c, "saveresult"); got["state"] != "committed" || got["revision"] != f.snapshot(t).Revision {
		t.Fatal(got)
	}
	frame := receive(t, c, "broadcast")
	if got := cited(t, frame); got > opened.Authority.Head.Revision {
		t.Fatalf("the edit cites revision %d, and the page has %d", got, opened.Authority.Head.Revision)
	}
	fields := f.citing(t, opened, page.Writer{ID: id(4), Seed: [32]byte{4}}, number(opened.Authority.PageHead.Revision))
	f.send(t, c, "append", fields)
	if receive(t, c, "receipt")["envelopeHash"] != fields["envelopeHash"] {
		t.Fatal("wrong receipt")
	}
}

// A write is decided by the newest log, whatever it cites: one that cites a
// revision from before a change to its page or its writer is never stored.
func TestAWriteFromBeforeAChangeToThePageOrItsWriterIsRefused(t *testing.T) {
	for _, row := range []struct {
		name   string
		change func(*testing.T, *fixture)
		want   error
	}{
		{"its own revocation", func(t *testing.T, f *fixture) { f.revoke(t, 4) }, colabstore.ErrDenied},
		{"another device's revocation", func(t *testing.T, f *fixture) { f.revoke(t, 5) }, colabstore.ErrResync},
		{"an epoch advance", func(t *testing.T, f *fixture) {
			v, err := f.owner.Read(t.Context(), id(1))
			must(t, err)
			_, err = f.owner.AdvanceEpoch(t.Context(), v, id(51), readerNow())
			must(t, err)
		}, colabstore.ErrStaleEpoch},
		{"an archive", func(t *testing.T, f *fixture) { f.manage(t, "page.archive", object{"pageId": id(1)}) }, colabstore.ErrDenied},
		{"a change to the page's history", func(t *testing.T, f *fixture) {
			f.manage(t, "page.history", object{"pageId": id(1), "mode": "current"})
		}, colabstore.ErrResync},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := start(t)
			f.create(t)
			f.register(t, 4)
			f.register(t, 5)
			opened := f.snapshot(t)
			row.change(t, f)
			f.otherPage(t, 70)
			var context colabstore.DeviceContext
			must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &context))
			fields := f.citing(t, opened, page.Writer{ID: id(4), Seed: [32]byte{4}}, number(opened.Authority.PageHead.Revision))
			_, _, err := f.owner.Store.AppendDevice(t.Context(), f.owner.Key, context, envelopeOf(t, fields, opened.Authority.Policy.Epoch), false)
			if !errors.Is(err, row.want) {
				t.Fatal(err)
			}
		})
	}
}

func (f *fixture) revoke(t *testing.T, n int) {
	t.Helper()
	before := f.snapshot(t).Authority.Head.Revision
	f.request(t, "POST", "/.tmt/remote/device-events", wire(t, object{"type": "device.revoked", "deviceId": id(n), "grantRevision": 2}), http.Header{"Tmt-Device-Event": {"1"}}, 200)
	after := settle(func() uint64 { return f.snapshot(t).Authority.Head.Revision }, func(now uint64) bool { return now > before })
	if after == before {
		t.Fatal("the revocation is not in the log")
	}
}

func envelopeOf(t *testing.T, fields object, epoch uint64) colabstore.Envelope {
	t.Helper()
	raw, _ := colabmodel.Binary(fields["envelope"].(string), 1<<20)
	hash, _ := colabmodel.Binary(fields["envelopeHash"].(string), 32)
	return colabstore.Envelope{Stream: colabstore.Stream{Page: id(1), ID: fields["streamId"].(string), Epoch: epoch}, Namespace: colabstore.Own, Sequence: 1, Hash: [32]byte(hash), Bytes: raw}
}

// A link visitor's comment is taken after another page is created, and refused
// once the link is gone, whatever revision it cites.
func TestALinkVisitorCommentsAfterAnotherPageIsCreated(t *testing.T) {
	for _, row := range []struct {
		name    string
		removed bool
		want    error
	}{{"another page", false, nil}, {"the link removed", true, colabstore.ErrDenied}} {
		t.Run(row.name, func(t *testing.T) {
			f := start(t)
			f.register(t, 2)
			f.create(t)
			f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
			seed := [32]byte{51}
			ack := f.manage(t, "link.add", object{"linkId": id(51), "role": "commenter", "pages": []string{id(1)}, "seed": encode(seed[:])})
			head := ack["membershipHead"].(object)
			hash, _ := colabmodel.Binary(head["statementHash"].(string), 32)
			chain, err := colabmodel.LinkDeviceChain(seed, f.Space(), id(51), head["revision"].(string), [32]byte(hash), colabmodel.LinkDoor)
			must(t, err)
			link, sign, err := colabmodel.LinkDevice(seed, f.Space(), id(51), colabmodel.LinkDoor)
			must(t, err)
			opened := f.snapshot(t)
			if row.removed {
				f.manage(t, "link.remove", object{"linkId": id(51), "pages": []string{id(1)}, "replacement": nil})
			}
			f.otherPage(t, 70)
			fields := f.citing(t, opened, page.Writer{ID: link, Seed: sign}, number(opened.Authority.PageHead.Revision))
			_, err = f.owner.Store.AppendLink(t.Context(), f.owner.Key, chain, envelopeOf(t, fields, opened.Authority.Policy.Epoch), readerNow())
			if !errors.Is(err, row.want) {
				t.Fatal(err)
			}
		})
	}
}

// An upload is sealed for the page, so creating another page neither refuses
// it nor changes the authority its parts are checked against. A change that
// can concern the page or its writer refuses the rest of it.
func TestAnUploadGoesOnAfterAnotherPageIsCreated(t *testing.T) {
	for _, row := range []struct {
		name   string
		change func(*testing.T, *fixture)
	}{
		{"its own device's revocation", func(t *testing.T, f *fixture) { f.revoke(t, 4) }},
		{"another device's revocation", func(t *testing.T, f *fixture) { f.revoke(t, 5) }},
		{"a change to the page's history", func(t *testing.T, f *fixture) {
			f.manage(t, "page.history", object{"pageId": id(1), "mode": "current"})
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := start(t)
			f.create(t)
			f.register(t, 4)
			f.register(t, 5)
			p := peer{server: f.Server}
			must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &p.device))
			check := p.objectAuthority(scope{f.Space(), id(1), "1"})
			head := f.snapshot(t).Authority.PageHead
			base, err := colabmodel.MessageAttachmentFence(f.Space(), id(1), "1", number(head.Revision), head.Hash, id(4))
			must(t, err)
			d := colabmodel.AttachmentDescriptor{Space: f.Space(), Page: id(1), AuthorDevice: id(4), Epoch: "1", MembershipRevision: number(head.Revision), Source: colabmodel.AttachmentSource{Kind: "message", WriterID: id(4)}}
			before, err := check(t.Context(), extobjects.MethodBegin, d, base)
			must(t, err)
			f.otherPage(t, 70)
			after, err := check(t.Context(), extobjects.MethodPart, d, base)
			must(t, err)
			if before != after {
				t.Fatal("another page changed the upload's authority")
			}
			row.change(t, f)
			for _, method := range []extobjects.Method{extobjects.MethodPart, extobjects.MethodCommit} {
				if _, err = check(t.Context(), method, d, base); !errors.Is(err, objectchannel.ErrDenied) && !errors.Is(err, objectchannel.ErrStale) {
					t.Fatal("the upload went on", method, err)
				}
			}
		})
	}
}

// Agents create many pages, so a page nobody changed for a while is more than
// the append window behind the log. Writes to it cite the log head, an upload
// still cites the page head, and neither refuses the other.
func TestAPageFarBehindTheLogTakesEditsCommentsAndFiles(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	f.otherPage(t, 70)
	for n := range 260 {
		f.managePage(t, id(70), "page.history", object{"pageId": id(70), "mode": []string{"current", "shared"}[n%2]})
	}
	behind := f.snapshot(t).Authority
	if behind.Head.Revision-behind.PageHead.Revision <= 256 || behind.Citation() != behind.PublicationHead() {
		t.Fatal("the page is not outside the window", behind.Head.Revision, behind.PageHead.Revision)
	}

	// An edit and a comment, as an open page sends and receives them.
	c := f.dial(t, 4)
	c.SetReadLimit(frameLimit)
	f.hello(t, c, 4)
	f.send(t, c, "save", object{"operationId": id(82), "source": encode([]byte("next")), "baseSha256": digest([]byte("first")), "sourceSha256": digest([]byte("next"))})
	if got := receive(t, c, "saveresult"); got["state"] != "committed" || got["revision"] != f.snapshot(t).Revision {
		t.Fatal(got)
	}
	if got := cited(t, receive(t, c, "broadcast")); got != behind.Head.Revision {
		t.Fatal("the edit cites", got)
	}
	writer := page.Writer{ID: id(4), Seed: [32]byte{4}}
	var context colabstore.DeviceContext
	must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &context))
	old := envelopeOf(t, f.citing(t, f.snapshot(t), writer, number(behind.PageHead.Revision)), 1)
	if _, _, err := f.owner.Store.AppendDevice(t.Context(), f.owner.Key, context, old, false); !errors.Is(err, colabstore.ErrResync) {
		t.Fatal("a citation outside the window was taken", err)
	}
	f.comment(t, writer, 1_000_000) // Beyond the operation IDs used above.

	// A browser's upload, with another page created on the way.
	p := peer{server: f.Server}
	p.device = context
	check := p.objectAuthority(scope{f.Space(), id(1), "1"})
	base, err := colabmodel.MessageAttachmentFence(f.Space(), id(1), "1", number(behind.PageHead.Revision), behind.PageHead.Hash, id(4))
	must(t, err)
	upload := colabmodel.AttachmentDescriptor{Space: f.Space(), Page: id(1), AuthorDevice: id(4), Epoch: "1", MembershipRevision: number(behind.PageHead.Revision), Source: colabmodel.AttachmentSource{Kind: "message", WriterID: id(4)}}
	_, err = check(t.Context(), extobjects.MethodBegin, upload, base)
	must(t, err)

	// The CLI's attach: the file is sealed, proven and listed on the page.
	native := nativePage{f.Server}
	cut, err := native.Capture(t.Context(), id(1))
	must(t, err)
	file := []byte("release notes")
	sealed, err := colabmodel.SealObject(cut.Writer.Context, cut.Writer.Secret, cut.Writer.SigningSeed, file)
	must(t, err)
	header, err := sealed.Header()
	must(t, err)
	hash, err := sealed.Hash()
	must(t, err)
	signature := sealed.Signature()
	d := colabmodel.AttachmentDescriptor{
		Version: 1, AttachmentID: id(80), Space: f.Space(), Page: id(1), Epoch: "1", Namespace: "content",
		ObjectID: header.ObjectID, AuthorDevice: f.local.ID, MembershipRevision: header.Context.MembershipRevision,
		Source:       colabmodel.AttachmentSource{Kind: "document", SourceDigest: fmt.Sprintf("%x", cut.Writer.SourceDigest)},
		EnvelopeHash: fmt.Sprintf("%x", hash), Signature: encode(signature[:]),
		PayloadSHA256: fmt.Sprintf("%x", sha256.Sum256(sealed.Bytes())), PayloadBytes: strconv.Itoa(len(sealed.Bytes())),
		PlaintextBytes: strconv.Itoa(len(file)), Filename: "notes.txt", MediaType: "text/plain",
	}
	f.otherPage(t, 71)
	_, err = check(t.Context(), extobjects.MethodCommit, upload, base)
	must(t, err)
	proven, err := d.Hash()
	must(t, err)
	must(t, native.PublishProof(t.Context(), cut.Writer.Base, colabmodel.AttachmentPublication{Version: 1, Kind: "attachment-publication", SpaceID: d.Space, PageID: d.Page, Epoch: d.Epoch, SenderDevice: d.AuthorDevice, MembershipRevision: d.MembershipRevision, AttachmentID: d.AttachmentID, DescriptorHash: fmt.Sprintf("%x", proven), Source: d.Source, BaseRevision: cut.Writer.Revision}))
	must(t, native.PublishList(t.Context(), id(1), cut.Writer.Base, cut.Writer.SourceDigest, colabmodel.DocumentAttachmentChange{Set: []colabmodel.AttachmentDescriptor{d}}))
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	got, err := v.ResolveAttachment(colabmodel.AttachmentSelector{Kind: "document-current", AttachmentID: d.AttachmentID, DescriptorHash: fmt.Sprintf("%x", proven), ContentRevision: v.Revision})
	if err != nil || got != d {
		t.Fatal("the file is not on the page", err)
	}
}
