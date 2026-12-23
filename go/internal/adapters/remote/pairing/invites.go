package pairing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Enroller is the door's only first-key admission point.
type Enroller interface {
	Submit(context.Context, []byte, *string, bool) Result
}

type Invites struct {
	Store                           *remotestore.Store
	Machine, Window, Origin, Prefix string
	Key                             [32]byte
	EndDevice                       func(context.Context, string)
	// Hub marks an entry with Colab behind it, for people that the owner invites.
	Hub     bool
	mu      sync.Mutex
	pending map[string]*confirmation
}

type confirmation struct {
	key   [32]byte
	ready chan struct{}
}

func (n *Invites) Issue(ctx context.Context, actor *remoteprotocol.Grant, in remotestore.InviteRequest) (map[string]any, error) {
	invite, err := n.Store.Invite(ctx, n.Origin, actor, in)
	if err != nil {
		return nil, err
	}
	return map[string]any{"inviteId": invite.ID, "memberId": invite.Member, "expiresAtMs": invite.Expires, "url": n.Origin + n.Prefix + "/join#" + strings.ReplaceAll(invite.Secret, "-", "")}, nil
}

func (n *Invites) Confirm(ctx context.Context, id, words string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	wait := n.pending[id]
	if wait != nil {
		expected, err := remoteprotocol.FingerprintWords(wait.key)
		if err == nil && words == strings.Join(expected[:], " ") {
			if err := n.Store.ConfirmInvite(ctx, id, wait.key); err != nil {
				return err
			}
			delete(n.pending, id)
			close(wait.ready)
			return nil
		}
	}
	return remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Nothing was confirmed: no waiting device of this invitation shows those four words. Compare them again. If they differ, do not confirm it. If the device stopped waiting, press Pair on it again.")
}

// Manage gives one confirmed device the right to manage the pages of a hub, or
// takes it back and ends that device's sessions.
func (n *Invites) Manage(ctx context.Context, client string, on bool) error {
	if !n.Hub {
		return remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Only a hub has pages that a device can manage.")
	}
	if err := n.Store.SetManager(ctx, client, on); err != nil || on {
		return err
	}
	n.EndDevice(ctx, client)
	return nil
}

func (n *Invites) confirmed(ctx context.Context, id string, key [32]byte) bool {
	n.mu.Lock()
	if n.pending == nil {
		n.pending = make(map[string]*confirmation)
	}
	if n.pending[id] != nil {
		n.mu.Unlock()
		return false
	}
	wait := &confirmation{key: key, ready: make(chan struct{})}
	n.pending[id] = wait
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		if n.pending[id] == wait {
			delete(n.pending, id)
		}
		n.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return false
	case <-time.After(submitWait):
		return false
	case <-wait.ready:
		return true
	}
}

// A descriptor is returned only on a POST carrying the one-time code.
// The challenge is fixed for this invite and serve window, including retries.
func (n *Invites) Submit(ctx context.Context, body []byte, origin *string, cancel bool) Result {
	var wire struct {
		Secret    string         `json:"secret"`
		Candidate jsontext.Value `json:"candidate"`
	}
	if cancel || origin == nil || *origin != n.Origin || len(body) > remoteprotocol.PairBodyBytes || json.Unmarshal(body, &wire, json.RejectUnknownMembers(true)) != nil {
		return Result{Outcome: Refused}
	}
	code, err := remoteprotocol.ParsePairingCode(wire.Secret)
	if err != nil {
		return Result{Outcome: Refused}
	}
	offer, err := n.Store.Offer(ctx, n.Origin, code)
	if err != nil {
		return Result{Outcome: Refused}
	}
	sum := sha256.Sum256([]byte(n.Window + offer.ID))
	active := remoteprotocol.ActiveOffer{MachineID: n.Machine, WindowID: n.Window, OfferID: offer.ID, DoorOrigin: n.Origin, Challenge: [16]byte(sum[:16])}
	if len(wire.Candidate) == 0 {
		b, err := json.Marshal(Descriptor{Profile: "local-v1", Binding: "network-https", MachineID: n.Machine, WindowID: n.Window, OfferID: offer.ID, Address: n.Origin + n.Prefix, ServerChallenge: hex.EncodeToString(sum[:16])})
		if err != nil {
			return Result{Outcome: Refused}
		}
		return Result{Outcome: DescriptorReady, Receipt: b}
	}
	candidate, err := remoteprotocol.ParseCandidate(wire.Candidate, active, origin)
	if err != nil || candidate.Enrollment().Kind != offer.Kind || !candidate.ProvesCode(code) || !candidate.ProvesPossession() {
		return Result{Outcome: Refused}
	}
	if offer.Confirm && !n.confirmed(ctx, offer.ID, candidate.Enrollment().PublicKey) {
		return Result{Outcome: Pending}
	}
	claim, err := n.Store.ClaimInvite(ctx, candidate.Enrollment(), code, n.Key)
	if err != nil {
		return Result{Outcome: Refused}
	}
	if claim.Replaced != "" {
		n.EndDevice(ctx, claim.Replaced)
	}
	receipt, err := remoteprotocol.ReceiptBytes(claim.Grant, n.Machine, n.Key)
	if err != nil {
		return Result{Outcome: Refused}
	}
	proof, err := candidate.ReceiptProof(code, receipt)
	if err != nil {
		return Result{Outcome: Refused}
	}
	return Result{Receipt, receipt, proof}
}

const DescriptorReady Outcome = "descriptor"
