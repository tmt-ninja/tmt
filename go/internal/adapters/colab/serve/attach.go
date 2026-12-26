package serve

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

// Root-local attach: the CLI hands the serve a staged copy, and the serve
// seals it under its own writer, uploads it through the mounted object peer,
// proves the committed bytes and lists the descriptor on the page.
const (
	AttachStagePath = local + "attachment-stage"
	AttachPath      = local + "attachment-attach"
)

type attachSlots struct {
	once  sync.Once
	slots *objectchannel.Slots
	err   error
}

func (s *Server) slots() (*objectchannel.Slots, error) {
	s.attach.once.Do(func() {
		layout, err := extstate.OpenLayout(s.root, "colab", []string{"settings.json"})
		if err != nil {
			s.attach.err = err
			return
		}
		s.attach.slots, s.attach.err = objectchannel.OpenSlots(layout)
	})
	return s.attach.slots, s.attach.err
}

// Staged is the reply to a stage request.
type Staged struct {
	Slot string `json:"slot"`
}

// AttachedFile is the reply to an attach request.
type AttachedFile struct {
	AttachmentID   string          `json:"attachmentId"`
	DescriptorHash string          `json:"descriptorHash"`
	Filename       string          `json:"filename"`
	MediaType      string          `json:"mediaType"`
	PlaintextBytes uint64          `json:"plaintextBytes"`
	Reference      json.RawMessage `json:"reference"`
}

// takesFiles refuses a page whose text does not change here now.
func (s *Server) takesFiles(ctx context.Context, page string) error {
	if s.owner.Away.Has(page) {
		return pageowner.ErrShared
	}
	topic, err := s.owner.Store.TopicPage(ctx, page)
	if err == nil && topic {
		err = pageowner.ErrTopic
	}
	return err
}

func (s *Server) attachStage(ctx context.Context, body []byte) (any, error) {
	var req struct {
		Version  int    `json:"version"`
		Page     string `json:"page"`
		Filename string `json:"filename"`
		Source   string `json:"source"`
	}
	if strict(body, &req) != nil || req.Version != 1 || !colabmodel.ValidGeneratedID(req.Page) {
		return nil, colabstore.ErrInvalid
	}
	source, ok := colabmodel.Binary(req.Source, colabmodel.AttachmentPlaintextBytes)
	if !ok {
		return nil, colabstore.ErrCapacity
	}
	if err := s.takesFiles(ctx, req.Page); err != nil {
		return nil, err
	}
	v, err := s.attachmentView(ctx, req.Page)
	if err != nil {
		return nil, err
	}
	if _, err = v.NativeAttachment(s.local.ID); err != nil {
		return nil, err
	}
	slots, err := s.slots()
	if err != nil {
		return nil, err
	}
	id, err := slots.Stage(req.Page, req.Filename, "", source, uint64(time.Now().UnixMilli()))
	clear(source)
	if err != nil {
		return nil, err
	}
	return Staged{id}, nil
}

// attachBudget bounds one staged attach the serve finishes for its caller.
const attachBudget = 3 * time.Minute

func (s *Server) attachRun(ctx context.Context, body []byte) (any, error) {
	var req struct {
		Version int    `json:"version"`
		Page    string `json:"page"`
		Slot    string `json:"slot"`
		SHA256  string `json:"sha256,omitempty"`
	}
	if strict(body, &req) != nil || req.Version != 1 || !colabmodel.ValidGeneratedID(req.Page) {
		return nil, colabstore.ErrInvalid
	}
	var expected *[32]byte
	if req.SHA256 != "" {
		raw, err := hex.DecodeString(req.SHA256)
		if err != nil || len(raw) != 32 {
			return nil, colabstore.ErrInvalid
		}
		expected = (*[32]byte)(raw)
	}
	slots, err := s.slots()
	if err != nil {
		return nil, err
	}
	// A slot belongs to its page: an unknown slot, or another page's, is
	// refused before anything is published.
	if owner, ok := slots.PageOf(req.Slot); !ok || owner != req.Page {
		return nil, codedError{404, "COLAB_STATE_MISSING", colabstore.ErrInvalid}
	}
	if err := s.takesFiles(ctx, req.Page); err != nil {
		return nil, err
	}
	// A staged file is the serve's to finish: a caller that dies after
	// staging leaves an attach that completes on its own, bounded here.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attachBudget)
	defer cancel()
	client := s.objectClient(ctx)
	attached, err := slots.Attach(ctx, req.Slot, expected, nativePage{s}, client)
	if errors.Is(err, objectchannel.ErrStale) {
		return nil, errMovedPage
	}
	if err != nil {
		return nil, err
	}
	d := attached.Descriptor
	if d.Page != req.Page {
		return nil, colabstore.ErrInvalid
	}
	hash, err := d.Hash()
	if err != nil {
		return nil, err
	}
	reference, err := colabmodel.AttachmentSelector{Kind: "document-current", AttachmentID: d.AttachmentID, DescriptorHash: hex.EncodeToString(hash[:]), ContentRevision: attached.Revision}.JSON()
	if err != nil {
		return nil, err
	}
	size, _ := colabmodel.Decimal(d.PlaintextBytes, true)
	return AttachedFile{d.AttachmentID, hex.EncodeToString(hash[:]), d.Filename, d.MediaType, size, reference}, nil
}

// nativePage is the publication boundary for a root-local attach. Each write
// takes the serve's single writer and commits under the broadcast hub.
type nativePage struct{ s *Server }

// heldPage is the page for a caller that has the writer and has the page wait,
// so that nothing is written between its steps.
type heldPage struct{ nativePage }

func (h heldPage) Capture(ctx context.Context, id string) (objectchannel.Cut, error) {
	return h.capture(ctx, id)
}

func (h heldPage) PublishProof(ctx context.Context, base string, proofs ...colabmodel.AttachmentPublication) error {
	return h.publishProof(ctx, h.commitHeld, base, proofs)
}

func (h heldPage) PublishList(ctx context.Context, id, base string, source [32]byte, change colabmodel.DocumentAttachmentChange) error {
	return h.publishList(ctx, h.commitHeld, id, base, source, change)
}

type committing func(context.Context, string, func(*page.View) (*page.Publication, error)) error

// A read takes no lock: it folds one snapshot, and the decoder serializes its
// own children.
func (s *Server) attachmentView(ctx context.Context, id string) (*page.View, error) {
	return s.owner.Read(ctx, id)
}

func (n nativePage) Capture(ctx context.Context, id string) (objectchannel.Cut, error) {
	// What is sealed with this cut is stored under the page's key.
	if _, err := n.s.freshKey(ctx, id); err != nil {
		return objectchannel.Cut{}, err
	}
	return n.capture(ctx, id)
}

func (n nativePage) capture(ctx context.Context, id string) (objectchannel.Cut, error) {
	v, err := n.s.attachmentView(ctx, id)
	if err != nil {
		return objectchannel.Cut{}, err
	}
	state, err := v.NativeAttachment(n.s.local.ID)
	if err != nil {
		return objectchannel.Cut{}, err
	}
	w := n.s.local
	cut := objectchannel.Cut{Writer: objectchannel.Writer{
		Context:      colabmodel.ObjectContext{Space: n.s.Space(), Page: id, Epoch: state.Epoch, Kind: "asset", Namespace: "content", AuthorDevice: w.ID, MembershipRevision: state.Head, StreamSeq: "0"},
		Secret:       state.Secret,
		SigningSeed:  w.Seed,
		Revision:     v.Revision,
		Base:         state.Base,
		SourceDigest: state.Source,
	}, Listed: state.Listed}
	for _, p := range state.Proofs {
		cut.Proofs = append(cut.Proofs, objectchannel.Proof{Sequence: state.Sequence, Publication: p})
	}
	return cut, nil
}

func (n nativePage) PublishProof(ctx context.Context, base string, proofs ...colabmodel.AttachmentPublication) error {
	return n.publishProof(ctx, n.commit, base, proofs)
}

func (n nativePage) publishProof(ctx context.Context, commit committing, base string, proofs []colabmodel.AttachmentPublication) error {
	var records []page.Record
	for _, p := range proofs {
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var value page.Object
		if err = d.Decode(&value); err != nil {
			return err
		}
		records = append(records, page.Record{Root: "intents", Key: p.AttachmentID, Value: value})
	}
	if len(records) == 0 {
		return colabstore.ErrInvalid
	}
	return commit(ctx, proofs[0].PageID, func(v *page.View) (*page.Publication, error) {
		state, err := v.NativeAttachment(n.s.local.ID)
		if err != nil {
			return nil, err
		}
		if state.Base != base {
			return nil, objectchannel.ErrStale
		}
		return n.s.owner.PrepareOwn(ctx, v, n.s.local, colabmodel.NewGeneratedID(), records)
	})
}

func (n nativePage) PublishList(ctx context.Context, id, base string, source [32]byte, change colabmodel.DocumentAttachmentChange) error {
	return n.publishList(ctx, n.commit, id, base, source, change)
}

func (n nativePage) publishList(ctx context.Context, commit committing, id, base string, source [32]byte, change colabmodel.DocumentAttachmentChange) error {
	return commit(ctx, id, func(v *page.View) (*page.Publication, error) {
		state, err := v.NativeAttachment(n.s.local.ID)
		if err != nil {
			return nil, err
		}
		if state.Base != base || state.Source != source {
			return nil, objectchannel.ErrStale
		}
		edit := colabdecoder.ContentEdit{Source: str(v.Content["html"]), Attachments: &change}
		if state.Blocks {
			raw, err := json.Marshal(change)
			if err != nil {
				return nil, err
			}
			var body page.Object
			if err = json.Unmarshal(raw, &body); err != nil {
				return nil, err
			}
			edit = colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{}, "attachments": body}}}
			attribute(edit.Structured, n.s.local.ID)
		}
		p, err := n.s.owner.PrepareContent(ctx, v, n.s.local, colabmodel.NewGeneratedID(), edit)
		if err == nil && p == nil {
			err = colabstore.ErrInvalid
		}
		return p, err
	})
}

func (n nativePage) commit(ctx context.Context, id string, prepare func(*page.View) (*page.Publication, error)) error {
	s := n.s
	if !s.admit() {
		return colabstore.ErrDenied
	}
	defer s.admitted.Done()
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(id)()
	return n.commitHeld(ctx, id, prepare)
}

// commitHeld is commit for a caller that has the writer and has the page wait.
func (n nativePage) commitHeld(ctx context.Context, id string, prepare func(*page.View) (*page.Publication, error)) error {
	s := n.s
	v, err := s.owner.ReadToWrite(ctx, id)
	if err != nil {
		return err
	}
	pub, err := prepare(v)
	if err != nil || pub == nil {
		return err
	}
	s.hub.Lock()
	defer s.hub.Unlock()
	data, accepted, err := s.owner.Commit(ctx, pub)
	if err != nil {
		return err
	}
	var out colabstore.Outcome
	if json.Unmarshal(data, &out) != nil {
		return colabstore.ErrInvalid
	}
	if out.Status != "committed" {
		return objectchannel.ErrStale
	}
	if accepted == colabstore.New {
		s.announce(ctx, pub)
	}
	return nil
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// AttachReadPath returns one verified attachment's plaintext to the owner's
// CLI: the serve resolves the reference in its current view and opens the
// committed ciphertext through the object peer.
const AttachReadPath = local + "attachment-read"

// AttachmentRead is the reply to a read request.
type AttachmentRead struct {
	Reference json.RawMessage `json:"reference"`
	Bytes     string          `json:"bytes"`
}

// ErrAttachmentNotFound reports no attachment, or more than one, for a prefix.
var ErrAttachmentNotFound = errors.New("COLAB_ATTACHMENT_NOT_FOUND")

func (s *Server) attachRead(ctx context.Context, body []byte) (any, error) {
	data, err := s.readAttachment(ctx, body)
	// A changed, missing, forged or refused reference keeps its meaning for
	// the caller, as a status and a stable code.
	switch {
	case errors.Is(err, page.ErrStaleAttachment), errors.Is(err, objectchannel.ErrStale):
		err = errMovedPage
	case errors.Is(err, page.ErrAttachmentMissing), errors.Is(err, ErrAttachmentNotFound):
		err = codedError{404, "COLAB_STATE_MISSING", err}
	case errors.Is(err, page.ErrInvalid):
		err = codedError{400, "COLAB_INPUT_INVALID", colabstore.ErrInvalid}
	case errors.Is(err, objectchannel.ErrDenied):
		err = colabstore.ErrDenied
	}
	return data, err
}

// objectWait bounds how long a file request waits for Remote's object channel.
const objectWait = 5 * time.Second

// objectClient is Remote's object channel, or nil. Remote opens it a moment
// after a serve starts, so a request that comes first waits for it.
func (s *Server) objectClient(ctx context.Context) *objectchannel.Client {
	ctx, cancel := context.WithTimeout(ctx, objectWait)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if client, _ := s.objects.Current(); client != nil {
			return client
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.closed:
			return nil
		case <-ticker.C:
		}
	}
}

// codedError answers a refusal with its status and stable code.
type codedError struct {
	status int
	code   string
	err    error
}

// errMovedPage reports a page that moved under an attachment request.
var errMovedPage = codedError{409, "COLAB_STALE_BASE", colabstore.ErrConflict}

func (e codedError) Error() string { return e.code }
func (e codedError) Unwrap() error { return e.err }

// AttachReadRequest names one attachment to read: by ID prefix, or by the
// exact reference an export took from the page.
type AttachReadRequest struct {
	Version    int             `json:"version"`
	Page       string          `json:"page"`
	Attachment string          `json:"attachment,omitempty"`
	Reference  json.RawMessage `json:"reference,omitempty"`
}

func (s *Server) readAttachment(ctx context.Context, body []byte) (any, error) {
	// A read names an attachment by ID prefix, or an export names its exact reference.
	var req AttachReadRequest
	if strict(body, &req) != nil || req.Version != 1 || !colabmodel.ValidGeneratedID(req.Page) || (req.Attachment == "") == (req.Reference == nil) || len(req.Attachment) > 36 {
		return nil, colabstore.ErrInvalid
	}
	var exact *colabmodel.AttachmentSelector
	if req.Reference != nil {
		sel, err := colabmodel.ParseAttachmentSelector(req.Reference)
		if err != nil {
			return nil, colabstore.ErrInvalid
		}
		exact = &sel
	}
	client := s.objectClient(ctx)
	if client == nil {
		return nil, ErrUnavailable
	}
	resolve := func(ctx context.Context) (*page.View, colabmodel.AttachmentSelector, colabmodel.AttachmentDescriptor, error) {
		v, err := s.attachmentView(ctx, req.Page)
		if err != nil {
			return nil, colabmodel.AttachmentSelector{}, colabmodel.AttachmentDescriptor{}, err
		}
		found := []colabmodel.AttachmentSelector{}
		if exact != nil {
			found = append(found, *exact)
		} else if found = v.AttachmentSelectors(req.Attachment); len(found) != 1 {
			return nil, colabmodel.AttachmentSelector{}, colabmodel.AttachmentDescriptor{}, ErrAttachmentNotFound
		}
		d, err := v.ResolveAttachment(found[0])
		return v, found[0], d, err
	}
	v, sel, d, err := resolve(ctx)
	if err != nil {
		return nil, err
	}
	secret, public, err := v.AttachmentKey(d)
	if err != nil {
		return nil, err
	}
	defer clear(secret[:])
	check := func(ctx context.Context) error {
		_, _, current, err := resolve(ctx)
		if err == nil && current != d {
			err = objectchannel.ErrStale
		}
		return err
	}
	plain, err := client.Read(ctx, objectchannel.Binding{}, d, d.Epoch, sel, objectchannel.Asset{Context: d.Context(), Secret: secret, Public: public}, check)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	reference, err := sel.JSON()
	if err != nil {
		return nil, err
	}
	return AttachmentRead{reference, base64.RawURLEncoding.EncodeToString(plain)}, nil
}

// Attachment staging maintenance for the owner's CLI.
const (
	AttachPendingPath = local + "attachment-pending"
	AttachCancelPath  = local + "attachment-cancel"
)

func (s *Server) attachPending(body []byte) (any, error) {
	var req struct {
		Version int `json:"version"`
	}
	if strict(body, &req) != nil || req.Version != 1 {
		return nil, colabstore.ErrInvalid
	}
	slots, err := s.slots()
	if err != nil {
		return nil, err
	}
	pending, err := slots.Pending()
	if err != nil {
		return nil, err
	}
	counts := object{"limit": 16, "unsealed": 0, "sealed": 0, "pendingRepairs": 0}
	for _, p := range pending {
		key := map[string]string{"unsealed": "unsealed", "sealed": "sealed", "pendingRepair": "pendingRepairs"}[p.State]
		counts[key] = counts[key].(int) + 1
	}
	return object{"counts": counts, "slots": pending}, nil
}

func (s *Server) attachCancel(ctx context.Context, body []byte) (any, error) {
	var req struct {
		Version int    `json:"version"`
		Slot    string `json:"slot"`
	}
	if strict(body, &req) != nil || req.Version != 1 {
		return nil, colabstore.ErrInvalid
	}
	slots, err := s.slots()
	if err != nil {
		return nil, err
	}
	client, _ := s.objects.Current()
	status, err := slots.Cancel(ctx, req.Slot, client, nativePage{s}, uint64(time.Now().UnixMilli()))
	if err != nil {
		return nil, err
	}
	return object{"slot": req.Slot, "status": status}, nil
}
