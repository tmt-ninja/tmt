package objecthub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }
func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func want(t *testing.T, got, expected any) {
	t.Helper()
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("got %#v, want %#v", got, expected)
	}
}

type fixture struct {
	*Service
	t        *testing.T
	root     string
	now      atomic.Int64
	incoming chan net.Conn
	store    *remotestore.Store
}

const host = "127.0.0.1:4180"

func fresh(t *testing.T, q objects.Quotas) *fixture {
	f := &fixture{t: t, root: t.TempDir(), incoming: make(chan net.Conn)}
	f.now.Store(1_000_000_000)
	f.start(q)
	return f
}

func (f *fixture) start(q objects.Quotas) {
	t := f.t
	store, err := remotestore.OpenServing(t.Context(), f.root)
	check(t, err)
	f.store = store
	t.Cleanup(func() { check(t, store.Close()) })
	s, err := open(t.Context(), store, host, "/base", []declaration{{"alpha", 16, true}, {"beta", 16, false}}, q, f.now.Load)
	check(t, err)
	s.connect = func(ctx context.Context, _ string) (net.Conn, error) {
		a, b := net.Pipe()
		select {
		case f.incoming <- b:
			return a, nil
		case <-ctx.Done():
			a.Close()
			b.Close()
			return nil, ctx.Err()
		}
	}
	f.Service = s
	t.Cleanup(func() { check(t, s.Close()) })
}

func (f *fixture) restart() *peer {
	check(f.t, f.Close())
	check(f.t, f.store.Close())
	f.start(f.quotas)
	return f.pair("alpha")
}

type peer struct {
	*fixture
	bus    *carrier.Bus
	name   string
	id     wire.Counter
	origin wire.Origin
}

func (f *fixture) accept(name string) *peer {
	f.t.Helper()
	select {
	case conn := <-f.incoming:
		link, err := carrier.Accept(conn, carrier.Expect{Host: host, Mount: "/base/x/" + name + "/"}, carrier.ContractBudgets(), time.Now().Add(3*time.Second))
		check(f.t, err)
		bus := carrier.StartBus(link, carrier.ContractBudgets(), carrier.ContractCaps(), nil)
		f.t.Cleanup(bus.Close)
		return &peer{fixture: f, bus: bus, name: name}
	case <-time.After(3 * time.Second):
		f.t.Fatal("no setup")
		return nil
	}
}

func (f *fixture) pair(name string) *peer {
	f.t.Helper()
	done := make(chan error, 1)
	go func() { _, err := f.Activate(f.t.Context(), name); done <- err }()
	p := f.accept(name)
	check(f.t, <-done)
	return p
}

func running(t *testing.T) *peer { return fresh(t, objects.ContractQuotas()).pair("alpha") }
func (p *peer) send(call wire.Call) {
	p.t.Helper()
	p.id++
	check(p.t, p.bus.Send(&wire.Request{Generation: p.bus.Generation(), RequestID: p.id, Origin: p.origin, Call: call}))
}

func (p *peer) next() wire.Frame {
	p.t.Helper()
	frame, _, err := p.bus.Recv(time.Now().Add(4 * time.Second))
	check(p.t, err)
	return frame
}

func (p *peer) answer(a *wire.Admit, d wire.Decision) {
	p.t.Helper()
	check(p.t, p.bus.Send(&wire.Admission{Generation: a.Generation, CallbackID: a.CallbackID, RequestID: a.RequestID, Decision: d}))
}

func (p *peer) request(call wire.Call, decide func(*wire.Admit) wire.Decision) *wire.ResultFrame {
	p.t.Helper()
	p.send(call)
	var steps []wire.Checkpoint
	for {
		switch x := p.next().(type) {
		case *wire.Admit:
			want(p.t, x.RequestID, p.id)
			steps = append(steps, x.Boundary)
			d := wire.DecisionAllow
			if decide != nil {
				d = decide(x)
			}
			p.answer(x, d)
		case *wire.ResultFrame:
			want(p.t, x.RequestID, p.id)
			want(p.t, x.Method, call.Method())
			if x.Failure == nil {
				expected := []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointDisclose}
				if call.Method().Mutates() {
					expected = []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect, wire.CheckpointDisclose}
				}
				want(p.t, steps, expected)
			}
			return x
		default:
			p.t.Fatalf("unexpected frame %T", x)
		}
	}
}
func (p *peer) ok(call wire.Call) wire.Success {
	p.t.Helper()
	r := p.request(call, nil)
	if r.Failure != nil {
		p.t.Fatalf("%T failed: %+v", call, r.Failure)
	}
	return r.Success
}
func (p *peer) fails(call wire.Call, code wire.Code) {
	p.t.Helper()
	want(p.t, p.request(call, nil).Failure, failure(code))
}

// Fixed frame vectors follow tests/objects/conformance.rs and
// src/object_service/tests/{flow,upload,observe}.rs.
func begin(i byte, data []byte) wire.BeginInput {
	policy, _ := wire.NewPolicy([]byte{1, 2, 3})
	return wire.BeginInput{TransferID: wire.Uuid4{6: 64, 8: 128, 15: i}, Namespace: wire.Bytes32(bytes.Repeat([]byte{7}, 32)), OpaqueKey: wire.Bytes32(bytes.Repeat([]byte{i}, 32)), Policy: policy, PayloadSHA256: sha256.Sum256(data), PayloadBytes: uint64(len(data))}
}
func status(b wire.BeginInput) wire.StatusInput {
	return wire.StatusInput{Namespace: b.Namespace, TransferID: b.TransferID, Policy: b.Policy}
}
func part(b wire.BeginInput, index uint32, data []byte) wire.PartInput {
	c, err := wire.NewChunk(data)
	if err != nil {
		panic(err)
	}
	return wire.PartInput{TransferID: b.TransferID, Index: index, Bytes: c}
}
func commit(b wire.BeginInput) wire.CommitInput   { return wire.CommitInput{TransferID: b.TransferID} }
func discard(b wire.BeginInput) wire.DiscardInput { return wire.DiscardInput{TransferID: b.TransferID} }
func read(b wire.BeginInput) wire.ReadInput {
	return wire.ReadInput{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadBytes: b.PayloadBytes, PayloadSHA256: b.PayloadSHA256, Count: 32768}
}
func stored(b wire.BeginInput) wire.Committed {
	return wire.Committed{OpaqueKey: b.OpaqueKey, PayloadBytes: b.PayloadBytes, PayloadSHA256: b.PayloadSHA256}
}
func (p *peer) upload(b wire.BeginInput, data []byte) {
	p.t.Helper()
	want(p.t, p.ok(b), wire.Pending{})
	for i := 0; i < len(data); i += 32768 {
		n := min(i+32768, len(data))
		want(p.t, p.ok(part(b, uint32(i/32768), data[i:n])), wire.Progress{Received: uint64(n), NextIndex: uint32(i/32768 + 1)})
	}
	want(p.t, p.ok(commit(b)), stored(b))
}
func (p *peer) usage() wire.Usage { return p.ok(wire.UsageScope{}).(wire.UsageResult).Usage }
