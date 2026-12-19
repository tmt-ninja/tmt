package remoteprotocol

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/edsig"
)

const PairBodyBytes = 16 * 1024

// ActiveOffer identifies the server-side offer and its admitted loopback door.
type ActiveOffer struct {
	MachineID  string
	WindowID   string
	OfferID    string
	Challenge  [16]byte
	DoorOrigin string
}

// Candidate retains the canonical enrollment and submitted proofs. Decoding a
// candidate does not prove code knowledge or possession of the device key.
type Candidate struct {
	enrollment Enrollment
	transcript []byte
	mac        [sha256.Size]byte
	signature  [64]byte
}

func (candidate Candidate) Enrollment() Enrollment {
	return candidate.enrollment
}

// Equal compares the exact proofs and canonical transcript retained for retry.
func (candidate Candidate) Equal(other Candidate) bool {
	return candidate.mac == other.mac && candidate.signature == other.signature && bytes.Equal(candidate.transcript, other.transcript)
}

// ParseCandidate admits an exact schema and binds the candidate to the active
// offer and request Origin before any proof or failure counter is processed.
func ParseCandidate(body []byte, offer ActiveOffer, requestOrigin *string) (Candidate, error) {
	var wire struct {
		Profile         string `json:"profile"`
		MachineID       string `json:"machineId"`
		WindowID        string `json:"windowId"`
		OfferID         string `json:"offerId"`
		ServerChallenge string `json:"serverChallenge"`
		ClientNonce     string `json:"clientNonce"`
		Kind            string `json:"kind"`
		Origin          string `json:"origin"`
		Name            string `json:"name"`
		PublicKey       string `json:"publicKey"`
		MAC             string `json:"mac"`
		Signature       string `json:"signature"`
	}
	if len(body) > PairBodyBytes || json.Unmarshal(body, &wire, json.RejectUnknownMembers(true)) != nil ||
		wire.Profile != profile || wire.MachineID != offer.MachineID || wire.WindowID != offer.WindowID ||
		wire.OfferID != offer.OfferID || wire.ServerChallenge != hex.EncodeToString(offer.Challenge[:]) ||
		!matchesPairOrigin(wire.Kind, wire.Origin, offer.DoorOrigin, requestOrigin) {
		return Candidate{}, errInvalidBytes
	}
	nonce, err := hex.DecodeString(wire.ClientNonce)
	if err != nil || len(nonce) != 16 || hex.EncodeToString(nonce) != wire.ClientNonce {
		return Candidate{}, errInvalidBytes
	}
	publicKey, keyErr := DecodeBinary(wire.PublicKey, 32)
	mac, macErr := DecodeBinary(wire.MAC, sha256.Size)
	signature, signatureErr := DecodeBinary(wire.Signature, 64)
	if keyErr != nil || macErr != nil || signatureErr != nil {
		return Candidate{}, errInvalidBytes
	}
	enrollment := Enrollment{
		MachineID: offer.MachineID, WindowID: offer.WindowID, OfferID: offer.OfferID,
		ServerChallenge: offer.Challenge, ClientNonce: [16]byte(nonce), Kind: wire.Kind,
		Origin: wire.Origin, Name: wire.Name, PublicKey: [32]byte(publicKey),
	}
	transcript, err := enrollment.CanonicalBytes()
	if err != nil {
		return Candidate{}, err
	}
	return Candidate{enrollment, transcript, [sha256.Size]byte(mac), [64]byte(signature)}, nil
}

func matchesPairOrigin(kind, proposed, door string, actual *string) bool {
	if NetworkOrigin(door) {
		return (kind == "browser" || kind == "cli") && proposed == door && actual != nil && *actual == door
	}
	switch kind {
	case "cli":
		return actual == nil
	case "browser":
		return actual != nil && proposed == door && *actual == proposed
	case "addon":
		return actual != nil && *actual == proposed
	default:
		return false
	}
}

// ProvesCode is separate from possession so only actual wrong code proofs count
// towards the native offer's failure budget.
func (candidate Candidate) ProvesCode(code [16]byte) bool {
	if len(candidate.transcript) == 0 {
		return false
	}
	want := EnrollmentMAC(code, candidate.transcript)
	return hmac.Equal(want[:], candidate.mac[:])
}

func (candidate Candidate) ProvesPossession() bool {
	message, err := PossessionBytes(candidate.transcript, candidate.mac)
	return err == nil && edsig.Verify(candidate.enrollment.PublicKey[:], message, candidate.signature[:])
}

func (candidate Candidate) ProvesCancellation() bool {
	message, err := CancellationBytes(candidate.transcript, candidate.mac)
	return err == nil && edsig.Verify(candidate.enrollment.PublicKey[:], message, candidate.signature[:])
}

// ReceiptProof binds a response to this candidate's enrollment and exact receipt.
func (candidate Candidate) ReceiptProof(code [16]byte, receipt []byte) ([sha256.Size]byte, error) {
	if len(candidate.transcript) == 0 {
		return [sha256.Size]byte{}, errInvalidBytes
	}
	key, err := ResponseKey(code, candidate.transcript)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return ServerProof(key, receipt)
}
