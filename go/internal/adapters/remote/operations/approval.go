package operations

import (
	"context"
	"encoding/json/jsontext"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Approval is the local owner's confirmation of held sends. No remote
// approval route exists.
type Approval struct {
	sessions   *session.Sessions
	operations *Operations
}

// NewApproval confirms through operations under sessions' fences.
func NewApproval(sessions *session.Sessions, operations *Operations) *Approval {
	return &Approval{sessions: sessions, operations: operations}
}

// HeldPreview is what the owner is shown before confirming a held send.
type HeldPreview struct {
	Event       string `json:"event"`
	OperationID string `json:"operationId"`
	ClientID    string `json:"clientId"`
	DeviceName  string `json:"deviceName"`
	RecipientID string `json:"recipientId"`
	Message     string `json:"message"`
}

// Preview reads a held send and the grant that holds it.
func (a *Approval) Preview(ctx context.Context, id string) (remoteprotocol.Grant, HeldPreview, error) {
	if !remoteprotocol.CoreID(id) {
		return remoteprotocol.Grant{}, HeldPreview{}, invalid()
	}
	var grant remoteprotocol.Grant
	var preview HeldPreview
	err := a.sessions.WithStoreOnly(func(store *remotestore.Store) error {
		var err error
		if grant, err = store.OperationGrant(ctx, id); err != nil {
			return err
		}
		now, err := wallNow()
		if err != nil {
			return err
		}
		owned, err := store.OwnedRecord(ctx, grant, id, now)
		if err != nil {
			return err
		}
		if owned.Phase != "held" || owned.Frozen == nil {
			return invalid()
		}
		value, err := heldIntent(grant, id, owned.Frozen)
		if err != nil {
			return err
		}
		preview = HeldPreview{"held", id, grant.ClientID, grant.Name, value.RecipientIDs[0], value.Message}
		return nil
	})
	return grant, preview, err
}

// Confirm releases a held send. Confirmation may already have reached Core,
// so a publication failure is an uncertain observation; the frozen intent
// stays recoverable.
func (a *Approval) Confirm(ctx context.Context, id string, grant remoteprotocol.Grant) (jsontext.Value, error) {
	var payload jsontext.Value
	err := a.sessions.WithOperationStore(func(store *remotestore.Store) error {
		now, err := wallNow()
		if err != nil {
			return err
		}
		if err := store.ClaimHeld(ctx, grant, id, now, HeldRecipients); err != nil {
			return err
		}
		payload = a.operations.release(ctx, store, grant, id)
		return nil
	})
	if err != nil {
		return nil, err
	}
	metadata, _, err := a.sessions.OperationResponse(ctx, grant, id, payload, nil)
	if err == nil {
		err = a.sessions.WithStoreOnly(func(store *remotestore.Store) error {
			now, err := wallNow()
			if err != nil {
				return err
			}
			return store.Settle(ctx, grant, id, payload, metadata, now)
		})
	}
	if err != nil {
		return uncertain(id), nil
	}
	a.sessions.Changed()
	return payload, nil
}

// release runs a claimed send under the effect fence; any failure reads as
// uncertain.
func (o *Operations) release(ctx context.Context, store *remotestore.Store, grant remoteprotocol.Grant, id string) jsontext.Value {
	var resolveErr error
	payload, err := remotestore.Effect(ctx, store, grant, id, wallNow, HeldRecipients, func(frozen []byte) jsontext.Value {
		var value jsontext.Value
		value, resolveErr = o.resolve(frozen, true, grant)
		return value
	})
	if err != nil || resolveErr != nil {
		return uncertain(id)
	}
	return payload
}

// Cancel cancels a held send as the local owner.
func (a *Approval) Cancel(ctx context.Context, id string) (jsontext.Value, error) {
	var payload jsontext.Value
	err := a.sessions.WithStoreOnly(func(store *remotestore.Store) error {
		grant, err := store.OperationGrant(ctx, id)
		if err != nil {
			return err
		}
		now, err := wallNow()
		if err != nil {
			return err
		}
		payload, err = store.CancelHeld(ctx, grant, id, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	a.sessions.Changed()
	return payload, nil
}

// CancelPending cancels every held send.
func (a *Approval) CancelPending(ctx context.Context) error {
	err := a.sessions.WithStoreOnly(func(store *remotestore.Store) error {
		now, err := wallNow()
		if err != nil {
			return err
		}
		return store.CancelPendingHolds(ctx, nil, now)
	})
	if err != nil {
		return err
	}
	a.sessions.Changed()
	return nil
}
