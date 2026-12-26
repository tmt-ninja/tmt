package page

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

var (
	ErrTeamTaken  = errors.New("COLAB_TEAM_TAKEN")
	ErrAgentTaken = errors.New("COLAB_AGENT_TAKEN")
)

func entry(obj *colabmodel.ObjectEnvelope, stream string) (colabstore.Envelope, error) {
	h, err := obj.Header()
	if err != nil {
		return colabstore.Envelope{}, err
	}
	c := h.Context
	epoch, _ := colabmodel.Decimal(c.Epoch, false)
	seq, _ := colabmodel.Decimal(c.StreamSeq, false)
	hash, err := obj.Hash()
	return colabstore.Envelope{Stream: colabstore.Stream{Page: c.Page, ID: stream, Epoch: epoch}, Namespace: colabstore.Namespace(c.Namespace), Sequence: seq, Hash: hash, Previous: c.PrevHash, Bytes: obj.Bytes()}, err
}
func writerContext(a *colabmodel.Authority, w Writer, ns string) colabmodel.ObjectContext {
	return colabmodel.ObjectContext{Space: a.Space, Page: a.Page, Epoch: number(a.Policy.Epoch), Kind: "update", Namespace: ns, AuthorDevice: w.ID, MembershipRevision: a.Citation().Revision}
}

func (o *Owner) Create(ctx context.Context, page string, w Writer, content Object) error {
	return o.CreateIn(ctx, page, w, content, "")
}

// CreateIn commits a new page, in project when one is named.
func (o *Owner) CreateIn(ctx context.Context, page string, w Writer, content Object, project string) error {
	c, err := o.NewContent(ctx, content)
	if err != nil {
		return err
	}
	return o.createChecked(ctx, page, w, c, project)
}

// NewContent is a new page's content after every check, with nothing committed.
type NewContent struct {
	shell  bool
	chunks [][]byte
}

// NewContent checks a new page's content in the decoder that checks every edit.
func (o *Owner) NewContent(ctx context.Context, content Object) (*NewContent, error) {
	chunks, err := o.Decoder.InitialUpdates(content, stopped(ctx))
	if err != nil {
		return nil, err
	}
	return &NewContent{object(content["meta"])["pageType"] == "shell", chunks}, nil
}

// CreateChecked commits a new page with content NewContent checked.
func (o *Owner) CreateChecked(ctx context.Context, page string, w Writer, c *NewContent) error {
	return o.createChecked(ctx, page, w, c, "")
}

func (o *Owner) createChecked(ctx context.Context, page string, w Writer, content *NewContent, project string) error {
	return o.Store.NewPage(ctx, o.Key, page, content.shell, project, func(a *colabmodel.Authority, secret [32]byte) ([]colabstore.Envelope, error) {
		return content.seal(a, w, secret)
	})
}

func (content *NewContent) seal(a *colabmodel.Authority, w Writer, secret [32]byte) ([]colabstore.Envelope, error) {
	c := writerContext(a, w, "content")
	var entries []colabstore.Envelope
	for i, chunk := range content.chunks {
		c.StreamSeq = number(uint64(i + 1))
		obj, err := colabmodel.SealObject(c, secret, w.Seed, chunk)
		if err != nil {
			return nil, err
		}
		e, err := entry(obj, w.ID)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
		c.PrevHash = e.Hash
	}
	return entries, nil
}

// CreateWithFiles commits a new page of blocks together with its files. seal
// makes each file for the page, whose key is new, and stores its bytes. Those are
// on the disk before the page is.
func (o *Owner) CreateWithFiles(ctx context.Context, page string, w Writer, content Object, seal func(c colabmodel.ObjectContext, secret [32]byte) ([]colabmodel.AttachmentDescriptor, error)) error {
	return o.Store.NewPage(ctx, o.Key, page, false, "", func(a *colabmodel.Authority, secret [32]byte) ([]colabstore.Envelope, error) {
		c := writerContext(a, w, "content")
		c.Kind, c.StreamSeq = "asset", "0"
		files, err := seal(c, secret)
		if err != nil {
			return nil, err
		}
		full, err := withFiles(content, files)
		if err != nil {
			return nil, err
		}
		checked, err := o.NewContent(ctx, full)
		if err != nil {
			return nil, err
		}
		return checked.seal(a, w, secret)
	})
}

func withFiles(content Object, files []colabmodel.AttachmentDescriptor) (Object, error) {
	if len(files) == 0 {
		return content, nil
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return nil, err
	}
	var list []any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err = d.Decode(&list); err != nil {
		return nil, err
	}
	out := maps.Clone(content)
	meta := maps.Clone(object(content["meta"]))
	meta["attachments"], out["meta"] = list, meta
	return out, nil
}

type Publication struct {
	base   *colabstore.PageSnapshot
	job    colabmodel.SignedJob
	packet []byte
	// Agent names who makes a command's edit, for a page's earlier texts.
	Agent string
}

func (p *Publication) Manifest() colabmodel.Manifest {
	m := p.job.Manifest
	m.Entries = slices.Clone(m.Entries)
	return m
}

// Updates returns the signed updates this publication appends, with their
// writer's certificate.
func (p *Publication) Updates() ([]colabstore.Envelope, *colabmodel.CertificateChain, error) {
	writer := p.base.Devices[p.job.Manifest.StreamID]
	if writer == nil {
		return nil, nil, ErrInvalid
	}
	updates, err := colabstore.JobUpdates(p.job, p.packet, writer)
	return updates, writer, err
}
func (o *Owner) Commit(ctx context.Context, p *Publication) ([]byte, colabstore.Accepted, error) {
	return o.Store.Publish(ctx, o.Key, p.base, p.job, p.packet)
}

// CommitBatch commits the update that lists a batch's pages, with its request.
func (o *Owner) CommitBatch(ctx context.Context, p *Publication, batch colabstore.Batch) ([]byte, colabstore.Accepted, error) {
	return o.Store.PublishBatch(ctx, o.Key, p.base, p.job, p.packet, batch)
}

// CommitTogether commits publications to several pages, all of them or none. A
// refusal comes back as the one outcome.
func (o *Owner) CommitTogether(ctx context.Context, all ...*Publication) ([]colabstore.Outcome, colabstore.Accepted, error) {
	joint := make([]colabstore.Joint, len(all))
	for i, p := range all {
		joint[i] = colabstore.Joint{Base: p.base, Job: p.job, Packet: p.packet}
	}
	raws, accepted, err := o.Store.PublishTogether(ctx, o.Key, joint)
	if err != nil {
		return nil, 0, err
	}
	outcomes := make([]colabstore.Outcome, len(raws))
	for i, raw := range raws {
		if err = json.Unmarshal(raw, &outcomes[i]); err != nil {
			return nil, 0, err
		}
	}
	return outcomes, accepted, nil
}
func (o *Owner) Status(ctx context.Context, p *Publication) ([]byte, error) {
	return o.Store.PublicationStatus(ctx, o.Key, p.job.Manifest)
}

// onlyFiles reports an edit that lists files and changes nothing that the page
// says. A shared page takes its new files home that way, before its text.
func onlyFiles(edit colabdecoder.ContentEdit) bool {
	body := object(edit.Structured["body"])
	ops, ok := body["ops"].([]any)
	return ok && edit.Structured["kind"] == "blocks" && len(ops) == 0 && body["attachments"] != nil
}

func (o *Owner) PrepareContent(ctx context.Context, v *View, w Writer, op string, edit colabdecoder.ContentEdit) (*Publication, error) {
	if edit.Structured["kind"] != "content" && !onlyFiles(edit) && o.Away.Has(v.snapshot.Authority.Page) {
		return nil, pageowner.ErrShared
	}
	if kind := edit.Structured["kind"]; kind != "content" && kind != "purge" && !onlyFiles(edit) && object(v.Content["meta"])["topicOf"] != nil {
		return nil, pageowner.ErrTopic
	}
	return o.withRoom(ctx, v, w, func(v *View) (*Publication, error) { return o.prepareContent(ctx, v, w, op, edit) })
}

func (o *Owner) prepareContent(ctx context.Context, v *View, w Writer, op string, edit colabdecoder.ContentEdit) (*Publication, error) {
	attachments := edit.Attachments
	if edit.Structured["kind"] == "blocks" {
		if value, ok := object(edit.Structured["body"])["attachments"]; ok {
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, ErrInvalid
			}
			change, err := colabmodel.ParseDocumentAttachmentChange(raw)
			if err != nil || len(change.Set)+len(change.Remove) == 0 {
				return nil, ErrInvalid
			}
			attachments = &change
		}
	}
	if attachments != nil {
		a := v.snapshot.Authority
		for _, d := range attachments.Set {
			if d.Space != a.Space || d.Page != a.Page || d.Epoch != number(a.Policy.Epoch) || !v.ownerDevice(d.AuthorDevice) {
				return nil, ErrInvalid
			}
			// Fold only admits authenticated own streams and checks their writer and scope.
			raw, err := json.Marshal(object(v.Own[d.AuthorDevice]["intents"])[d.AttachmentID])
			if err != nil {
				return nil, ErrInvalid
			}
			proof, err := colabmodel.ParseAttachmentPublication(raw)
			if err != nil || proof.Matches(d) != nil {
				return nil, ErrInvalid
			}
		}
	}
	switch edit.Structured["kind"] {
	case "workfields":
		fields := object(edit.Structured["body"])
		team, agent := str(fields["team"]), str(object(fields["agent"])["id"])
		if team != "" || agent != "" {
			ids, err := o.Store.Pages(ctx, o.Key)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				if id == v.snapshot.Authority.Page {
					continue
				}
				other, err := o.Read(ctx, id)
				if err != nil {
					return nil, err
				}
				meta := object(other.Content["meta"])
				if team != "" && meta["team"] == team {
					return nil, ErrTeamTaken
				}
				if agent != "" && object(meta["agent"])["id"] == agent {
					return nil, ErrAgentTaken
				}
			}
		}
	case "title", "icon":
		if !v.ownerDevice(w.ID) {
			return nil, ErrInvalid
		}
	}
	batch := v.batch
	if v.onlyFrom(w) {
		batch.OwnPage = v.snapshot.Authority.Page
	}
	updates, projected, err := o.Decoder.PrepareContent(batch, v.Content, edit, stopped(ctx))
	if err != nil || len(updates) == 0 {
		return nil, err
	}
	return prepare(v, w, op, "content", updates, str(projected["html"]))
}

type Record struct {
	Root  string `json:"root"`
	Key   string `json:"key"`
	Value Object `json:"value"`
}

func (o *Owner) PrepareOwn(ctx context.Context, v *View, w Writer, op string, records []Record) (*Publication, error) {
	return o.withRoom(ctx, v, w, func(v *View) (*Publication, error) { return o.prepareOwn(ctx, v, w, op, records) })
}

func (o *Owner) prepareOwn(ctx context.Context, v *View, w Writer, op string, records []Record) (*Publication, error) {
	for _, r := range records {
		if kind := r.Value["kind"]; object(v.Content["meta"])["topicOf"] != nil && (kind == "thread" || kind == "comment" || kind == "edit-lock") {
			return nil, pageowner.ErrTopic
		}
		if r.Value["kind"] == "thread-status" && !v.ownerDevice(w.ID) {
			return nil, ErrInvalid
		}
	}
	raw, err := json.Marshal(records)
	if err != nil {
		return nil, err
	}
	batch := colabdecoder.Batch{Namespace: "own", Updates: v.streams[w.ID][colabstore.Own], Records: raw}
	decoded, err := o.Decoder.Decode(batch, stopped(ctx))
	if err != nil {
		return nil, err
	}
	own := object(decoded.Projection)
	if !scoped(own, v.snapshot.Authority, w.ID) {
		return nil, ErrInvalid
	}
	threads := len(object(own["threads"]))
	for writer, roots := range v.Own {
		if writer != w.ID {
			threads += len(object(roots["threads"]))
		}
	}
	if threads > 1000 {
		return nil, colabstore.ErrCapacity
	}
	if reflect.DeepEqual(own, v.Own[w.ID]) {
		return nil, nil
	}
	return prepare(v, w, op, "own", [][]byte{decoded.Merged}, str(v.Content["html"]))
}
func (v *View) ownerDevice(id string) bool {
	return v.snapshot.OwnerDevice(id)
}
func prepare(v *View, w Writer, op, ns string, updates [][]byte, source string) (*Publication, error) {
	p := v.snapshot
	a := p.Authority
	cert, err := a.Writer(p.Devices[w.ID], w.ID, ns, a.Head.Revision, nil)
	if err != nil || cert.SigningKey != colabmodel.SigningPublicKey(w.Seed) || p.Revoked[w.ID] || p.Frozen {
		return nil, ErrInvalid
	}
	if err = v.admit(updates); err != nil {
		return nil, err
	}
	c := writerContext(a, w, ns)
	var seq uint64
	if st := p.Streams[w.ID]; st != nil {
		seq = st.Last
		c.PrevHash = st.Hash
	}
	var objects []*colabmodel.ObjectEnvelope
	for _, update := range updates {
		seq++
		c.StreamSeq = number(seq)
		obj, err := colabmodel.SealObject(c, p.Secret, w.Seed, update)
		if err != nil {
			return nil, err
		}
		c.PrevHash, err = obj.Hash()
		if err != nil {
			return nil, err
		}
		objects = append(objects, obj)
	}
	m := colabmodel.Manifest{OperationID: op, SpaceID: a.Space, PageID: a.Page, Epoch: c.Epoch, StreamID: w.ID, Kind: ns, Head: a.Citation(), BaseRevision: p.Revision}
	chain, err := p.Devices[w.ID].JSON()
	if err != nil {
		return nil, err
	}
	sourceHash := sha256.Sum256([]byte(source))
	chainHash := sha256.Sum256(chain)
	m.Evidence = &colabmodel.NativeEvidence{SourceSHA256: hex.EncodeToString(sourceHash[:]), ChainHash: binary(chainHash[:]), MemoryLimit: colabdecoder.MemoryLimit()}
	job, packet, err := colabmodel.SignPublication(m, objects, w.Seed)
	if err != nil {
		return nil, err
	}
	return &Publication{base: p, job: job, packet: packet}, nil
}
func (v *View) admit(updates [][]byte) error {
	u := v.tally("")
	added := 0
	for _, part := range updates {
		added += len(part)
	}
	if u.Updates+len(updates) > u.UpdateLimit || u.TailBytes+added > u.TailBytesLimit {
		id := v.snapshot.Authority.Page
		return fmt.Errorf("%w: page %s can retain at most %d changes or %d MiB of recent data, and they could not be combined to make room. Nothing was written. Run tmt colab page compact %s, which says what it left, and try again. If that does not help, keep the text with tmt colab export %s", errTailFull, id, u.UpdateLimit, u.TailBytesLimit>>20, id, id)
	}
	if u.StateBytes+added <= gzipLimit {
		return nil
	}
	if _, err := v.compressed(updates, gzipLimit); errors.Is(err, colabstore.ErrCapacity) {
		return ErrCompressedCapacity
	} else {
		return err
	}
}

// errTailFull reports a write past the page's limit of recent changes, which
// combining them makes room for.
var errTailFull = fmt.Errorf("%w", colabstore.ErrCapacity)

// ErrCompressedCapacity reports a write past the page's compressed limit,
// which only discarding the page's content history can make room for.
var ErrCompressedCapacity = fmt.Errorf("%w: the page's stored history is past its compressed limit", colabstore.ErrCapacity)

func (v *View) compressed(updates [][]byte, limit int) (int, error) {
	parts := [][]byte{v.batch.Baseline}
	parts = append(parts, v.batch.Updates...)
	for _, id := range slices.Sorted(maps.Keys(v.streams)) {
		parts = append(parts, v.streams[id][colabstore.Own]...)
	}
	return gzipSize(append(parts, updates...), limit)
}

func gzipSize(parts [][]byte, limit int) (int, error) {
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	for _, part := range parts {
		if _, err := writer.Write(part); err != nil {
			return 0, err
		}
		if limit > 0 && out.Len() > limit {
			return 0, colabstore.ErrCapacity
		}
	}
	if err := writer.Close(); err != nil {
		return 0, err
	}
	if limit > 0 && out.Len() > limit {
		return 0, colabstore.ErrCapacity
	}
	return out.Len(), nil
}

// LocalWrite freezes the signed job and original packet for one IPC submission.
func (p *Publication) LocalWrite() ([]byte, error) {
	chain, err := p.base.Devices[p.job.Manifest.StreamID].JSON()
	if err != nil {
		return nil, err
	}
	write := Object{"version": 2, "action": "write", "signedJob": p.job, "chain": binary(chain), "packet": binary(p.packet)}
	if p.Agent != "" {
		write["agent"] = p.Agent
	}
	return json.Marshal(write)
}

// NativeAttachment is what a root-local attach reads from one verified view:
// the current epoch key, the listed document attachments and the writer's own
// authenticated publication proofs.
type NativeAttachment struct {
	Epoch, Head string
	Base        string // the content a file is attached to, see ContentRevision
	Secret      [32]byte
	Source      [32]byte
	Blocks      bool
	Listed      []colabmodel.AttachmentDescriptor
	Proofs      []colabmodel.AttachmentPublication
	Sequence    uint64
}

// ContentRevision is what a file attached to this page is sealed for.
func (v *View) ContentRevision() (string, error) { return v.snapshot.ContentRevision() }

func (v *View) NativeAttachment(writer string) (NativeAttachment, error) {
	p := v.snapshot
	a := p.Authority
	if !a.Policy.Writable() || p.Frozen {
		return NativeAttachment{}, ErrInvalid
	}
	meta := object(v.Content["meta"])
	n := NativeAttachment{Epoch: number(a.Policy.Epoch), Head: number(a.PageHead.Revision), Secret: p.Secret, Source: sha256.Sum256([]byte(str(v.Content["html"]))), Blocks: meta["pageType"] == "blocks"}
	var err error
	if n.Base, err = p.ContentRevision(); err != nil {
		return NativeAttachment{}, err
	}
	if listed, ok := meta["attachments"]; ok {
		raw, err := json.Marshal(listed)
		if err != nil {
			return NativeAttachment{}, err
		}
		if n.Listed, err = colabmodel.ParseDocumentAttachments(raw); err != nil {
			return NativeAttachment{}, err
		}
	}
	for _, value := range object(v.Own[writer]["intents"]) {
		if object(value)["kind"] != "attachment-publication" {
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return NativeAttachment{}, err
		}
		proof, err := colabmodel.ParseAttachmentPublication(raw)
		if err != nil || proof.SenderDevice != writer {
			continue
		}
		n.Proofs = append(n.Proofs, proof)
	}
	if st := p.Streams[writer]; st != nil {
		n.Sequence = st.Last
	}
	return n, nil
}

// ErrStaleAttachment reports a document selector made at another revision.
var ErrStaleAttachment = errors.New("COLAB_STALE_BASE")

// ErrAttachmentMissing reports a selector whose message or attachment this
// page does not hold.
var ErrAttachmentMissing = errors.New("COLAB_STATE_MISSING")

// ResolveAttachment authenticates one selected attachment in this view: a
// document attachment listed at the selector's revision with its creator's
// own-stream proof, or a file of a live comment. Only current-epoch assets
// resolve.
func (v *View) ResolveAttachment(sel colabmodel.AttachmentSelector) (colabmodel.AttachmentDescriptor, error) {
	return v.resolveAttachment(sel, false)
}

// ResolveEarlierAttachment authenticates a current document attachment
// sealed under an earlier epoch, which the owner's re-seal reads once more.
func (v *View) ResolveEarlierAttachment(sel colabmodel.AttachmentSelector) (colabmodel.AttachmentDescriptor, error) {
	if sel.Kind != "document-current" {
		return colabmodel.AttachmentDescriptor{}, ErrInvalid
	}
	return v.resolveAttachment(sel, true)
}

func (v *View) resolveAttachment(sel colabmodel.AttachmentSelector, earlier bool) (colabmodel.AttachmentDescriptor, error) {
	var none colabmodel.AttachmentDescriptor
	if _, err := sel.JSON(); err != nil {
		return none, ErrInvalid
	}
	a := v.snapshot.Authority
	var list any
	switch sel.Kind {
	case "document-current":
		if sel.ContentRevision != v.Revision {
			return none, ErrStaleAttachment
		}
		list = object(v.Content["meta"])["attachments"]
	case "message":
		m := object(object(v.Own[sel.WriterID]["messages"])[sel.MessageID+":"+sel.MessageRevision])
		if len(m) == 0 {
			return none, ErrAttachmentMissing
		}
		if m["kind"] != "comment" || m["deleted"] != false || m["senderDevice"] != sel.WriterID || m["messageId"] != sel.MessageID || m["spaceId"] != a.Space || m["pageId"] != a.Page {
			return none, ErrInvalid
		}
		list = m["attachments"]
	default:
		return none, ErrInvalid
	}
	for _, value := range anyList(list) {
		raw, err := json.Marshal(value)
		if err != nil {
			return none, err
		}
		d, err := colabmodel.ParseAttachmentDescriptor(raw)
		if err != nil || d.AttachmentID != sel.AttachmentID {
			continue
		}
		hash, err := d.Hash()
		if err != nil || hex.EncodeToString(hash[:]) != sel.DescriptorHash || d.Space != a.Space || d.Page != a.Page {
			return none, ErrInvalid
		}
		if epoch, _ := colabmodel.Decimal(d.Epoch, false); earlier != (epoch != a.Policy.Epoch) || epoch == 0 || epoch > a.Policy.Epoch {
			return none, ErrInvalid
		}
		// The creator's proof lives in its own stream of the epoch it was
		// sealed in, which this epoch's fold no longer reads. An earlier
		// descriptor stays authenticated by the signed list that carried it
		// across the advance, admitted with that proof when it was added.
		if sel.Kind == "document-current" && !earlier {
			raw, err := json.Marshal(object(v.Own[d.AuthorDevice]["intents"])[d.AttachmentID])
			if err != nil {
				return none, ErrInvalid
			}
			proof, err := colabmodel.ParseAttachmentPublication(raw)
			if err != nil || proof.Matches(d) != nil {
				return none, ErrInvalid
			}
		}
		return d, nil
	}
	return none, ErrAttachmentMissing
}

func anyList(v any) []any {
	list, _ := v.([]any)
	return list
}

// AttachmentCandidate is one attachment a page lists, in export order.
type AttachmentCandidate struct {
	Source     string
	Selector   colabmodel.AttachmentSelector
	Descriptor colabmodel.AttachmentDescriptor
}

// AttachmentCandidates lists the document attachments, then each writer's
// live current-epoch comment files by (message, revision), as the export
// and the browser order them. Unparsable entries are left out.
func (v *View) AttachmentCandidates() []AttachmentCandidate {
	a := v.snapshot.Authority
	var out []AttachmentCandidate
	add := func(source string, value any, sel colabmodel.AttachmentSelector) {
		raw, err := json.Marshal(value)
		if err != nil {
			return
		}
		d, err := colabmodel.ParseAttachmentDescriptor(raw)
		if err != nil {
			return
		}
		hash, err := d.Hash()
		if err != nil {
			return
		}
		sel.AttachmentID, sel.DescriptorHash = d.AttachmentID, hex.EncodeToString(hash[:])
		out = append(out, AttachmentCandidate{source, sel, d})
	}
	for _, value := range anyList(object(v.Content["meta"])["attachments"]) {
		add("document", value, colabmodel.AttachmentSelector{Kind: "document-current", ContentRevision: v.Revision})
	}
	writers := make([]string, 0, len(v.Own))
	for writer := range v.Own {
		writers = append(writers, writer)
	}
	slices.Sort(writers)
	epoch := number(a.Policy.Epoch)
	for _, writer := range writers {
		type live struct {
			id       string
			revision uint64
			message  Object
		}
		var messages []live
		for key, value := range object(v.Own[writer]["messages"]) {
			id, revision, ok := strings.Cut(key, ":")
			m := object(value)
			n, err := strconv.ParseUint(revision, 10, 64)
			if !ok || err != nil || m["kind"] != "comment" || m["deleted"] != false || m["senderDevice"] != writer || m["messageId"] != id || m["revision"] != revision || m["spaceId"] != a.Space || m["pageId"] != a.Page || m["epoch"] != epoch {
				continue
			}
			messages = append(messages, live{id, n, m})
		}
		slices.SortFunc(messages, func(x, y live) int {
			if c := strings.Compare(x.id, y.id); c != 0 {
				return c
			}
			return cmp.Compare(x.revision, y.revision)
		})
		for _, m := range messages {
			for _, file := range anyList(m.message["attachments"]) {
				add("message", file, colabmodel.AttachmentSelector{Kind: "message", WriterID: writer, MessageID: m.id, MessageRevision: str(m.message["revision"])})
			}
		}
	}
	return out
}

// AttachmentSelectors lists the attachments whose ID starts with prefix.
func (v *View) AttachmentSelectors(prefix string) []colabmodel.AttachmentSelector {
	var out []colabmodel.AttachmentSelector
	for _, c := range v.AttachmentCandidates() {
		if strings.HasPrefix(c.Selector.AttachmentID, prefix) {
			out = append(out, c.Selector)
		}
	}
	return out
}

// EarlierAttachmentKey returns the retained key of the earlier epoch an
// asset resolved by ResolveEarlierAttachment was sealed under.
func (o *Owner) EarlierAttachmentKey(ctx context.Context, v *View, d colabmodel.AttachmentDescriptor) ([32]byte, [32]byte, error) {
	chain := v.snapshot.Devices[d.AuthorDevice]
	epoch, ok := colabmodel.Decimal(d.Epoch, false)
	if chain == nil || !ok {
		return [32]byte{}, [32]byte{}, ErrInvalid
	}
	cert, err := chain.Certificate()
	if err != nil || cert.DeviceID != d.AuthorDevice {
		return [32]byte{}, [32]byte{}, ErrInvalid
	}
	secret, err := o.Store.EarlierSecret(ctx, o.Key, v.snapshot.Authority.Page, epoch)
	return secret, cert.SigningKey, err
}

// AttachmentKey returns the current epoch's key and the author's signing key
// for a resolved current-epoch asset.
func (v *View) AttachmentKey(d colabmodel.AttachmentDescriptor) ([32]byte, [32]byte, error) {
	p := v.snapshot
	chain := p.Devices[d.AuthorDevice]
	if chain == nil || d.Epoch != number(p.Authority.Policy.Epoch) {
		return [32]byte{}, [32]byte{}, ErrInvalid
	}
	cert, err := chain.Certificate()
	if err != nil || cert.DeviceID != d.AuthorDevice {
		return [32]byte{}, [32]byte{}, ErrInvalid
	}
	return p.Secret, cert.SigningKey, nil
}

// ResolveHistoricalMessage reopens the signed message in its original
// epoch. A selector supplies no epoch, so search only the retained wrap
// window, checking current owner admission and the live cut on every read.
func (o *Owner) ResolveHistoricalMessage(ctx context.Context, device colabstore.DeviceContext, page string, live uint64, revision string, sel colabmodel.AttachmentSelector) (colabmodel.AttachmentDescriptor, error) {
	var none colabmodel.AttachmentDescriptor
	if sel.Kind != "message" || live < 2 {
		return none, ErrAttachmentMissing
	}
	for epoch := live - 1; epoch > 0 && live-epoch < 64; epoch-- {
		p, rev, err := o.Store.OwnerHistory(ctx, o.Key, device, page, live, epoch)
		if err != nil {
			return none, err
		}
		if rev != revision {
			return none, ErrStaleAttachment
		}
		if p.Streams[sel.WriterID] == nil {
			continue
		}
		v, err := o.foldSnapshot(ctx, p)
		if err != nil {
			return none, err
		}
		d, err := v.ResolveAttachment(sel)
		if !errors.Is(err, ErrAttachmentMissing) {
			return d, err
		}
	}
	return none, ErrAttachmentMissing
}
