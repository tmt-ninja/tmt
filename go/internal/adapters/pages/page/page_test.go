package page

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "__decoder" {
		os.Exit(colabdecoder.RunChild(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(colabpages.Twice(m, func(m interface{ Run() int }) int { return clitest.RunGuarded(m, false) }))
}
func id(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012x", i) }
func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	*Owner
	root         string
	local, other Writer
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := openSpace(t, t.TempDir())
	if pageowner.ForTests != nil {
		f.startPages(t)
	}
	for _, w := range []Writer{f.local, f.other} {
		enc, err := colabmodel.EncryptionPublicKey([32]byte{9})
		check(t, err)
		check(t, f.Store.RegisterOwnerDevice(t.Context(), f.Key, w.ID, colabmodel.SigningPublicKey(w.Seed), enc, colabmodel.MaxTimestamp))
	}
	check(t, f.Create(t.Context(), id(1), f.other, Object{"html": "first", "meta": Object{"title": "Page", "originalAuthor": "creator", "publisherAgent": "creator"}}))
	return f
}

// openSpace opens the space in a data folder, or makes it.
func openSpace(t *testing.T, root string) *fixture {
	t.Helper()
	key, err := colabstore.OpenKeyring(root)
	check(t, err)
	store, err := colabstore.Open(t.Context(), root, nil)
	check(t, err)
	exe, err := os.Executable()
	check(t, err)
	d, err := colabdecoder.NewOwner(exe)
	check(t, err)
	f := &fixture{&Owner{Store: store, Key: key, Decoder: d}, root, Writer{id(4), [32]byte{4}}, Writer{id(2), [32]byte{2}}}
	t.Cleanup(func() { f.Store.Close(); key.Close() })
	return f
}

// startPages opens the page store as a serve does at its start. A store that
// was open before stays as a crash leaves it.
func (f *fixture) startPages(t *testing.T) {
	t.Helper()
	key, err := pagestore.FindKeyFile(f.root, f.Key.SpaceID(), func(string) string { return "" }, "/nonexistent")
	check(t, err)
	store, err := pagestore.Open(t.Context(), f.root, f.Key.SpaceID(), key)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	unwritten, err := f.Store.Unwritten(t.Context())
	check(t, err)
	report := pageowner.ForTests
	if report == nil {
		report = func(err error) { t.Error(err) }
	}
	f.Pages = &Pages{Local: store, Set: pageowner.NewSet(store, f, unwritten, report), Writer: f.local}
	for _, id := range unwritten {
		check(t, f.WriteBack(t.Context(), id))
	}
}
func (f *fixture) read(t *testing.T) *View {
	t.Helper()
	v, err := f.Read(t.Context(), id(1))
	check(t, err)
	return v
}
func (f *fixture) commit(t *testing.T, p *Publication, want colabstore.Accepted) []byte {
	t.Helper()
	if p == nil {
		t.Fatal("unexpected noop")
	}
	raw, result, err := f.Commit(t.Context(), p)
	check(t, err)
	if result != want || !bytes.Contains(raw, []byte(`"status":"committed"`)) {
		t.Fatalf("commit %v %s", result, raw)
	}
	return raw
}
func (f *fixture) write(t *testing.T, w Writer, n int, text string, agent *string) *Publication {
	t.Helper()
	p, err := f.PrepareContent(t.Context(), f.read(t), w, id(n), colabdecoder.ContentEdit{Source: text, PublisherAgent: agent})
	check(t, err)
	f.commit(t, p, colabstore.New)
	return p
}

const vectors = "../../../../../extensions/tmt-colab/contracts/vectors/"

func TestOwnPublicationCommitsOnceReplaysExactlyAndReportsThroughStatus(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	var v struct {
		Thread      Object
		StatusCases []struct{ Actions []Object }
	}
	raw, err := os.ReadFile(vectors + "discussion-v1.json")
	check(t, err)
	check(t, json.Unmarshal(raw, &v))
	v.Thread["spaceId"] = f.Key.SpaceID()
	seed, err := f.PrepareOwn(ctx, f.read(t), f.other, id(6), []Record{{"threads", id(3) + ":1", v.Thread}})
	check(t, err)
	f.commit(t, seed, colabstore.New)
	var action Object
	for _, c := range v.StatusCases {
		if len(c.Actions) > 0 {
			action = c.Actions[0]
			break
		}
	}
	action["spaceId"] = f.Key.SpaceID()
	before := f.read(t)
	job, err := f.PrepareOwn(ctx, before, f.local, id(7), []Record{{"messages", id(10) + ":thread-status", action}})
	check(t, err)
	unknown, err := f.Status(ctx, job)
	check(t, err)
	if !bytes.Contains(unknown, []byte("unknown")) {
		t.Fatal(string(unknown))
	}
	first := f.commit(t, job, colabstore.New)
	if !bytes.Contains(first, []byte(`"count":1,"finalPosition":{"seq":"1"`)) || f.read(t).Content["html"] != before.Content["html"] {
		t.Fatal(string(first))
	}
	if !bytes.Equal(f.commit(t, job, colabstore.Replay), first) {
		t.Fatal("changed replay")
	}
	got, err := f.Status(ctx, job)
	check(t, err)
	if !bytes.Equal(got, first) {
		t.Fatal("status")
	}
	later := f.write(t, f.local, 8, "later source", nil)
	if later.Manifest().Entries[0].Seq != "2" || !bytes.Equal(f.commit(t, job, colabstore.Replay), first) {
		t.Fatal("refresh or duplicate write")
	}
}

func TestOriginalAuthorSurvivesNativeEditsCompactionReloadEpochAndExport(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	agent := "latest-agent"
	f.write(t, f.local, 8, "updated", &agent)
	if object(f.read(t).Content["meta"])["publisherAgent"] != agent {
		t.Fatal("publisher missing")
	}
	f.write(t, f.local, 9, "updated", nil)
	assertAuthor := func() {
		v := f.read(t)
		meta := object(v.Content["meta"])
		if meta["originalAuthor"] != "creator" || meta["publisherAgent"] != nil || v.Content["html"] != "updated" {
			t.Fatalf("changed view %v", v.Content)
		}
	}
	assertAuthor()
	count, err := f.Compact(ctx, f.read(t), f.local, f.local.ID)
	check(t, err)
	if count != 2 {
		t.Fatal(count)
	}
	check(t, f.Store.Close())
	f.Store, err = colabstore.Open(ctx, f.root, nil)
	check(t, err)
	assertAuthor()
	_, err = f.AdvanceEpoch(ctx, f.read(t), id(12), 2000000000000)
	check(t, err)
	assertAuthor()
	if f.read(t).snapshot.Authority.Policy.Epoch != 2 {
		t.Fatal("epoch")
	}
	bundle, err := f.read(t).Export(2000000000000, ExportAssets{})
	check(t, err)
	dir, err := bundle.Publish(t.TempDir())
	check(t, err)
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	check(t, err)
	var manifest Object
	check(t, json.Unmarshal(raw, &manifest))
	if _, ok := manifest["publisherAgent"]; ok || manifest["originalAuthor"] != "creator" {
		t.Fatal("exported author")
	}
}

func (f *fixture) replica(t *testing.T) *fixture {
	t.Helper()
	ctx := t.Context()
	check(t, f.Store.Close())
	root := t.TempDir()
	check(t, os.Mkdir(filepath.Join(root, "colab"), 0700))
	for _, name := range []string{"owner.key", "space.db"} {
		data, err := os.ReadFile(filepath.Join(f.root, "colab", name))
		check(t, err)
		check(t, os.WriteFile(filepath.Join(root, "colab", name), data, 0600))
	}
	var err error
	f.Store, err = colabstore.Open(ctx, f.root, nil)
	check(t, err)
	key, err := colabstore.ReadKeyring(root)
	check(t, err)
	store, err := colabstore.Open(ctx, root, nil)
	check(t, err)
	t.Cleanup(func() { key.Close(); store.Close() })
	return &fixture{&Owner{Store: store, Key: key, Decoder: f.Decoder}, root, f.other, f.local}
}
func TestStreamStartedFromCheckpointPairReadsExportsAndCompactsLikeOriginal(t *testing.T) {
	a := setup(t)
	ctx := t.Context()
	a.write(t, a.other, 10, "old 🐈\r\n<p>local</p>", nil)
	b := a.replica(t)
	foreign := a.local.ID
	appendText := func(f *fixture, op int, extra string) {
		t.Helper()
		f.write(t, f.local, op, str(f.read(t).Content["html"])+extra, nil)
	}
	for i := range 4 {
		appendText(a, 20+i, fmt.Sprintf("[%d]", i))
	}
	expected := a.read(t)
	_, err := a.Compact(ctx, expected, a.local, foreign)
	check(t, err)
	stream := a.read(t).snapshot.Streams[foreign]
	if stream.Last != 4 {
		t.Fatal(stream.Last)
	}
	pair := [2]colabstore.Envelope{stream.Checkpoints[colabstore.Content], stream.Checkpoints[colabstore.Own]}
	check(t, b.Store.CheckpointPair(ctx, b.Key, b.read(t).snapshot, pair, nil))
	export := func(v *View) string {
		bundle, err := v.Export(10, ExportAssets{})
		check(t, err)
		return string(bundle.File("page.html"))
	}
	if export(b.read(t)) != export(expected) || !strings.Contains(export(expected), "[3]") {
		t.Fatal("checkpoint lost text")
	}
	for i := range 4 {
		appendText(b, 30+i, fmt.Sprintf("<p>b%d</p>", i))
	}
	_, err = b.Compact(ctx, b.read(t), b.local, b.local.ID)
	check(t, err)
	n, err := b.Compact(ctx, b.read(t), b.local, foreign)
	check(t, err)
	if n != 0 || !reflect.DeepEqual(stream.Checkpoints, b.read(t).snapshot.Streams[foreign].Checkpoints) {
		t.Fatal("replaced tail-less pair")
	}
	appendText(a, 40, "[tail]")
	tail := a.read(t).snapshot.Streams[foreign].Updates
	if len(tail) != 1 || tail[0].Sequence != 5 {
		t.Fatal("tail position")
	}
	_, err = b.Store.Append(ctx, tail[0], true)
	check(t, err)
	after := b.read(t)
	source := str(after.Content["html"])
	for _, want := range []string{"[tail]", "[3]", "b3"} {
		if !strings.Contains(source, want) {
			t.Fatal(source)
		}
	}
	// The content checkpoint and its one-update tail merge away. The stream
	// never wrote its own namespace, which holds only the empty checkpoint the
	// pair needs, so as natively (owner_fold.rs) it adds nothing to the count.
	n, err = b.Compact(ctx, after, b.local, foreign)
	check(t, err)
	final := b.read(t)
	st := final.snapshot.Streams[foreign]
	if n != 2 || export(final) != source || len(st.Anchors) != 1 || st.Anchors[5].Hash != tail[0].Hash || len(st.Updates) != 0 {
		t.Fatal("foreign fold")
	}
}
func TestStalePublicationRetainsRejection(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	job, err := f.PrepareContent(ctx, f.read(t), f.local, id(22), colabdecoder.ContentEdit{Source: "obsolete"})
	check(t, err)
	f.write(t, f.other, 23, "current", nil)
	first, accepted, err := f.Commit(ctx, job)
	check(t, err)
	if accepted != colabstore.New || !bytes.Contains(first, []byte("COLAB_STALE_BASE")) {
		t.Fatal(string(first))
	}
	second, accepted, err := f.Commit(ctx, job)
	check(t, err)
	if accepted != colabstore.Replay || !bytes.Equal(first, second) || f.read(t).Content["html"] != "current" {
		t.Fatal("lost rejection")
	}
}

func TestStructuredPage(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	attr := Object{"writerId": f.local.ID, "timeMs": json.Number("100")}
	edit := func(n int, kind, action string, body Object) {
		t.Helper()
		e := colabdecoder.ContentEdit{Structured: Object{"kind": kind, "action": action, "body": body, "attribution": attr}}
		p, err := f.PrepareContent(ctx, f.read(t), f.local, id(n), e)
		check(t, err)
		f.commit(t, p, colabstore.New)
	}
	edit(30, "conversion", "page.convert", Object{"convertedAt": json.Number("99")})
	edit(31, "blocks", "block.batch", Object{"ops": []any{
		Object{"op": "insert", "id": id(70), "type": "paragraph", "text": "🎈hello"},
		Object{"op": "text", "id": id(70), "format": Object{"from": json.Number("1"), "to": json.Number("6"), "mark": "bold", "value": true}},
		Object{"op": "insert", "id": id(71), "type": "question", "text": "Ready?", "props": Object{"description": "Check the update", "kind": "short"}},
	}})
	edit(32, "blocks", "block.batch", Object{"ops": []any{Object{"op": "text", "id": id(70), "set": "🎈hello world", "base": "🎈hello"}}})
	view := f.read(t)
	if len(object(view.Content["meta"])["questions"].([]any)) != 1 {
		t.Fatal("missing question")
	}
	text := object(object(object(view.Content["blocks"])[id(70)])["text"])
	if text["s"] != "🎈hello world" || len(text["marks"].([]any)) != 1 {
		t.Fatal("format lost", text)
	}
	edit(33, "questions", "question.handle", Object{"id": id(71)})
	edit(34, "blocks", "block.batch", Object{"ops": []any{Object{"op": "reask", "id": id(71), "text": "Still ready?"}}})
	if object(object(f.read(t).Content["meta"])["questions"].([]any)[0])["state"] != "open" {
		t.Fatal("not reopened")
	}
	edit(35, "conversion", "page.revert", Object{})
	if f.read(t).Content["html"] != "first" {
		t.Fatal("legacy source changed")
	}
}

func TestTransitionReplayAndPolicy(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	base := f.read(t)
	first, err := f.AdvanceEpoch(ctx, base, id(9), 2000000000000)
	check(t, err)
	again, err := f.AdvanceEpoch(ctx, base, id(9), 2000000000000)
	check(t, err)
	if !bytes.Equal(first, again) || f.read(t).snapshot.Authority.Policy.Epoch != 2 {
		t.Fatal("rotated on replay")
	}
	if _, err = f.Transition(ctx, base, id(9), "page.archive", nil, nil); err == nil {
		t.Fatal("reused operation")
	}
	_, err = f.Transition(ctx, f.read(t), id(10), "page.share", Object{"mode": "public"}, nil)
	check(t, err)
	if !f.read(t).snapshot.Authority.Policy.Public {
		t.Fatal("share lost")
	}
	raw, err := f.AdvanceEpoch(ctx, f.read(t), id(11), 2000000000000)
	check(t, err)
	var receipt struct {
		Statements []json.RawMessage
		WrapLists  [][]json.RawMessage
	}
	check(t, json.Unmarshal(raw, &receipt))
	if len(receipt.Statements) != 2 || len(receipt.WrapLists) != 1 || len(receipt.WrapLists[0]) != 3 {
		t.Fatal("incomplete epoch receipt")
	}
	_, err = f.Transition(ctx, f.read(t), id(12), "page.archive", nil, nil)
	check(t, err)
	inactive := f.read(t)
	if _, err = f.PrepareContent(ctx, inactive, f.local, id(13), colabdecoder.ContentEdit{Source: "forbidden"}); err == nil {
		t.Fatal("archived page writable")
	}
	_, err = f.Transition(ctx, inactive, id(14), "page.unarchive", nil, nil)
	check(t, err)
	f.write(t, f.local, 15, "restored", nil)
}

func TestTemplateCopyPinsSourceRevision(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	p, err := f.PrepareContent(ctx, f.read(t), f.local, id(90), colabdecoder.ContentEdit{Structured: Object{"kind": "template", "action": "template.set", "body": Object{"name": "weekly", "description": "Brief"}, "attribution": Object{"writerId": f.local.ID, "timeMs": 5}}})
	check(t, err)
	f.commit(t, p, colabstore.New)
	templates, err := f.Templates(ctx, []string{id(1)})
	check(t, err)
	if len(templates) != 1 || templates[0].Name != "weekly" {
		t.Fatal(templates)
	}
	copyPage := func(n int) error {
		return f.Instantiate(ctx, templates[0], id(n), f.local, Object{"title": "Copy"}, func(source string, _ Object) (string, error) { return source, nil })
	}
	check(t, copyPage(95))
	v, err := f.Read(ctx, id(95))
	check(t, err)
	if v.Content["html"] != "first" || object(object(v.Content["meta"])["fromTemplate"])["revision"] != "v1:"+sha([]byte("first")) {
		t.Fatal(v.Content)
	}
	f.write(t, f.local, 96, "later", nil)
	if copyPage(97) != ErrInvalid {
		t.Fatal("stale template accepted")
	}
}

func TestDocumentSaveRequiresCreatorProofAndCommitsSourceWithDescriptors(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	raw, err := os.ReadFile(vectors + "block-attachments-v1.json")
	check(t, err)
	var fixture struct {
		Descriptor colabmodel.AttachmentDescriptor
	}
	check(t, json.Unmarshal(raw, &fixture))
	d := fixture.Descriptor
	d.Space, d.Page, d.AuthorDevice, d.AttachmentID = f.Key.SpaceID(), id(1), f.other.ID, id(80)
	d.Signature = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 64))
	source := "new document"
	d.Source.SourceDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
	h, err := d.Hash()
	check(t, err)
	base := f.read(t)
	edit := colabdecoder.ContentEdit{Source: source, Attachments: &colabmodel.DocumentAttachmentChange{Set: []colabmodel.AttachmentDescriptor{d}}}
	if _, err = f.PrepareContent(ctx, base, f.local, id(81), edit); err == nil {
		t.Fatal("accepted without proof")
	}
	proof := colabmodel.AttachmentPublication{Version: 1, Kind: "attachment-publication", SpaceID: d.Space, PageID: d.Page, Epoch: d.Epoch, SenderDevice: d.AuthorDevice, MembershipRevision: d.MembershipRevision, AttachmentID: d.AttachmentID, DescriptorHash: fmt.Sprintf("%x", h), Source: d.Source, BaseRevision: base.Revision}
	raw, err = json.Marshal(proof)
	check(t, err)
	var value Object
	check(t, json.Unmarshal(raw, &value))
	seed, err := f.PrepareOwn(ctx, base, f.other, id(82), []Record{{"intents", d.AttachmentID, value}})
	check(t, err)
	f.commit(t, seed, colabstore.New)
	edit.Attachments.Set[0].Filename = "other.png"
	if _, err = f.PrepareContent(ctx, f.read(t), f.local, id(83), edit); err == nil {
		t.Fatal("accepted changed descriptor")
	}
	edit.Attachments.Set[0] = d
	edit.Source = "different"
	if _, err = f.PrepareContent(ctx, f.read(t), f.local, id(84), edit); err == nil {
		t.Fatal("accepted changed source")
	}
	if v := f.read(t); v.Content["html"] != "first" || object(v.Content["meta"])["attachments"] != nil {
		t.Fatal("partial edit")
	}
	edit.Source = source
	job, err := f.PrepareContent(ctx, f.read(t), f.local, id(85), edit)
	check(t, err)
	f.commit(t, job, colabstore.New)
	v := f.read(t)
	list, _ := object(v.Content["meta"])["attachments"].([]any)
	if v.Content["html"] != source || len(list) != 1 || object(list[0])["attachmentId"] != d.AttachmentID {
		t.Fatal("missing saved attachment")
	}
	native, err := v.NativeAttachment(f.other.ID)
	check(t, err)
	if len(native.Listed) != 1 || native.Listed[0] != d || len(native.Proofs) != 1 || native.Proofs[0].AttachmentID != d.AttachmentID || native.Sequence == 0 || native.Source != sha256.Sum256([]byte(source)) {
		t.Fatalf("%+v", native)
	}
	sel := colabmodel.AttachmentSelector{Kind: "document-current", AttachmentID: d.AttachmentID, DescriptorHash: fmt.Sprintf("%x", h), ContentRevision: v.Revision}
	if got, err := v.ResolveAttachment(sel); err != nil || got != d {
		t.Fatal("listed attachment does not resolve", err)
	}
	if found := v.AttachmentSelectors(d.AttachmentID[:8]); len(found) != 1 || found[0] != sel {
		t.Fatal("prefix selector", found)
	}
	if found := v.AttachmentSelectors("ffffffff"); len(found) != 0 {
		t.Fatal("unrelated prefix", found)
	}
	if _, public, err := v.AttachmentKey(d); err != nil || public != colabmodel.SigningPublicKey(f.other.Seed) {
		t.Fatal("author key", err)
	}
	stale := sel
	stale.ContentRevision = base.Revision
	if _, err = v.ResolveAttachment(stale); !errors.Is(err, ErrStaleAttachment) {
		t.Fatal("stale selector", err)
	}
	forged := sel
	forged.DescriptorHash = strings.Repeat("0", 64)
	if _, err = v.ResolveAttachment(forged); !errors.Is(err, ErrInvalid) {
		t.Fatal("forged hash resolved", err)
	}
	// A message or attachment the page does not hold is missing, not forged.
	unknown := sel
	unknown.AttachmentID = id(99)
	if _, err = v.ResolveAttachment(unknown); !errors.Is(err, ErrAttachmentMissing) {
		t.Fatal("unknown attachment", err)
	}
	message := colabmodel.AttachmentSelector{Kind: "message", WriterID: f.local.ID, MessageID: id(98), MessageRevision: "1", AttachmentID: d.AttachmentID, DescriptorHash: sel.DescriptorHash}
	if _, err = v.ResolveAttachment(message); !errors.Is(err, ErrAttachmentMissing) {
		t.Fatal("unknown message", err)
	}
	edit.Attachments = &colabmodel.DocumentAttachmentChange{Remove: []string{d.AttachmentID}}
	job, err = f.PrepareContent(ctx, v, f.local, id(86), edit)
	check(t, err)
	f.commit(t, job, colabstore.New)
	if object(f.read(t).Content["meta"])["attachments"] != nil {
		t.Fatal("empty list retained")
	}
}

func TestLockPublicationFencesPreparedContent(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	base := f.read(t)
	patch, err := f.PrepareContent(ctx, base, f.local, id(30), colabdecoder.ContentEdit{Source: "obsolete"})
	check(t, err)
	records, err := base.LockRecords(f.other.ID, nil, Object{"id": id(31), "name": "Other"}, Object{"whole": true}, id(32))
	check(t, err)
	acquire, err := f.PrepareOwn(ctx, base, f.other, id(33), records)
	check(t, err)
	f.commit(t, acquire, colabstore.New)
	raw, _, err := f.Commit(ctx, patch)
	check(t, err)
	current := f.read(t)
	if !bytes.Contains(raw, []byte("COLAB_STALE_BASE")) || current.Content["html"] != "first" || current.EditLocks()[0]["lockId"] != id(32) {
		t.Fatal(string(raw), current.EditLocks())
	}
	records, err = current.LockRecords(f.local.ID, []string{id(32)}, nil, nil, "")
	check(t, err)
	release, err := f.PrepareOwn(ctx, current, f.local, id(34), records)
	check(t, err)
	f.commit(t, release, colabstore.New)
	locks := f.read(t).EditLocks()
	if len(locks) != 1 || locks[0]["released"] != true || locks[0]["revision"] != "2" || locks[0]["senderDevice"] != f.local.ID {
		t.Fatal(locks)
	}
}
