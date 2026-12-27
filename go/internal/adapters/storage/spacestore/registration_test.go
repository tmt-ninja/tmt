package colabstore

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func registrationProof(purpose string, key [32]byte, issued uint64) colabmodel.DeviceProof {
	var input []byte
	for _, b := range [][]byte{[]byte("tmt-ext-cert-v1"), []byte("colab"), []byte(purpose), key[:], strconv.AppendUint(nil, issued, 10)} {
		input = binary.BigEndian.AppendUint32(input, uint32(len(b)))
		input = append(input, b...)
	}
	seed := [32]byte{9}
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed[:]), input)
	return colabmodel.DeviceProof{PublicKey: base64.RawURLEncoding.EncodeToString(key[:]), IssuedAt: issued, Signature: base64.RawURLEncoding.EncodeToString(sig)}
}

func TestRemotePrincipalDoesNotConferOwnerAccess(t *testing.T) {
	public := colabmodel.SigningPublicKey([32]byte{9})
	user := DeviceContext{
		ID: "00000000-0000-4000-8000-000000000001", Kind: "browser", Origin: "https://team.example",
		MemberID: "00000000-0000-4000-8000-000000000002", MemberKind: "person", MemberRole: "user",
		PublicKey: b64(public[:]), Revision: 1,
	}
	agent := user
	agent.Kind, agent.MemberKind = "cli", "agent"
	owner := user
	owner.MemberRole, owner.Owner = "owner", true
	for _, c := range []DeviceContext{user, agent, owner} {
		if _, err := c.Key(); !c.validMember() || err != ErrDenied {
			t.Fatalf("wrong principal or owner admission for %s", c.MemberKind)
		}
	}
	for _, c := range []DeviceContext{user, agent} {
		c.Confirmed = true
		if _, err := c.PageKey(); err != ErrDenied {
			t.Fatalf("a confirmed %s works as the owner", c.MemberKind)
		}
	}
	if _, err := owner.PageKey(); err != ErrDenied {
		t.Fatal("an owner browser that nobody confirmed works on pages")
	}
	owner.Confirmed = true
	if _, err := owner.PageKey(); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Key(); err != ErrDenied {
		t.Fatal("a remote owner became the local owner")
	}
	for _, change := range []func(*DeviceContext){
		func(c *DeviceContext) { c.MemberID = "" },
		func(c *DeviceContext) { c.Revision = 0 },
		func(c *DeviceContext) { c.PublicKey = "" },
		func(c *DeviceContext) { c.MemberID = "invalid" },
		func(c *DeviceContext) { c.MemberKind = "agent" },
		func(c *DeviceContext) { c.MemberRole = "editor" },
		func(c *DeviceContext) { c.Owner = true },
		func(c *DeviceContext) { c.Origin = "http://localhost" },
		func(c *DeviceContext) { c.Origin = "https://team.example/path" },
		func(c *DeviceContext) { c.Kind = "cli" },
	} {
		c := user
		change(&c)
		if c.validMember() {
			t.Errorf("accepted inconsistent member context for %s", c.ID)
		}
	}
}

// Two tabs of one paired browser register the same device with the same keys
// at once (#8025). Both requests are queued behind the store's one connection
// before the clock moves, so a request that judged the winner's certificate
// against a clock read before it got the transaction would be denied.
func TestConcurrentIdenticalFirstRegistrationsBothSucceed(t *testing.T) {
	s, _ := fixtureStore(t)
	var clock atomic.Int64
	clock.Store(1000)
	s.now = func() time.Time { return time.UnixMilli(clock.Load()) }
	key := &Keyring{}
	key.owner = colabmodel.SigningPublicKey(key.seed)
	var err error
	if key.space, err = colabmodel.SpaceID(key.owner); err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	remote := colabmodel.SigningPublicKey([32]byte{9})
	device := DeviceContext{ID: "00000000-0000-4000-8000-000000000001", Kind: "browser", Origin: "http://localhost", Name: "Laptop", PublicKey: base64.RawURLEncoding.EncodeToString(remote[:]), Owner: true, Revision: 1}
	req := Registration{ID: device.ID, Sign: registrationProof("sign", colabmodel.SigningPublicKey([32]byte{1}), 1000), Enc: registrationProof("enc", [32]byte{7}, 1000)}

	ctx := t.Context()
	held, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		outcome []byte
		err     error
	}
	results := make(chan result, 2)
	for waiting := int64(1); waiting <= 2; waiting++ {
		go func() {
			outcome, err := s.Register(ctx, key, device, req)
			results <- result{outcome, err}
		}()
		deadline := time.Now().Add(10 * time.Second)
		for s.db.Stats().WaitCount < waiting {
			if time.Now().After(deadline) {
				t.Fatalf("registration %d never queued for the store connection", waiting)
			}
			time.Sleep(time.Millisecond)
		}
	}
	clock.Store(2000)
	if err = held.Close(); err != nil {
		t.Fatal(err)
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("concurrent identical registration failed: %v, %v", first.err, second.err)
	}
	if !bytes.Equal(first.outcome, second.outcome) || !bytes.Contains(first.outcome, []byte("issuerStatement")) {
		t.Fatal("concurrent identical registrations returned different outcomes")
	}
	assertCount(t, s, "SELECT count(*) FROM devices", 1)
	assertCount(t, s, "SELECT count(*) FROM device_registrations", 1)
}
