package objectchannel

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"

	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// Same call and outcome sequence as object_channel/tests/upload.rs.
// The payload, target, digest and policy come from the independent corpus.
func TestActualOwnerUploadKeepsUnknownOriginalAndVerifiesCommittedRawRanges(t *testing.T) {
	v := vectors(t)[0]
	p := pair(t)
	u := v.u
	var live atomic.Bool
	live.Store(true)
	owner := p.mounted(v, &live)
	var counter wire.Counter
	serve := func(call wire.Call, answer wire.Success, disclosure wire.Disclosure) {
		t.Helper()
		req := p.next().(*wire.Request)
		if req.Call != call || req.Origin != p.owner.origin() {
			t.Fatal("request changed")
		}
		input, err := u.input(call)
		if x, ok := call.(wire.ReadInput); ok {
			input = x
			err = nil
		}
		check(t, err)
		admit := func(step wire.Checkpoint, d wire.Disclosure) {
			counter++
			check(t, p.Send(&wire.Admit{Generation: p.Generation(), RequestID: req.RequestID, CallbackID: counter, Boundary: step, Context: p.owner.Context, Operation: wire.Operation{Input: input, Disclosure: d}}))
			if p.next().(*wire.Admission).Decision != wire.DecisionAllow {
				t.Fatal("refused current owner")
			}
		}
		admit(wire.CheckpointAcquire, nil)
		if call.Method().Mutates() {
			admit(wire.CheckpointEffect, nil)
		}
		r := &wire.ResultFrame{Generation: p.Generation(), RequestID: req.RequestID, Method: call.Method(), Success: answer}
		if _, ok := call.(wire.ReadInput); !ok {
			r.TransferID = &u.begin.TransferID
		}
		if answer == nil {
			r.Failure = &wire.ErrorCode{Code: wire.CodeUnknown}
		} else {
			admit(wire.CheckpointDisclose, disclosure)
		}
		check(t, p.Send(r))
	}
	done := make(chan error, 1)
	go func() {
		_, err := owner.Begin(t.Context(), u)
		if err == nil {
			_, err = owner.Part(t.Context(), u.begin.TransferID, 0, v.raw)
		}
		if err == nil {
			_, err = owner.Commit(t.Context(), u.begin.TransferID)
		}
		done <- err
	}()
	serve(u.begin, wire.Pending{}, wire.DisclosedStatus{})
	chunk, err := wire.NewChunk(v.raw)
	check(t, err)
	size := uint64(len(v.raw))
	progress := wire.Progress{NextIndex: 1, Received: size}
	serve(wire.PartInput{TransferID: u.begin.TransferID, Bytes: chunk}, progress, wire.DisclosedProgress(progress))
	serve(wire.CommitInput{TransferID: u.begin.TransferID}, nil, nil)
	if !errors.Is(<-done, ErrUnknown) {
		t.Fatal("uncertainty lost")
	}
	if owner.retained[u.begin.TransferID] != u {
		t.Fatal("original lost")
	}
	go func() {
		got, err := owner.Status(t.Context(), u)
		if err == nil && got != u.receipt() {
			err = ErrInvalid
		}
		done <- err
	}()
	serve(u.status(), u.receipt(), wire.DisclosedReceipt(u.receipt()))
	check(t, <-done)
	go func() {
		r, err := owner.Verify(t.Context(), u, 0, uint32(size))
		if err == nil && !bytes.Equal(r.Bytes.Bytes(), v.raw) {
			err = ErrInvalid
		}
		done <- err
	}()
	b := u.begin
	serve(wire.ReadInput{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, Policy: b.Policy, PayloadBytes: size, PayloadSHA256: b.PayloadSHA256, Count: uint32(size)}, wire.ReadResult{TotalBytes: size, Bytes: chunk}, wire.DisclosedBytes{Length: uint32(size)})
	check(t, <-done)
}
