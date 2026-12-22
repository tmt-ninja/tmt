package objectchannel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
)

type peer struct {
	t *testing.T
	*carrier.Bus
	client *Client
	owner  Binding
}

func TestOwnerOnlyReplacesAfterFreshDiscovery(t *testing.T) {
	var slot Owner
	defer slot.Close()
	base, err := wire.ParseUuid4(transferID)
	check(t, err)
	connect := func(n byte, valid bool) {
		t.Helper()
		remote, ext := net.Pipe()
		until := time.Now().Add(3 * time.Second)
		check(t, ext.SetReadDeadline(until))
		gen := base
		gen[0] = n
		offer := carrier.Offer{Host: "127.0.0.1:51234", Mount: "/r/fixture/x/colab/", Generation: gen}
		done := make(chan error, 1)
		go func() {
			defer ext.Close()
			var head []byte
			var buf [512]byte
			for len(head) < 4096 {
				n, err := ext.Read(buf[:])
				if err != nil {
					done <- err
					return
				}
				head = append(head, buf[:n]...)
				if bytes.HasSuffix(head, []byte("\r\n\r\n")) {
					done <- slot.Serve(ext, head, nil, until, func() (carrier.Expect, error) {
						expected := carrier.Expect{Host: offer.Host, Mount: offer.Mount}
						if !valid {
							expected.Mount = "/r/stale/x/colab/"
						}
						return expected, nil
					})
					return
				}
			}
			done <- ErrInvalid
		}()
		link, err := carrier.NegotiateHTTP(until, func() (net.Conn, carrier.Offer, error) { return remote, offer, nil })
		if !valid {
			if err == nil || <-done == nil {
				t.Fatal("stale discovery accepted")
			}
			return
		}
		check(t, err)
		bus := carrier.StartBus(link, carrier.ContractBudgets(), carrier.ContractCaps(), nil)
		t.Cleanup(func() { bus.Close(); <-done })
		// Negotiation read the reply while Serve held the acceptance lock.
		slot.accept.Lock()
		slot.accept.Unlock()
	}
	connect(1, true)
	first, g := slot.Current()
	if g != 1 || first == nil {
		t.Fatal("first generation absent")
	}
	connect(2, false)
	if current, g := slot.Current(); current != first || g != 1 {
		t.Fatal("invalid handshake displaced current client")
	}
	connect(3, true)
	if current, g := slot.Current(); current == nil || current == first || g != 2 || first.active() {
		t.Fatal("replacement did not retire previous generation")
	}
	slot.Close()
	if current, _ := slot.Current(); current != nil {
		t.Fatal("owner survived shutdown")
	}
}

func TestChangedDisclosureCannotReleaseResult(t *testing.T) {
	p := pair(t)
	v := vectors(t)[0]
	var live atomic.Bool
	live.Store(true)
	done := p.begin(v, &live)
	req := p.next().(*wire.Request)
	for _, step := range []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect, wire.CheckpointDisclose} {
		p.admit(req, step, p.owner.Context, wire.DecisionAllow)
	}
	check(t, p.Send(&wire.ResultFrame{Generation: p.Generation(), RequestID: req.RequestID, Method: wire.MethodBegin, TransferID: &v.u.begin.TransferID, Success: wire.Pending{NextIndex: 1, Received: uint64(len(v.raw))}}))
	if !errors.Is(<-done, ErrUnknown) {
		t.Fatal("unapproved pending status escaped")
	}
}

func pair(t *testing.T) *peer {
	return connect(t, carrier.NegotiateHTTP)
}
func connect(t *testing.T, negotiate func(time.Time, carrier.Opener) (*carrier.Link, error)) *peer {
	remote, ext := net.Pipe()
	until := time.Now().Add(5 * time.Second)
	gen, err := wire.ParseUuid4(transferID)
	check(t, err)
	offer := carrier.Offer{Host: "127.0.0.1:51234", Mount: "/r/fixture/x/colab/", Generation: gen}
	type accepted struct {
		link *carrier.Link
		err  error
	}
	ready := make(chan accepted, 1)
	go func() {
		link, err := carrier.Accept(ext, carrier.Expect{Host: offer.Host, Mount: offer.Mount}, carrier.ContractBudgets(), until)
		ready <- accepted{link, err}
	}()
	link, err := negotiate(until, func() (net.Conn, carrier.Offer, error) { return remote, offer, nil })
	check(t, err)
	out := <-ready
	check(t, out.err)
	c, err := New(out.link)
	check(t, err)
	joined := make(chan error, 1)
	go func() { joined <- c.Run() }()
	bus := carrier.StartBus(link, carrier.ContractBudgets(), carrier.ContractCaps(), nil)
	t.Cleanup(func() { c.Close(); bus.Close(); <-joined })
	id := gen
	id[0] = 2
	device := gen
	device[0] = 3
	owner := Binding{Context: wire.Context{Kind: wire.ContextOwnerSession, OriginID: id, DeviceID: device, GrantRevision: 1}}
	check(t, bus.Send(&wire.OriginState{Generation: gen, OriginID: id, Phase: wire.OriginEstablished}))
	ctx, cancel := context.WithDeadline(t.Context(), until)
	defer cancel()
	check(t, c.WaitOrigin(ctx, id))
	return &peer{t, bus, c, owner}
}

func (p *peer) next() wire.Frame {
	p.t.Helper()
	f, _, err := p.Recv(time.Now().Add(3 * time.Second))
	check(p.t, err)
	return f
}

func (p *peer) mounted(v vector, live *atomic.Bool) *Peer {
	d := v.u.descriptor
	owner, err := p.client.Peer(PeerScope{Binding: p.owner, Principal: d.AuthorDevice, Space: d.Space, Page: d.Page, Epoch: d.Epoch, Authorize: func(ctx context.Context, _ wire.Method, got model.AttachmentDescriptor, base string) ([32]byte, error) {
		if !live.Load() || got != d || base != v.u.base {
			return [32]byte{}, ErrDenied
		}
		return [32]byte{}, ctx.Err()
	}})
	check(p.t, err)
	return owner
}

func (p *peer) begin(v vector, live *atomic.Bool) <-chan error {
	done := make(chan error, 1)
	owner := p.mounted(v, live)
	go func() {
		_, err := owner.Begin(p.t.Context(), v.u)
		done <- err
	}()
	return done
}

func (p *peer) admit(req *wire.Request, step wire.Checkpoint, binding wire.Context, expected wire.Decision) {
	p.t.Helper()
	op := wire.Operation{Input: req.Call.(wire.BeginInput)}
	if step == wire.CheckpointDisclose {
		op.Disclosure = wire.DisclosedStatus{}
	}
	check(p.t, p.Send(&wire.Admit{Generation: p.Generation(), RequestID: req.RequestID, CallbackID: wire.Counter(step), Boundary: step, Context: binding, Operation: op}))
	a := p.next().(*wire.Admission)
	if a.Decision != expected || a.RequestID != req.RequestID || a.CallbackID != wire.Counter(step) {
		p.t.Fatalf("unexpected admission %+v", a)
	}
}

func TestActualRevokeAfterEffectSuppressesDisclosureAndPreservesUnknown(t *testing.T) {
	p := pair(t)
	v := vectors(t)[0]
	var live atomic.Bool
	live.Store(true)
	done := p.begin(v, &live)
	req := p.next().(*wire.Request)
	p.admit(req, wire.CheckpointAcquire, p.owner.Context, wire.DecisionAllow)
	p.admit(req, wire.CheckpointEffect, p.owner.Context, wire.DecisionAllow)
	live.Store(false)
	p.admit(req, wire.CheckpointDisclose, p.owner.Context, wire.DecisionDeny)
	check(t, p.Send(&wire.ResultFrame{Generation: p.Generation(), RequestID: req.RequestID, Method: wire.MethodBegin, TransferID: &v.u.begin.TransferID, Failure: &wire.ErrorCode{Code: wire.CodeUnknown}}))
	if !errors.Is(<-done, ErrUnknown) {
		t.Fatal("lost effect uncertainty")
	}
	if !errors.Is(<-p.begin(v, &live), ErrDenied) {
		t.Fatal("revoked call admitted")
	}
	if p.client.next != 1 {
		t.Fatal("second request escaped")
	}
}

// A check that fails without an answer is not a refusal: the caller may ask
// again, and Remote is told the same.
func TestACheckThatCannotFinishIsNotARefusal(t *testing.T) {
	p := pair(t)
	v := vectors(t)[0]
	var busy atomic.Bool
	target := Target{Binding: p.owner, Current: func(context.Context, model.AttachmentDescriptor, string) error {
		if busy.Load() {
			return errors.New("the store is busy")
		}
		return nil
	}}
	done := make(chan error, 1)
	go func() {
		_, err := p.client.transfer(t.Context(), target, v.u, v.u.begin)
		done <- err
	}()
	req := p.next().(*wire.Request)
	busy.Store(true)
	p.admit(req, wire.CheckpointAcquire, p.owner.Context, wire.DecisionUnavailable)
	busy.Store(false)
	check(t, p.Send(&wire.ResultFrame{Generation: p.Generation(), RequestID: req.RequestID, Method: wire.MethodBegin, TransferID: &v.u.begin.TransferID, Failure: &wire.ErrorCode{Code: wire.CodeUnavailable}}))
	if err := <-done; !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrDenied) {
		t.Fatal("refused", err)
	}
}

func TestConfirmKeepsAnUnfinishedCheckApartFromARefusal(t *testing.T) {
	p := pair(t)
	id, err := wire.ParseUuid4(transferID)
	check(t, err)
	proof := id
	proof[0] = 9
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	grant := func(result error, expires time.Duration) {
		p.client.mu.Lock()
		defer p.client.mu.Unlock()
		p.client.permits[id] = permit{proof, p.owner.origin(), time.Now().Add(expires), func(context.Context) error { return result }}
	}
	busy := errors.New("the store is busy")
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		result  error
		expires time.Duration
		proof   string
		want    error
	}{
		{"stands", t.Context(), nil, time.Minute, proof.String(), nil},
		{"busy", t.Context(), busy, time.Minute, proof.String(), ErrUnavailable},
		{"unavailable", t.Context(), ErrUnavailable, time.Minute, proof.String(), ErrUnavailable},
		{"cancelled", cancelled, nil, time.Minute, proof.String(), ErrUnavailable},
		{"denied", t.Context(), ErrDenied, time.Minute, proof.String(), ErrDenied},
		{"stale", t.Context(), ErrStale, time.Minute, proof.String(), ErrDenied},
		{"wrong proof", t.Context(), busy, time.Minute, id.String(), ErrDenied},
		{"expired", t.Context(), busy, -time.Second, proof.String(), ErrDenied},
	} {
		grant(tc.result, tc.expires)
		if err := p.client.Confirm(tc.ctx, id.String(), tc.proof); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	if err := p.client.Confirm(t.Context(), proof.String(), proof.String()); !errors.Is(err, ErrDenied) {
		t.Error("unknown grant", err)
	}
	// A page that closed during an unfinished check is a refusal.
	grant(busy, time.Minute)
	p.client.mu.Lock()
	delete(p.client.origins, p.owner.origin().ID)
	p.client.mu.Unlock()
	if err := p.client.Confirm(t.Context(), id.String(), proof.String()); !errors.Is(err, ErrDenied) {
		t.Error("closed page", err)
	}
}

func TestWrongGrant(t *testing.T) {
	p := pair(t)
	v := vectors(t)[0]
	var live atomic.Bool
	live.Store(true)
	done := p.begin(v, &live)
	req := p.next().(*wire.Request)
	wrong := p.owner.Context
	wrong.GrantRevision++
	p.admit(req, wire.CheckpointAcquire, wrong, wire.DecisionDeny)
	check(t, p.Send(&wire.ResultFrame{Generation: p.Generation(), RequestID: req.RequestID, Method: wire.MethodBegin, TransferID: &v.u.begin.TransferID, Failure: &wire.ErrorCode{Code: wire.CodeDenied}}))
	if !errors.Is(<-done, ErrDenied) {
		t.Fatal("changed grant accepted")
	}
}

func TestBrowserUploadRequest(t *testing.T) {
	p := pair(t)
	v := vectors(t)[0]
	var live atomic.Bool
	live.Store(true)
	owner := p.mounted(v, &live)
	d, err := v.u.descriptor.JSON()
	check(t, err)
	id := v.u.begin.TransferID
	body, err := json.Marshal(map[string]any{"method": "begin", "descriptor": json.RawMessage(d), "transferId": id.String(), "base": v.u.base})
	check(t, err)
	for _, bad := range []string{`{"method":"config","origin":"forged"}`, `{"method":"config","method":"config"}`, `{"method":"part","index":null,"bytes":"AA","transferId":"` + id.String() + `"}`} {
		if _, err := owner.UploadRequest(t.Context(), []byte(bad)); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		result, err := owner.UploadRequest(t.Context(), body)
		if err == nil && string(result) != `{"result":"pending","nextIndex":0,"received":0}` {
			err = errors.New("unexpected projected result " + string(result))
		}
		done <- err
	}()
	req := p.next().(*wire.Request)
	if req.Call != v.u.begin {
		t.Fatal("wrong transfer")
	}
	for _, step := range []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect, wire.CheckpointDisclose} {
		p.admit(req, step, p.owner.Context, wire.DecisionAllow)
	}
	check(t, p.Send(&wire.ResultFrame{Generation: p.Generation(), RequestID: req.RequestID, Method: wire.MethodBegin, TransferID: &id, Success: wire.Pending{}}))
	check(t, <-done)
}
