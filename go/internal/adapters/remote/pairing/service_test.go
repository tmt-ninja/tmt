package pairing

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type pairStore struct {
	grants []remoteprotocol.Grant
	digest [sha256.Size]byte
	err    error
}

func (store *pairStore) CommitGrant(_ context.Context, grant remoteprotocol.Grant, _ string, digest [sha256.Size]byte) (string, error) {
	if store.err != nil {
		return "", store.err
	}
	store.grants = append(store.grants, grant)
	store.digest = digest
	return "retained-member", nil
}

func (store *pairStore) HasLiveBrowserGrant(_ context.Context, key [32]byte, origin string, now uint64) (bool, error) {
	for _, grant := range store.grants {
		if grant.Kind == "browser" && grant.PublicKey == key && grant.Origin == origin && grant.LiveAt(now) {
			return true, nil
		}
	}
	return false, nil
}

func TestRemoteManualPairingPublishesOneReceiptAfterCommit(t *testing.T) {
	service, store, now := pairingFixture()
	owner, err := service.Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	candidate, code := pairRequest(t, service, owner, 9, false, false)
	origin := service.origin
	if got := service.Submit(t.Context(), candidate, &origin, false); got.Outcome != Pending || len(store.grants) != 0 {
		t.Fatalf("unconfirmed enrollment = %v, %d durable grants", got.Outcome, len(store.grants))
	}
	event := <-owner.Events
	if event.Kind != "browser" || event.Origin != origin || event.Words == [4]string{} {
		t.Fatalf("owner candidate event = %+v", event)
	}
	competing, _ := pairRequest(t, service, owner, 10, false, false)
	if got := service.Submit(t.Context(), competing, &origin, false); got.Outcome != Refused {
		t.Fatalf("a competing candidate replaced the pinned device: %v", got.Outcome)
	}
	service.Confirm(t.Context(), owner.ID, remoteprotocol.OwnerPolicy{})
	end := <-owner.Events
	if end.End != "paired" || end.ClientID == "" || end.MemberID != "retained-member" || len(store.grants) != 1 {
		t.Fatalf("owner outcome = %+v, durable grants = %d", end, len(store.grants))
	}
	if service.offer.code != [16]byte{} || service.Descriptor(origin) != nil {
		t.Fatal("a confirmed offer exposed its code or public descriptor")
	}
	first := service.Submit(t.Context(), candidate, &origin, false)
	exact := service.Submit(t.Context(), candidate, &origin, false)
	if first.Outcome != Receipt || exact.Outcome != Receipt || first.Proof != exact.Proof ||
		!bytes.Equal(first.Receipt, exact.Receipt) || sha256.Sum256(exact.Receipt) != store.digest || len(store.grants) != 1 {
		t.Fatal("retry did not return the exact committed receipt without a new grant")
	}
	parsed, err := remoteprotocol.ParseCandidate(candidate, service.offer.active, &origin)
	if err != nil {
		t.Fatal(err)
	}
	proof, err := parsed.ReceiptProof(code, exact.Receipt)
	if err != nil || proof != exact.Proof {
		t.Fatal("the receipt is not authenticated under the original pairing code")
	}
	exact.Receipt[0] ^= 1
	if got := service.Submit(t.Context(), candidate, &origin, false); !bytes.Equal(got.Receipt, first.Receipt) {
		t.Fatal("mutating a response changed the frozen receipt")
	}
	*now = now.Add(manualLifetime)
	if got := service.Submit(t.Context(), candidate, &origin, false); got.Outcome != Refused {
		t.Fatal("confirmed retry survived the offer deadline")
	}
}

func TestRemotePairingWrongCodeAndCommitFailureLeaveNoGrant(t *testing.T) {
	service, store, _ := pairingFixture()
	owner, err := service.Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin := service.origin
	target := "/remote/"
	if _, err := service.Open(&target); !errors.Is(err, ErrManualOpen) {
		t.Fatalf("automatic opening during manual pairing = %v", err)
	}
	wrong, _ := pairRequest(t, service, owner, 11, true, false)
	foreign := "http://127.0.0.1:1"
	if got := service.Submit(t.Context(), wrong, &foreign, false); got.Outcome != Refused || service.offer.failures != 0 {
		t.Fatal("a wrong Origin consumed the code budget")
	}
	for range maxFailures {
		if got := service.Submit(t.Context(), wrong, &origin, false); got.Outcome != Refused {
			t.Fatalf("wrong code = %v", got.Outcome)
		}
	}
	if ended := <-owner.Events; ended.End != "too-many-failures" || service.Descriptor(origin) != nil || len(store.grants) != 0 {
		t.Fatal("the failure limit did not end the offer without a grant")
	}
	owner, err = service.Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	valid, _ := pairRequest(t, service, owner, 12, false, false)
	if got := service.Submit(t.Context(), valid, &origin, false); got.Outcome != Pending {
		t.Fatalf("valid pending candidate = %v", got.Outcome)
	}
	<-owner.Events
	store.err = errors.New("Remote state is unavailable.")
	service.Confirm(t.Context(), owner.ID, remoteprotocol.OwnerPolicy{})
	if event := <-owner.Events; event.End != "failed" || len(store.grants) != 0 {
		t.Fatalf("storage refusal = %+v", event)
	}
	if got := service.Submit(t.Context(), valid, &origin, false); got.Outcome != Refused || got.Receipt != nil {
		t.Fatal("a transaction failure authorized receipt recovery")
	}
}

func TestRemoteAutomaticPairingUsesReadOnlyPolicyAndRequiresAGrantToCancel(t *testing.T) {
	service, store, _ := pairingFixture()
	var notice bytes.Buffer
	service.WithAutoPairNotice(&notice)
	target, origin := "/remote/", service.origin
	offered, err := service.Open(&target)
	if err != nil {
		t.Fatal(err)
	}
	cancel, _ := pairRequest(t, service, offered, 13, false, true)
	if got := service.Submit(t.Context(), cancel, &origin, true); got.Outcome != Refused || service.Descriptor(origin) == nil {
		t.Fatal("an unpaired device cancelled the automatic offer")
	}
	valid, _ := pairRequest(t, service, offered, 13, false, false)
	if got := service.Submit(t.Context(), valid, &origin, false); got.Outcome != Receipt || len(store.grants) != 1 ||
		len(store.grants[0].Scopes) != 4 || store.grants[0].ExpiresAtMs != nil || store.grants[0].Mode != "direct" {
		t.Fatal("automatic enrollment did not use the native read-only grant")
	}
	if got := service.Submit(t.Context(), valid, &origin, false); got.Outcome != Refused {
		t.Fatal("automatic enrollment reused a consumed offer")
	}
	offered, err = service.Open(&target)
	if err != nil {
		t.Fatal(err)
	}
	cancel, _ = pairRequest(t, service, offered, 13, false, true)
	if got := service.Submit(t.Context(), cancel, &origin, true); got.Outcome != Cancelled || len(store.grants) != 1 {
		t.Fatal("the paired browser could not cancel its automatic offer")
	}
	grant := store.grants[0]
	want := fmt.Sprintf("Remote auto-paired device %s; issuedAtMs %d; origin %s\n", grant.ClientID, grant.IssuedAtMs, origin)
	if notice.String() != want {
		t.Fatal("expected exactly one public diagnostic for the committed automatic pairing")
	}
}

func pairingFixture() (*Service, *pairStore, *time.Time) {
	store := &pairStore{}
	now := time.Unix(1790770000, 0)
	service := New("00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003",
		[32]byte{}, "http://127.0.0.1:54321", store)
	service.now, service.wait = func() time.Time { return now }, 0
	return service, store, &now
}

func pairRequest(t *testing.T, service *Service, owner OwnerOffer, seed byte, wrong, cancel bool) ([]byte, [16]byte) {
	t.Helper()
	private := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	enrollment := remoteprotocol.Enrollment{MachineID: service.machineID, WindowID: service.windowID, OfferID: owner.ID,
		ServerChallenge: owner.Challenge, ClientNonce: [16]byte{seed}, Kind: "browser", Origin: service.origin,
		Name: "Private fixture", PublicKey: [32]byte(private.Public().(ed25519.PublicKey))}
	transcript, err := enrollment.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	code := owner.Code
	if wrong {
		code[0] ^= 1
	}
	mac := remoteprotocol.EnrollmentMAC(code, transcript)
	frame := remoteprotocol.PossessionBytes
	if cancel {
		frame = remoteprotocol.CancellationBytes
	}
	message, err := frame(transcript, mac)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	packet, err := json.Marshal(map[string]string{"profile": "local-v1", "machineId": enrollment.MachineID,
		"windowId": enrollment.WindowID, "offerId": enrollment.OfferID, "serverChallenge": hex.EncodeToString(enrollment.ServerChallenge[:]),
		"clientNonce": hex.EncodeToString(enrollment.ClientNonce[:]), "kind": enrollment.Kind, "origin": enrollment.Origin, "name": enrollment.Name,
		"publicKey": encode(enrollment.PublicKey[:]), "mac": encode(mac[:]), "signature": encode(ed25519.Sign(private, message))})
	if err != nil {
		t.Fatal(err)
	}
	return packet, code
}
