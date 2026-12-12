package objecthub

import (
	"bytes"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

func TestReadAndStatusCheckOriginalMetadataAndRanges(t *testing.T) {
	p := running(t)
	for i, size := range []int{0, 1, 32768, 32769, 77000} {
		payload := make([]byte, size)
		for j := range payload {
			payload[j] = byte(j*31 + 6)
		}
		b := begin(byte(i), payload)
		p.upload(b, payload)
		var got []byte
		for {
			x := read(b)
			x.Offset = uint64(len(got))
			r := p.request(x, func(a *wire.Admit) wire.Decision {
				want(t, a.Operation.Input, x)
				if a.Boundary == wire.CheckpointDisclose {
					want(t, a.Operation.Disclosure, wire.DisclosedBytes{Offset: x.Offset, Length: uint32(min(size-len(got), 32768))})
				}
				return wire.DecisionAllow
			})
			chunk := r.Success.(wire.ReadResult)
			want(t, chunk.Offset, x.Offset)
			want(t, chunk.TotalBytes, uint64(size))
			got = append(got, chunk.Bytes.Bytes()...)
			if len(got) >= size {
				break
			}
		}
		want(t, bytes.Equal(got, payload), true)
		for j := range 3 {
			x := read(b)
			code := wire.CodeDenied
			switch j {
			case 0:
				x.PayloadSHA256[0]++
			case 1:
				x.PayloadBytes++
			case 2:
				x.OpaqueKey[0] = 255
				code = wire.CodeNotFound
			}
			p.fails(x, code)
		}
		wrong := status(b)
		wrong.Policy = wire.Policy{}
		p.fails(wrong, wire.CodeDenied)
		wrong = status(b)
		wrong.Namespace[0]++
		p.fails(wrong, wire.CodeDenied)
	}
}

func TestEveryObservationRechecksAdmissionAndSuppressesRefusedData(t *testing.T) {
	p := running(t)
	b := begin(1, []byte("x"))
	p.upload(b, []byte("x"))
	for _, call := range []wire.Call{wire.ConfigInput{}, status(b), read(b), wire.UsageScope{}} {
		for _, step := range []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointDisclose} {
			for _, decision := range []wire.Decision{wire.DecisionDeny, wire.DecisionUnavailable} {
				r := p.request(call, func(a *wire.Admit) wire.Decision {
					if a.Boundary == step {
						return decision
					}
					return wire.DecisionAllow
				})
				code := wire.CodeDenied
				if decision == wire.DecisionUnavailable {
					code = wire.CodeUnavailable
				}
				want(t, r.Failure, failure(code))
				want(t, r.Success, nil)
				p.ok(call)
			}
		}
	}
}

func TestMetadataChangeAtDisclosureSuppressesStaleSnapshot(t *testing.T) {
	for i := range 4 {
		p := running(t)
		b := begin(1, []byte("x"))
		h := p.find("alpha").backend
		var call wire.Call = b
		code := wire.CodeUnknown
		switch i {
		case 1:
			p.ok(b)
			call = status(b)
			code = wire.CodeUnavailable
		case 2:
			p.upload(b, []byte("x"))
			call = read(b)
			code = wire.CodeNotFound
		case 3:
			p.ok(b)
			call = part(b, 0, []byte("x"))
		}
		r := p.request(call, func(a *wire.Admit) wire.Decision {
			if a.Boundary == wire.CheckpointDisclose {
				if i == 2 {
					check(t, h.RemoveNamespace(t.Context(), objects.ID(b.Namespace)))
				} else {
					check(t, h.Discard(t.Context(), original("alpha", wire.Context{}, b.TransferID)))
				}
			}
			return wire.DecisionAllow
		})
		want(t, r.Failure, failure(code))
		want(t, r.Success, nil)
	}
}

func TestOutstandingReadDefersRestartUntilShutdownReleasesLease(t *testing.T) {
	p := running(t)
	b := begin(1, []byte("x"))
	p.upload(b, []byte("x"))
	if second, err := remotestore.OpenServing(t.Context(), p.root); err == nil {
		second.Close()
		t.Fatal("second serving lease")
	}
	checkIdle := func(expected bool) {
		invoked := false
		idle, err := p.WhileIdle(t.Context(), func() { invoked = true })
		check(t, err)
		want(t, idle, expected)
		want(t, invoked, expected)
	}
	checkIdle(true)
	p.send(read(b))
	p.answer(p.next().(*wire.Admit), wire.DecisionAllow)
	a := p.next().(*wire.Admit)
	want(t, a.Boundary, wire.CheckpointDisclose)
	checkIdle(false)
	p.answer(a, wire.DecisionAllow)
	want(t, p.next().(*wire.ResultFrame).Success.(wire.ReadResult).Bytes.Bytes(), []byte("x"))
	checkIdle(true)
	p.send(read(b))
	p.answer(p.next().(*wire.Admit), wire.DecisionAllow)
	want(t, p.next().(*wire.Admit).Boundary, wire.CheckpointDisclose)
	check(t, p.Close())
	checkIdle(false)
	_, _, err := p.bus.Recv(time.Now().Add(time.Second))
	want(t, err != nil, true)
	p = p.restart()
	want(t, p.ok(status(b)), stored(b))
}

func TestLostMutationResultReconcilesByOriginalID(t *testing.T) {
	for i := range 4 {
		p := running(t)
		b := begin(1, []byte("x"))
		var call wire.Call = b
		if i > 0 {
			p.ok(b)
			call = part(b, 0, []byte("x"))
		}
		if i == 2 {
			p.ok(call)
			call = commit(b)
		}
		if i == 3 {
			call = discard(b)
		}
		p.send(call)
		for _, step := range []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect} {
			a := p.next().(*wire.Admit)
			want(t, a.Boundary, step)
			p.answer(a, wire.DecisionAllow)
		}
		want(t, p.next().(*wire.Admit).Boundary, wire.CheckpointDisclose)
		p = p.restart()
		v := p.ok(status(b))
		switch i {
		case 0, 1:
			want(t, v.(wire.Pending).Received, uint64(i))
			want(t, p.usage().ActiveUploads, uint32(1))
		case 2:
			want(t, v, stored(b))
			want(t, p.usage().Entries, uint32(1))
		case 3:
			want(t, v, wire.StateResult{State: wire.StateDiscarded})
			want(t, p.usage().Entries, uint32(0))
		}
	}
}
