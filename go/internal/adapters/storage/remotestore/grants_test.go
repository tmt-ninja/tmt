package remotestore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/edsig"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const pairingOffer = "22222222-2222-4222-8222-222222222222"

func fixtureBrowserGrant() (remoteprotocol.Grant, ed25519.PrivateKey) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{42}, ed25519.SeedSize))
	return remoteprotocol.Grant{
		ClientID:  "11111111-1111-4111-8111-111111111111",
		PublicKey: [32]byte(key.Public().(ed25519.PublicKey)),
		Kind:      "browser", Origin: "http://127.0.0.1:8765", Name: "Browser", Agents: "all",
		Scopes: []string{"status.read"}, Mode: "direct", IssuedAtMs: uint64(time.Now().UnixMilli()), Revision: 1,
	}, key
}

func TestCommitRemoteGrantPublishesMemberAndAuditTogether(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	store, err := OpenServing(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	grant, key := fixtureBrowserGrant()
	digest := sha256.Sum256([]byte("exact receipt bytes"))
	if member, err := store.CommitGrant(ctx, grant, pairingOffer, digest); member != grant.ClientID || err != nil {
		t.Fatalf("paired member = %q, %v", member, err)
	}
	if _, err := store.CommitGrant(ctx, grant, pairingOffer, digest); !errors.Is(err, errAlreadyPaired) {
		t.Fatalf("duplicate pairing = %v", err)
	}
	machine, err := store.Machine(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var associated, role string
	err = store.db.QueryRowContext(ctx, `SELECT mm.member_id,m.role FROM member_machines mm JOIN members m
		ON mm.remote_id=m.remote_id AND mm.member_id=m.member_id WHERE mm.remote_id=?1 AND mm.client_id=?2`,
		machine.ID, grant.ClientID).Scan(&associated, &role)
	if err != nil || associated != grant.ClientID || role != "user" {
		t.Fatalf("member mapping = %q, %q, %v", associated, role, err)
	}
	var operation, offer, resources, decision string
	var savedDigest []byte
	err = store.db.QueryRowContext(ctx, "SELECT operation,envelope_id,resources_json,decision,digest FROM audit").
		Scan(&operation, &offer, &resources, &decision, &savedDigest)
	if err != nil || operation != "remote.pair" || offer != pairingOffer || resources != `["`+grant.ClientID+`"]` ||
		decision != "committed" || !bytes.Equal(savedDigest, digest[:]) {
		t.Fatalf("audit = %q, %q, %q, %q, %x, %v", operation, offer, resources, decision, savedDigest, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenServing(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	got, exists, err := reopened.Grant(ctx, grant.ClientID)
	if err != nil || !exists || !reflect.DeepEqual(got, grant) {
		t.Fatalf("reopened grant = %+v, %t, %v", got, exists, err)
	}
	challenge := []byte("private Remote store fixture")
	if !edsig.Verify(got.PublicKey[:], challenge, ed25519.Sign(key, challenge)) {
		t.Fatal("reopened grant key did not verify its fixture signature")
	}
	for _, origin := range []string{grant.Origin, "http://127.0.0.1:8766"} {
		if got, err := reopened.HasLiveBrowserGrant(ctx, grant.PublicKey, origin, grant.IssuedAtMs); got != (origin == grant.Origin) || err != nil {
			t.Fatalf("automatic cancellation proof = %t, %v for %s", got, err, origin)
		}
	}
}

func TestRemotePairAuditFailureRollsBackAllAdmission(t *testing.T) {
	ctx := t.Context()
	store, err := OpenServing(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.db.ExecContext(ctx, `CREATE TRIGGER fail_audit BEFORE INSERT ON audit
		BEGIN SELECT raise(ABORT,'fixture audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	grant, _ := fixtureBrowserGrant()
	if _, err := store.CommitGrant(ctx, grant, pairingOffer, [32]byte{}); err == nil {
		t.Fatal("pairing succeeded despite the failed audit insert")
	}
	for _, statement := range []string{"SELECT count(*) FROM grants", "SELECT count(*) FROM members",
		"SELECT count(*) FROM member_machines", "SELECT count(*) FROM machine"} {
		var count int
		if err := store.db.QueryRowContext(ctx, statement).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s after rollback = %d, %v", statement, count, err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.CommitGrant(canceled, grant, pairingOffer, [32]byte{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled pairing = %v", err)
	}
}
