package objectchannel

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"strconv"
	"sync"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// PeerScope is captured by the accepted sync peer, never decoded from a
// browser object request. Authorize rechecks the registered principal,
// current grant, page and epoch, and returns the authenticated authority cut.
type PeerScope struct {
	Binding                       Binding
	Principal, Space, Page, Epoch string
	Authorize                     func(context.Context, wire.Method, model.AttachmentDescriptor, string) ([32]byte, error)
	// Reference authenticates this peer's access to the selected page
	// reference and its positive-sequence creation proof. The returned
	// check must reopen both the entitlement and the reference.
	Reference func(context.Context, model.AttachmentSelector) (model.AttachmentDescriptor, Check, error)
}

type Peer struct {
	client   *Client
	scope    PeerScope
	serial   sync.Mutex
	retained map[wire.Uuid4]Upload
}

func (c *Client) Peer(scope PeerScope) (*Peer, error) {
	epoch, err := strconv.ParseUint(scope.Epoch, 10, 64)
	if err != nil || epoch == 0 || strconv.FormatUint(epoch, 10) != scope.Epoch || !scope.Binding.origin().Mounted || scope.Authorize == nil || !model.ValidSpaceID(scope.Space) || !model.ValidGeneratedID(scope.Page) || !c.standing(scope.Binding.origin()) {
		return nil, ErrDenied
	}
	return &Peer{client: c, scope: scope, retained: make(map[wire.Uuid4]Upload)}, nil
}

func (p *Peer) capture(ctx context.Context, method wire.Method, u Upload) (Check, error) {
	s := p.scope
	if ctx.Err() != nil || !p.client.standing(s.Binding.origin()) {
		return nil, ErrUnavailable
	}
	if method != wire.MethodConfig {
		d := u.descriptor
		if s.Binding.Reader || d.Space != s.Space || d.Page != s.Page || d.AuthorDevice != s.Principal || method != wire.MethodStatus && d.Epoch != s.Epoch {
			return nil, ErrDenied
		}
	}
	cut, err := s.Authorize(ctx, method, u.descriptor, u.base)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		now, err := s.Authorize(ctx, method, u.descriptor, u.base)
		if err != nil {
			return err
		}
		if now != cut {
			return ErrDenied
		}
		return nil
	}, nil
}

func (p *Peer) Config(ctx context.Context) (wire.ConfigResult, error) {
	s := p.scope
	check, err := p.capture(ctx, wire.MethodConfig, Upload{})
	if err != nil {
		return wire.ConfigResult{}, err
	}
	ns, err := model.AttachmentNamespace(s.Space, s.Page)
	if err != nil {
		return wire.ConfigResult{}, err
	}
	raw, err := json.Marshal(map[string]any{"version": 1, "space": s.Space, "page": s.Page, "epoch": s.Epoch})
	if err != nil {
		return wire.ConfigResult{}, err
	}
	policy, err := wire.NewPolicy(raw)
	if err != nil {
		return wire.ConfigResult{}, err
	}
	x := wire.ConfigInput{Namespace: ns, Policy: policy}
	v, err := p.client.do(ctx, request{binding: s.Binding, check: check, call: x, input: x})
	if err != nil {
		return wire.ConfigResult{}, err
	}
	cfg := v.(wire.ConfigResult)
	if cfg.Limits.Local {
		return wire.ConfigResult{}, ErrDenied
	}
	return cfg, nil
}

// Begin and Status are the only ways a peer can bind an original.
// Retain it across an uncertain effect, never across a different peer.
func (p *Peer) Begin(ctx context.Context, u Upload) (wire.Success, error) {
	return p.run(ctx, u.begin.TransferID, u, u.begin)
}
func (p *Peer) Status(ctx context.Context, u Upload) (wire.Success, error) {
	return p.run(ctx, u.begin.TransferID, u, u.status())
}
func (p *Peer) Part(ctx context.Context, id wire.Uuid4, index uint32, data []byte) (wire.Success, error) {
	chunk, err := wire.NewChunk(data)
	if err != nil || len(data) == 0 {
		return nil, ErrInvalid
	}
	return p.run(ctx, id, Upload{}, wire.PartInput{TransferID: id, Index: index, Bytes: chunk})
}
func (p *Peer) Commit(ctx context.Context, id wire.Uuid4) (wire.Success, error) {
	return p.run(ctx, id, Upload{}, wire.CommitInput{TransferID: id})
}
func (p *Peer) Discard(ctx context.Context, id wire.Uuid4) (wire.Success, error) {
	return p.run(ctx, id, Upload{}, wire.DiscardInput{TransferID: id})
}

func (p *Peer) run(ctx context.Context, id wire.Uuid4, u Upload, call wire.Call) (wire.Success, error) {
	p.serial.Lock()
	defer p.serial.Unlock()
	original, ok := p.retained[id]
	switch call.Method() {
	case wire.MethodBegin, wire.MethodStatus:
		if ok && original != u {
			return nil, ErrInvalid
		}
		if !ok && len(p.retained) >= 8 {
			return nil, ErrFull
		}
	default:
		if !ok {
			return nil, ErrDenied
		}
		u = original
	}
	check, err := p.capture(ctx, call.Method(), u)
	if err != nil {
		return nil, err
	}
	p.retained[id] = u
	target := Target{Binding: p.scope.Binding, Current: func(ctx context.Context, _ model.AttachmentDescriptor, _ string) error { return check(ctx) }}
	value, err := p.client.transfer(ctx, target, u, call)
	if err != nil {
		return nil, err
	}
	switch x := value.(type) {
	case wire.Committed:
		delete(p.retained, id)
	case wire.StateResult:
		if x.State == wire.StateDiscarded || x.State == wire.StateExpired {
			delete(p.retained, id)
		}
	}
	return value, nil
}

func (p *Peer) Verify(ctx context.Context, u Upload, offset uint64, count uint32) (wire.ReadResult, error) {
	check, err := p.capture(ctx, wire.MethodRead, u)
	if err != nil {
		return wire.ReadResult{}, err
	}
	return p.readRange(ctx, u.retained(), offset, count, check)
}

func (p *Peer) reference(ctx context.Context, ref model.AttachmentSelector) (model.AttachmentDescriptor, Check, error) {
	s := p.scope
	if s.Reference == nil || !p.client.standing(s.Binding.origin()) {
		return model.AttachmentDescriptor{}, nil, ErrDenied
	}
	if _, err := ref.JSON(); err != nil {
		return model.AttachmentDescriptor{}, nil, ErrInvalid
	}
	d, current, err := s.Reference(ctx, ref)
	if err != nil {
		return model.AttachmentDescriptor{}, nil, err
	}
	if current == nil || d.Space != s.Space || d.Page != s.Page {
		return model.AttachmentDescriptor{}, nil, ErrDenied
	}
	return d, current, nil
}

func (p *Peer) Mint(ctx context.Context, ref model.AttachmentSelector) (wire.MintedRead, error) {
	d, current, err := p.reference(ctx, ref)
	if err != nil {
		return wire.MintedRead{}, err
	}
	return p.client.Mint(ctx, p.scope.Binding, d, p.scope.Epoch, ref, current)
}

// Read returns only the requested ciphertext range. A queued reply must
// pass the returned fence again immediately before the peer writes it.
func (p *Peer) Read(ctx context.Context, ref model.AttachmentSelector, offset uint64, count uint32) (wire.ReadResult, Check, error) {
	d, current, err := p.reference(ctx, ref)
	if err != nil {
		return wire.ReadResult{}, nil, err
	}
	b, err := readObject(d, p.scope.Epoch, ref)
	if err != nil {
		return wire.ReadResult{}, nil, err
	}
	fence := func(ctx context.Context) error {
		if !p.client.standing(p.scope.Binding.origin()) {
			return ErrUnavailable
		}
		return current(ctx)
	}
	r, err := p.readRange(ctx, b, offset, count, fence)
	if err != nil {
		return wire.ReadResult{}, nil, err
	}
	return r, fence, nil
}

func (p *Peer) readRange(ctx context.Context, b wire.Retained, offset uint64, count uint32, check Check) (wire.ReadResult, error) {
	if count == 0 || count > wire.ChunkBytes || offset >= b.PayloadBytes || uint64(count) > b.PayloadBytes-offset {
		return wire.ReadResult{}, ErrInvalid
	}
	x := wire.ReadInput{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, Policy: b.Policy, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes, Offset: offset, Count: count}
	value, err := p.client.do(ctx, request{binding: p.scope.Binding, call: x, input: x, check: check})
	if err != nil {
		return wire.ReadResult{}, err
	}
	r := value.(wire.ReadResult)
	if r.Offset != offset || r.TotalBytes != b.PayloadBytes || r.Bytes.Len() != int(count) {
		return wire.ReadResult{}, ErrInvalid
	}
	return r, nil
}

// UploadRequest accepts only browser object fields: config, uploads and
// reads of attachments this peer's page references. The peer owns the origin,
// grant and retained transfer, including the original descriptor for parts.
func (p *Peer) UploadRequest(ctx context.Context, raw []byte) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if jsonv2.Unmarshal(raw, &fields) != nil {
		return nil, ErrInvalid
	}
	var method string
	if json.Unmarshal(fields["method"], &method) != nil {
		return nil, ErrInvalid
	}
	result := &wire.ResultFrame{Generation: p.client.bus.Generation(), RequestID: 1}
	var err error
	if method == "httpreadbatch" {
		// Without batch mints the browser reads each committed object
		// through this peer, one bounded range at a time.
		if len(fields) != 2 {
			return nil, ErrInvalid
		}
		return json.RawMessage(`{"result":"http-unavailable"}`), nil
	}
	if method == "read" || method == "httpread" {
		ref, e := model.ParseAttachmentSelector(fields["selector"])
		if e != nil {
			return nil, ErrInvalid
		}
		if method == "httpread" {
			if len(fields) != 2 {
				return nil, ErrInvalid
			}
			result.Method = wire.MethodMintRead
			result.Success, err = p.Mint(ctx, ref)
		} else {
			var offset *uint64
			var count uint32
			if len(fields) != 4 || json.Unmarshal(fields["offset"], &offset) != nil || offset == nil || json.Unmarshal(fields["count"], &count) != nil || count == 0 {
				return nil, ErrInvalid
			}
			r, fence, e := p.Read(ctx, ref, *offset, count)
			if e == nil {
				e = fence(ctx)
			}
			result.Method, result.Success, err = wire.MethodRead, r, e
		}
	} else if method == "config" {
		if len(fields) != 1 {
			return nil, ErrInvalid
		}
		result.Method = wire.MethodConfig
		result.Success, err = p.Config(ctx)
	} else {
		var transfer string
		if json.Unmarshal(fields["transferId"], &transfer) != nil {
			return nil, ErrInvalid
		}
		id, e := wire.ParseUuid4(transfer)
		if e != nil {
			return nil, ErrInvalid
		}
		result.TransferID = &id
		switch method {
		case "begin", "status", "verify":
			expected := 4
			if method == "verify" {
				expected += 2
			}
			var base string
			d, e := model.ParseAttachmentDescriptor(fields["descriptor"])
			if len(fields) != expected || e != nil || json.Unmarshal(fields["base"], &base) != nil {
				return nil, ErrInvalid
			}
			u, e := Freeze(d, base, transfer)
			if e != nil {
				return nil, ErrInvalid
			}
			switch method {
			case "verify":
				var offset *uint64
				var count uint32
				if json.Unmarshal(fields["offset"], &offset) != nil || offset == nil || json.Unmarshal(fields["count"], &count) != nil || count == 0 {
					return nil, ErrInvalid
				}
				// The transfer identifies the original upload. Remote verifies
				// the committed bytes with a read, which has no transfer ID.
				result.Method, result.TransferID = wire.MethodRead, nil
				result.Success, err = p.Verify(ctx, u, *offset, count)
			case "begin":
				result.Method = wire.MethodBegin
				result.Success, err = p.Begin(ctx, u)
			case "status":
				result.Method = wire.MethodStatus
				result.Success, err = p.Status(ctx, u)
			}
		case "part":
			var index *uint32
			var encoded string
			if len(fields) != 4 || json.Unmarshal(fields["index"], &index) != nil || index == nil || json.Unmarshal(fields["bytes"], &encoded) != nil {
				return nil, ErrInvalid
			}
			data, ok := model.Binary(encoded, 32768)
			if !ok {
				return nil, ErrInvalid
			}
			result.Method = wire.MethodPart
			result.Success, err = p.Part(ctx, id, *index, data)
		case "commit", "discard":
			if len(fields) != 2 {
				return nil, ErrInvalid
			}
			if method == "commit" {
				result.Method = wire.MethodCommit
				result.Success, err = p.Commit(ctx, id)
			} else {
				result.Method = wire.MethodDiscard
				result.Success, err = p.Discard(ctx, id)
			}
		default:
			return nil, ErrInvalid
		}
	}
	if err != nil {
		return nil, err
	}
	// Project only the checked success payload, never carrier correlation fields.
	encoded, err := wire.Encode(result)
	if err != nil {
		return nil, err
	}
	var body struct {
		OK json.RawMessage `json:"ok"`
	}
	if json.Unmarshal(encoded[wire.PrefixBytes:], &body) != nil || len(body.OK) == 0 {
		return nil, ErrInvalid
	}
	return body.OK, nil
}
