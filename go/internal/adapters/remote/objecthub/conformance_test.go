package objecthub

import (
	"net"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
)

// Test the version-4 management rows with a real R1 peer. Local activation
// never offers sync versions.
func syncPair(t *testing.T, start bool) *peer {
	f := fresh(t, objects.ContractQuotas())
	until := time.Now().Add(3 * time.Second)
	done := make(chan error, 1)
	go func() {
		link, err := carrier.NegotiateSync(until, func() (net.Conn, carrier.Offer, error) {
			conn, err := f.connect(t.Context(), "alpha")
			return conn, carrier.Offer{Host: host, Mount: f.mount("alpha"), Generation: uuid()}, err
		})
		if err == nil {
			f.mu.Lock()
			d := f.find("alpha")
			d.active = f.newChannel(d, carrier.StartBus(link, carrier.ContractBudgets(), carrier.ContractCaps(), f.budget))
			if start {
				d.active.start()
			}
			f.mu.Unlock()
		}
		done <- err
	}()
	p := f.accept("alpha")
	check(t, <-done)
	return p
}

func TestListPagesCommittedKeysAndRemovalPreservesTransferIdentities(t *testing.T) {
	p := syncPair(t, true)
	data := []byte("x")
	for _, i := range []byte{3, 1, 2} {
		p.upload(begin(i, data), data)
	}
	b := begin(2, data)
	p.ok(begin(4, nil))
	list := wire.ListInput{Namespace: b.Namespace, Limit: 2}
	page := p.ok(list).(wire.Listing)
	want(t, len(page.Entries), 2)
	want(t, page.Entries[0].OpaqueKey, begin(1, data).OpaqueKey)
	want(t, page.Entries[1], wire.Listed{OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: 1, AdoptedAtMs: uint64(p.now.Load())})
	want(t, page.Next, &b.OpaqueKey)
	list.After = page.Next
	page = p.ok(list).(wire.Listing)
	want(t, len(page.Entries), 1)
	want(t, page.Next == nil, true)
	want(t, page.Entries[0].OpaqueKey, begin(3, data).OpaqueKey)
	remove := wire.RemoveInput{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: 1}
	before := p.usage()
	for i := range 2 {
		wrong := remove
		if i == 0 {
			wrong.PayloadBytes++
		} else {
			wrong.PayloadSHA256[0]++
		}
		p.fails(wrong, wire.CodeConflict)
		want(t, p.usage(), before)
	}
	want(t, p.ok(remove), wire.Removed{})
	after := p.usage()
	want(t, after.Entries, before.Entries-1)
	want(t, after.ChargedBytes, before.ChargedBytes-4096)
	want(t, after.RetainedIdentities, before.RetainedIdentities)
	p.fails(read(b), wire.CodeNotFound)
	p.fails(begin(2, []byte("other")), wire.CodeConflict)
	p.ok(wire.NamespaceInput{Namespace: b.Namespace})
	want(t, p.usage().Entries, uint32(0))
	p.fails(begin(5, nil), wire.CodeConflict)
	p = p.restart()
	p.fails(begin(6, nil), wire.CodeConflict)
}

func TestOnlyLocalExtensionCanManageNamespacesEvenWithMountedOwnerGrant(t *testing.T) {
	p := syncPair(t, true)
	b := begin(1, []byte("x"))
	p.upload(b, []byte("x"))
	before := p.usage()
	remove := wire.NamespaceInput{Namespace: b.Namespace}
	for _, owner := range []*OwnerBinding{nil, {DeviceID: uuid(), GrantRevision: 1, Current: func() (bool, error) { return true, nil }}} {
		tab := p.tab(owner)
		for _, call := range []wire.Call{remove, wire.UsageScope{Namespace: &b.Namespace}, wire.ListInput{Namespace: b.Namespace, Limit: 1}, wire.RemoveInput{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: 1}} {
			p.send(call)
			want(t, p.next().(*wire.ResultFrame).Failure, failure(wire.CodeDenied))
		}
		tab.Close()
		p.notice(tab, wire.OriginClosed)
	}
	p.origin = wire.Origin{}
	for _, boundary := range []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect, wire.CheckpointDisclose} {
		r := p.request(remove, func(a *wire.Admit) wire.Decision {
			want(t, a.Context, wire.Context{Kind: wire.ContextLocalExtension})
			if a.Boundary == boundary {
				return wire.DecisionDeny
			}
			return wire.DecisionAllow
		})
		if boundary == wire.CheckpointDisclose {
			want(t, r.Failure, failure(wire.CodeUnknown))
			break
		}
		want(t, r.Failure, failure(wire.CodeDenied))
		want(t, p.usage(), before)
		want(t, p.ok(read(b)).(wire.ReadResult).Bytes.Bytes(), []byte("x"))
	}
	after := p.usage()
	want(t, after.Entries, uint32(0))
	want(t, after.RetainedIdentities, before.RetainedIdentities)
	want(t, p.ok(remove), wire.Removed{})
	want(t, p.usage(), after)
}

func TestTombstoneCapacityRefusesWithoutChargingNamespace(t *testing.T) {
	q := objects.ContractQuotas()
	q.NamespaceBytes = 0
	p := fresh(t, q).pair("alpha")
	before := p.usage()
	r := p.request(wire.NamespaceInput{Namespace: begin(1, nil).Namespace}, nil)
	want(t, r.Failure, &wire.ErrorCode{Code: wire.CodeCapacity, Limit: wire.LimitNamespaceBytes})
	want(t, p.usage(), before)
}

func TestSmallObjectsChargeNamespaceAndExtensionOverhead(t *testing.T) {
	p := running(t)
	var charge uint64 = 4608
	for i := range 16 {
		data := []byte("x")[:i%2]
		p.upload(begin(byte(i), data), data)
		charge += 8192 + uint64(i%2)*4096
	}
	b := begin(1, nil)
	want(t, p.ok(wire.UsageScope{Namespace: &b.Namespace}), wire.UsageResult{Usage: wire.Usage{ChargedBytes: charge, Entries: 16, RetainedIdentities: 16}})
	want(t, p.usage().ChargedBytes, charge+20480)
}

// Withhold both effect decisions until the two workers have reached them.
func (p *peer) race(left, right wire.Call) [2]*wire.ResultFrame {
	p.send(left)
	first := p.id
	p.send(right)
	var effects []*wire.Admit
	for len(effects) < 2 {
		a := p.next().(*wire.Admit)
		if a.Boundary == wire.CheckpointEffect {
			effects = append(effects, a)
		} else {
			want(p.t, a.Boundary, wire.CheckpointAcquire)
			p.answer(a, wire.DecisionAllow)
		}
	}
	for _, a := range effects {
		p.answer(a, wire.DecisionAllow)
	}
	var results [2]*wire.ResultFrame
	for results[0] == nil || results[1] == nil {
		switch x := p.next().(type) {
		case *wire.Admit:
			want(p.t, x.Boundary, wire.CheckpointDisclose)
			p.answer(x, wire.DecisionAllow)
		case *wire.ResultFrame:
			results[x.RequestID-first] = x
		}
	}
	return results
}

func TestConcurrentEffectsPreserveImmutableReceipts(t *testing.T) {
	q := objects.ContractQuotas()
	q.NamespaceEntries = 1
	p := fresh(t, q).pair("alpha")
	pair := p.race(begin(1, nil), begin(2, nil))
	want(t, p.usage().Entries, uint32(1))
	if pair[0].Failure == nil {
		pair[0], pair[1] = pair[1], pair[0]
	}
	want(t, pair[0].Failure, &wire.ErrorCode{Code: wire.CodeCapacity, Limit: wire.LimitNamespaceEntries})
	want(t, pair[1].Success, wire.Pending{})
	for i := range 3 {
		p := running(t)
		b := begin(1, nil)
		p.ok(b)
		switch i {
		case 0:
			rs := p.race(commit(b), discard(b))
			final := p.ok(status(b))
			if final == stored(b) {
				want(t, rs[0].Success, stored(b))
				want(t, rs[1].Success, nil)
			} else {
				want(t, final, wire.StateResult{State: wire.StateDiscarded})
				want(t, rs[1].Success, final)
				want(t, rs[0].Success, nil)
			}
		case 1:
			rs := p.race(commit(b), wire.NamespaceInput{Namespace: b.Namespace})
			want(t, rs[1].Success, wire.Removed{})
			p.fails(read(b), wire.CodeNotFound)
			want(t, p.usage().Entries, uint32(0))
		case 2:
			rs := p.race(commit(b), commit(b))
			for _, r := range rs {
				if r.Failure != nil {
					// A pending upload that changed before invocation is fenced.
					want(t, r.Failure, failure(wire.CodeUnavailable))
				} else {
					want(t, r.Success, stored(b))
				}
			}
			want(t, p.ok(commit(b)), stored(b))
			want(t, p.usage().Entries, uint32(1))
		}
	}
}

func TestEightQueuedUploadsKeepCallbackOrderAndRequestCorrelation(t *testing.T) {
	p := running(t)
	for i := range 8 {
		p.send(begin(byte(i+1), nil))
	}
	steps := map[wire.Counter][]wire.Checkpoint{}
	var last wire.Counter
	for completed := 0; completed < 8; {
		switch x := p.next().(type) {
		case *wire.Admit:
			want(t, x.CallbackID, last+1)
			last = x.CallbackID
			steps[x.RequestID] = append(steps[x.RequestID], x.Boundary)
			p.answer(x, wire.DecisionAllow)
		case *wire.ResultFrame:
			want(t, steps[x.RequestID], []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect, wire.CheckpointDisclose})
			want(t, x.Success, wire.Pending{})
			completed++
		}
	}
	want(t, p.usage().ActiveUploads, uint32(8))
}
