package objectchannel

import (
	"context"
	"crypto/sha256"
	"errors"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// Target binds one actual peer and one independently captured Colab
// authorization check to the immutable upload target.
type Target struct {
	Binding Binding
	Current func(context.Context, model.AttachmentDescriptor, string) error
}

func (t Target) check(u Upload) Check {
	return func(ctx context.Context) error {
		if t.Binding.Reader || t.Current == nil {
			return ErrDenied
		}
		return t.Current(ctx, u.descriptor, u.base)
	}
}

func (c *Client) transfer(ctx context.Context, t Target, u Upload, call wire.Call) (wire.Success, error) {
	input, err := u.input(call)
	if err != nil {
		return nil, err
	}
	receipt := u.receipt()
	answer, err := c.do(ctx, request{binding: t.Binding, call: call, input: input, receipt: &receipt, check: t.check(u)})
	if err != nil {
		return nil, err
	}
	if actual, ok := answer.(wire.Committed); ok && actual != receipt {
		return nil, ErrInvalid
	}
	return answer, nil
}

// Resume asks about the original before any mutation. An unknown outcome
// leaves the caller's slot intact. Only an explicit resume can advance it.
func (c *Client) Resume(ctx context.Context, target Target, u Upload, ciphertext []byte) error {
	if uint64(len(ciphertext)) != u.begin.PayloadBytes || sha256.Sum256(ciphertext) != u.begin.PayloadSHA256 {
		return ErrInvalid
	}
	call := func(x wire.Call) (wire.Success, error) { return c.transfer(ctx, target, u, x) }
	result, err := call(u.status())
	if err != nil {
		return err
	}
	switch x := result.(type) {
	case wire.Committed:
		return nil
	case wire.StateResult:
		switch x.State {
		case wire.StateNotObserved:
			result, err = call(u.begin)
			if err != nil {
				return err
			}
		case wire.StateDiscarded, wire.StateExpired:
			return ErrGone
		default:
			return ErrUnavailable
		}
	}
	pending, ok := result.(wire.Pending)
	size := u.begin.PayloadBytes
	parts := (size + wire.ChunkBytes - 1) / wire.ChunkBytes
	if !ok || uint64(pending.NextIndex) > parts || pending.Received != min(uint64(pending.NextIndex)*wire.ChunkBytes, size) {
		return ErrInvalid
	}
	for index := pending.NextIndex; uint64(index) < parts; index++ {
		start := int(index) * wire.ChunkBytes
		end := min(start+wire.ChunkBytes, len(ciphertext))
		chunk, err := wire.NewChunk(ciphertext[start:end])
		if err != nil {
			return ErrInvalid
		}
		answer, err := call(wire.PartInput{TransferID: u.begin.TransferID, Index: index, Bytes: chunk})
		if err != nil {
			return err
		}
		if answer != (wire.Progress{NextIndex: index + 1, Received: uint64(end)}) {
			return ErrInvalid
		}
	}
	result, err = call(wire.CommitInput{TransferID: u.begin.TransferID})
	if err != nil {
		return err
	}
	if result != u.receipt() {
		return ErrInvalid
	}
	return nil
}

// Cancel reports retained=true only after confirming the committed receipt.
func (c *Client) Cancel(ctx context.Context, t Target, u Upload) (retained bool, err error) {
	answer, err := c.transfer(ctx, t, u, wire.DiscardInput{TransferID: u.begin.TransferID})
	var refusal Refusal
	if errors.As(err, &refusal) {
		switch refusal.Failure.Code {
		case wire.CodeNotFound:
			return false, nil
		case wire.CodeConflict:
			answer, err = c.transfer(ctx, t, u, u.status())
			if err == nil && answer == u.receipt() {
				return true, nil
			}
		}
	}
	if err != nil {
		return false, err
	}
	if x, ok := answer.(wire.StateResult); ok && (x.State == wire.StateExpired || x.State == wire.StateDiscarded) {
		return false, nil
	}
	return false, ErrUnavailable
}

func (c *Client) read(ctx context.Context, b Binding, obj wire.Retained, check Check) ([]byte, error) {
	if obj.PayloadBytes == 0 || obj.PayloadBytes > wire.PayloadBytes {
		return nil, ErrInvalid
	}
	raw := make([]byte, 0, int(obj.PayloadBytes))
	for uint64(len(raw)) < obj.PayloadBytes {
		offset := uint64(len(raw))
		count := uint32(min(obj.PayloadBytes-offset, wire.ChunkBytes))
		x := wire.ReadInput{Namespace: obj.Namespace, OpaqueKey: obj.OpaqueKey, Policy: obj.Policy, PayloadBytes: obj.PayloadBytes, PayloadSHA256: obj.PayloadSHA256, Offset: offset, Count: count}
		result, err := c.do(ctx, request{binding: b, call: x, input: x, check: check})
		if err != nil {
			return nil, err
		}
		part, ok := result.(wire.ReadResult)
		if !ok || part.Offset != offset || part.TotalBytes != obj.PayloadBytes || part.Bytes.Len() != int(count) {
			return nil, ErrInvalid
		}
		raw = append(raw, part.Bytes.Bytes()...)
	}
	if sha256.Sum256(raw) != obj.PayloadSHA256 || ctx.Err() != nil || !c.standing(b.origin()) {
		return nil, ErrUnavailable
	}
	return raw, nil
}

// Asset is the author and content key captured from the authenticated
// page cut. The descriptor alone cannot supply either key or the context.
type Asset struct {
	Context        model.ObjectContext
	Secret, Public [32]byte
}

func (c *Client) open(ctx context.Context, b Binding, d model.AttachmentDescriptor, obj wire.Retained, key Asset, check Check) ([]byte, error) {
	if key.Context != d.Context() {
		return nil, ErrDenied
	}
	ciphertext, err := c.read(ctx, b, obj, check)
	if err != nil {
		return nil, err
	}
	plaintext, err := d.Open(ciphertext, key.Context, key.Secret, key.Public)
	if err != nil {
		return nil, ErrInvalid
	}
	if err = check(ctx); err != nil || !c.standing(b.origin()) || ctx.Err() != nil {
		clear(plaintext)
		if err == nil {
			err = ErrUnavailable
		}
		return nil, err
	}
	return plaintext, nil
}

// Read checks the live authenticated reference before each call, on
// callbacks, and after complete payload and signature verification.
func (c *Client) Read(ctx context.Context, b Binding, d model.AttachmentDescriptor, epoch string, selector model.AttachmentSelector, key Asset, current Check) ([]byte, error) {
	obj, err := readObject(d, epoch, selector)
	if err != nil {
		return nil, err
	}
	return c.open(ctx, b, d, obj, key, current)
}
