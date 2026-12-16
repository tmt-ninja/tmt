package serve

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestBrowserMemberChangesFollowTheOwnerPolicy(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	seed := [32]byte{2}
	sign := ed25519.NewKeyFromSeed(seed[:])
	op := 90
	manage := func(operation string, payload object) {
		t.Helper()
		c, err := f.Catalog(t.Context())
		must(t, err)
		raw := wire(t, payload)
		now := uint64(time.Now().UnixMilli())
		op++
		r := colabmodel.ManagementRequest{Space: f.Space(), Page: id(1), ExpectedRevision: c.Revision, OperationID: id(op), Operation: operation, Payload: raw, SenderDevice: id(2), IssuedAt: now, ExpiresAt: now + 60_000}
		input, err := r.Encode()
		must(t, err)
		f.request(t, "POST", BrowserManagementPath, wire(t, object{"request": encode(input), "payload": encode(raw), "signature": encode(ed25519.Sign(sign, input))}), device(t, 2), 200)
	}
	authority := func() *colabmodel.Authority {
		t.Helper()
		snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
		must(t, err)
		return snap.Authority
	}
	add := func(member string) {
		t.Helper()
		public, _, err := ed25519.GenerateKey(rand.Reader)
		must(t, err)
		enc, err := ecdh.X25519().GenerateKey(rand.Reader)
		must(t, err)
		manage("member.add", object{"memberId": member, "role": "viewer", "signKey": encode(public), "encKey": encode(enc.PublicKey().Bytes()), "pages": []any{id(1)}})
	}
	initial := authority()
	epoch := initial.Policy.Epoch
	// Shared history: the member joins the retained epochs, no rotation.
	add(id(70))
	if a := authority(); a.Policy.Epoch != epoch {
		t.Fatal("shared join rotated", a.Policy.Epoch)
	} else if a.UnrelatedSince(initial.Head.Revision) {
		t.Fatal("member enrollment treated as unrelated")
	} else if g, ok := a.Principal("member", id(70)); !ok || g.Role != "viewer" || g.Revoked {
		t.Fatal("not added", g)
	}
	manage("member.role", object{"memberId": id(70), "role": "editor", "pages": []any{id(1)}})
	if g, _ := authority().Principal("member", id(70)); g.Role != "editor" || authority().Policy.Epoch != epoch {
		t.Fatal("role", g.Role)
	}
	manage("member.remove", object{"memberId": id(70), "pages": []any{id(1)}})
	if g, _ := authority().Principal("member", id(70)); !g.Revoked || authority().Policy.Epoch != epoch+1 {
		t.Fatal("removal kept access or the epoch", g, authority().Policy.Epoch)
	}
	// Current history: a new member reads only a new epoch.
	manage("page.history", object{"pageId": id(1), "mode": "current"})
	before := authority().Policy.Epoch
	add(id(71))
	if a := authority(); a.Policy.Epoch != before+1 {
		t.Fatal("current join kept the epoch", a.Policy.Epoch, before)
	}
}
