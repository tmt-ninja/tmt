package objecthub

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

func TestInterruptedNamespaceRemovalKeepsChargeUntilConfirmed(t *testing.T) {
	p := running(t)
	data := []byte("hello")
	b := begin(7, data)
	p.upload(b, data)
	before := p.usage()
	dir := filepath.Join(p.root, "alpha", "objects", "blobs")
	check(t, os.Chmod(dir, 0755))
	remove := wire.NamespaceInput{Namespace: b.Namespace}
	p.fails(remove, wire.CodeUnknown)
	check(t, os.Chmod(dir, 0700))
	want(t, p.usage(), before)
	want(t, p.ok(remove), wire.Removed{})
	after := p.usage()
	want(t, after.Entries, uint32(0))
	want(t, after.RetainedIdentities, before.RetainedIdentities)
	want(t, after.ChargedBytes < before.ChargedBytes, true)
}

func TestInterruptedCommitPreservesAdoptionUntilReopen(t *testing.T) {
	p := running(t)
	data := []byte("hello")
	b := begin(7, data)
	p.ok(b)
	p.ok(part(b, 0, data))
	// The adoption transaction precedes publication. An unsafe destination
	// stops publication while leaving the staged original intact.
	dest := filepath.Join(p.root, "alpha", "objects", "blobs")
	check(t, os.Mkdir(dest, 0700))
	check(t, os.Chmod(dest, 0755))
	p.fails(commit(b), wire.CodeUnknown)
	check(t, os.Chmod(dest, 0700))
	before := p.usage()
	ledger := func() []byte {
		body, err := os.ReadFile(filepath.Join(p.root, "remote", "objects.db"))
		check(t, err)
		return body
	}
	snapshot := ledger()
	want(t, p.ok(status(b)), wire.StateResult{State: wire.StateUnknown})
	want(t, ledger(), snapshot)
	p = p.restart()
	want(t, p.ok(status(b)), stored(b))
	want(t, p.ok(commit(b)), stored(b))
	want(t, p.ok(read(b)).(wire.ReadResult).Bytes.Bytes(), data)
	want(t, p.usage().RetainedIdentities, before.RetainedIdentities)
}

func TestCommitPublishesExactBytesAndRetriesReturnSameReceipt(t *testing.T) {
	p := running(t)
	data := []byte("hello")
	b := begin(7, data)
	p.upload(b, data)
	want(t, p.ok(status(b)), stored(b))
	want(t, p.ok(read(b)).(wire.ReadResult).Bytes.Bytes(), data)
	want(t, p.ok(b), stored(b))
	want(t, p.ok(commit(b)), stored(b))
}

func TestUploadPinsOriginalAndResumesAcrossRestartWithinOneExtension(t *testing.T) {
	p := running(t)
	data := []byte("hello")
	b := begin(4, data)
	want(t, p.ok(b), wire.Pending{})
	before := p.usage()
	want(t, before.ActiveUploads, uint32(1))
	idle, err := p.WhileIdle(t.Context(), func() { t.Fatal("pending restart") })
	check(t, err)
	want(t, idle, false)
	for i := range 5 {
		changed := b
		switch i {
		case 0:
			changed.Policy = wire.Policy{}
		case 1:
			changed.Namespace[0]++
		case 2:
			changed.OpaqueKey[0]++
		case 3:
			changed.PayloadBytes++
		case 4:
			changed.PayloadSHA256[0]++
		}
		p.fails(changed, wire.CodeConflict)
	}
	other := p.pair("beta")
	for _, call := range []wire.Call{part(b, 0, data), commit(b), discard(b)} {
		other.fails(call, wire.CodeUnavailable)
	}
	want(t, other.ok(status(b)), wire.StateResult{State: wire.StateNotObserved})
	other.upload(b, data)
	p.fails(part(b, 0, data[:3]), wire.CodeInvalid)
	p.fails(part(b, 1, data), wire.CodeConflict)
	p.fails(commit(b), wire.CodeConflict)
	for range 2 {
		r := p.request(part(b, 0, data), func(a *wire.Admit) wire.Decision {
			want(t, a.Operation.Input, wire.PartAdmit{TransferID: b.TransferID, Length: 5, Retained: wire.Retained{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, Policy: b.Policy, PayloadSHA256: b.PayloadSHA256, PayloadBytes: 5}})
			return wire.DecisionAllow
		})
		want(t, r.Success, wire.Progress{NextIndex: 1, Received: 5})
	}
	p.fails(part(b, 0, []byte("other")), wire.CodeConflict)
	want(t, p.usage(), before)
	prior := p.ok(status(b)).(wire.Pending)
	p = p.restart()
	want(t, p.ok(status(b)), prior)
	want(t, p.ok(commit(b)), stored(b))
	p = p.restart()
	p.now.Add(86400001)
	want(t, p.ok(status(b)), stored(b))
	want(t, p.ok(read(b)).(wire.ReadResult).Bytes.Bytes(), data)
}

func TestTerminalTransfersDoNotReopenOnRetry(t *testing.T) {
	p := running(t)
	b := begin(1, []byte("hello"))
	p.ok(b)
	before := p.usage()
	for _, call := range []wire.Call{discard(b), discard(b), b, status(b)} {
		want(t, p.ok(call), wire.StateResult{State: wire.StateDiscarded})
	}
	u := p.usage()
	want(t, u.Entries, uint32(0))
	want(t, u.ActiveUploads, uint32(0))
	want(t, u.RetainedIdentities, uint32(1))
	want(t, u.ChargedBytes < before.ChargedBytes, true)
	bad := begin(2, []byte("abc"))
	p.ok(bad)
	p.ok(part(bad, 0, []byte("def")))
	p.fails(commit(bad), wire.CodeInvalid)
	p.fails(read(bad), wire.CodeNotFound)
	want(t, p.ok(status(bad)).(wire.Pending).Received, uint64(3))
	p.ok(discard(bad))
	p.upload(begin(3, nil), nil)
}

func TestPendingUploadExpiryCannotMoveDuringAdmission(t *testing.T) {
	for _, at := range []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect, wire.CheckpointDisclose} {
		p := running(t)
		b := begin(4, []byte("x"))
		p.ok(b)
		if at == wire.CheckpointDisclose {
			p.ok(part(b, 0, []byte("x")))
		}
		expiry := int64(*p.ok(status(b)).(wire.Pending).ExpiresAtMs)
		p.now.Store(expiry - 1000)
		var call wire.Call = part(b, 0, []byte("x"))
		if at == wire.CheckpointDisclose {
			call = commit(b)
		}
		r := p.request(call, func(a *wire.Admit) wire.Decision {
			if a.Boundary == at {
				p.now.Store(expiry)
			}
			return wire.DecisionAllow
		})
		if at == wire.CheckpointDisclose {
			want(t, r.Failure, failure(wire.CodeUnknown))
			want(t, p.ok(status(b)), stored(b))
		} else {
			want(t, r.Failure, failure(wire.CodeUnavailable))
			want(t, p.ok(status(b)), wire.StateResult{State: wire.StateExpired})
			want(t, p.ok(b), wire.StateResult{State: wire.StateExpired})
		}
	}
}

func TestUploadRefusalFencesEffectAndDisclosure(t *testing.T) {
	p := running(t)
	var id byte
	for _, d := range []wire.Decision{wire.DecisionDeny, wire.DecisionUnavailable} {
		for _, step := range []wire.Checkpoint{wire.CheckpointAcquire, wire.CheckpointEffect, wire.CheckpointDisclose} {
			id++
			b := begin(id, nil)
			before := p.usage()
			r := p.request(b, func(a *wire.Admit) wire.Decision {
				if a.Boundary == step {
					return d
				}
				return wire.DecisionAllow
			})
			code := wire.CodeDenied
			if d == wire.DecisionUnavailable {
				code = wire.CodeUnavailable
			}
			if step == wire.CheckpointDisclose {
				code = wire.CodeUnknown
			}
			want(t, r.Failure, failure(code))
			if step == wire.CheckpointDisclose {
				want(t, p.usage().ActiveUploads, before.ActiveUploads+1)
				want(t, p.ok(status(b)).(wire.Pending).Received, uint64(0))
			} else {
				want(t, p.usage(), before)
				want(t, p.ok(b), wire.Pending{})
			}
		}
	}
}

func TestNamespaceRemovalAtEffectPreventsPartAndFutureUploads(t *testing.T) {
	p := running(t)
	b := begin(6, []byte("x"))
	p.ok(b)
	h := p.find("alpha").backend
	r := p.request(part(b, 0, []byte("x")), func(a *wire.Admit) wire.Decision {
		if a.Boundary == wire.CheckpointEffect {
			check(t, h.RemoveNamespace(t.Context(), objects.ID(b.Namespace)))
		}
		return wire.DecisionAllow
	})
	want(t, r.Failure, failure(wire.CodeUnavailable))
	p.fails(begin(8, nil), wire.CodeConflict)
	want(t, p.usage().Entries, uint32(0))
}

func TestUploadCapacityKeepsTypedLimitAndPriorUsage(t *testing.T) {
	for _, v := range []struct {
		limit wire.Limit
		set   func(*objects.Quotas)
	}{
		{wire.LimitActiveIntents, func(q *objects.Quotas) { q.ActiveIntents = 1 }},
		{wire.LimitRetainedExtension, func(q *objects.Quotas) { q.RetainedExtension = 1 }},
		{wire.LimitRetainedInstallation, func(q *objects.Quotas) { q.RetainedInstallation = 1 }},
		{wire.LimitNamespaceEntries, func(q *objects.Quotas) { q.NamespaceEntries = 1; q.NamespaceBytes = 16896 }},
		{wire.LimitExtensionEntries, func(q *objects.Quotas) { q.ExtensionEntries = 1; q.ExtensionBytes = 37376 }},
		{wire.LimitInstallationEntries, func(q *objects.Quotas) { q.InstallationEntries = 1; q.InstallationBytes = 299520 }},
		{wire.LimitNamespaceBytes, func(q *objects.Quotas) { q.NamespaceBytes = 16896 }},
		{wire.LimitExtensionBytes, func(q *objects.Quotas) { q.ExtensionBytes = 37376 }},
		{wire.LimitInstallationBytes, func(q *objects.Quotas) { q.InstallationBytes = 299520 }},
	} {
		q := objects.ContractQuotas()
		v.set(&q)
		p := fresh(t, q).pair("alpha")
		b := begin(1, []byte("x"))
		p.ok(b)
		before := p.usage()
		want(t, before.ChargedBytes, uint64(37376))
		want(t, p.request(begin(2, nil), nil).Failure, &wire.ErrorCode{Code: wire.CodeCapacity, Limit: v.limit})
		want(t, p.usage(), before)
		p.ok(discard(b))
		if v.limit == wire.LimitActiveIntents {
			p.ok(begin(2, nil))
		}
		if v.limit == wire.LimitRetainedExtension || v.limit == wire.LimitRetainedInstallation {
			want(t, p.request(begin(2, nil), nil).Failure, &wire.ErrorCode{Code: wire.CodeCapacity, Limit: v.limit})
		}
	}
}
