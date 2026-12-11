package storage

import (
	"context"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type IdentityHook struct {
	Consumer   string
	IdentityID core.IdentityID
	Reference  string
}

type IdentityHookState string

const (
	identityHookRegistered  IdentityHookState = "registered"
	identityHookPending     IdentityHookState = "pending"
	identityHookDelivered   IdentityHookState = "delivered"
	maxPendingIdentityHooks                   = 100
)

var (
	ErrIdentityHookIdentityMissing = errors.New("the hook identity was not found")
	ErrIdentityHookMissing         = errors.New("this consumer has no such identity hook")
	ErrIdentityHookNotPending      = errors.New("the hook identity has not retired")
	errIdentityHookInvalid         = errors.New("invalid identity hook input or state")
)

func ValidIdentityHookConsumer(value string) bool {
	if len(value) == 0 || len(value) > 64 || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for _, c := range []byte(value) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (h IdentityHook) Valid() bool {
	id := string(h.IdentityID)
	if !ValidIdentityHookConsumer(h.Consumer) || !core.ValidUUID(id) || id[14] != '4' ||
		strings.IndexByte("89ab", id[19]) < 0 ||
		len(h.Reference) == 0 || len(h.Reference) > 256 {
		return false
	}
	for _, c := range []byte(h.Reference) {
		if c < '!' || c > '~' {
			return false
		}
	}
	return true
}

type PendingIdentityHook struct {
	IdentityID   core.IdentityID `json:"identityId"`
	Reference    string          `json:"reference"`
	AttemptCount uint64          `json:"attemptCount"`
}

type IdentityHookPage struct {
	Hooks   []PendingIdentityHook `json:"hooks"`
	Pending uint64                `json:"pending"`
}

// RegisterIdentityHook shares the retirement writer. If retirement won first,
// the new subscription starts pending. Replays keep state and attempts.
func (s *Storage) RegisterIdentityHook(ctx context.Context, hook IdentityHook) (IdentityHookState, error) {
	if !hook.Valid() {
		return "", errIdentityHookInvalid
	}
	var state IdentityHookState
	err := s.transact(ctx, false, func(r records) error {
		var retired bool
		err := r.one("SELECT retired_at_ms IS NOT NULL FROM identities WHERE id=?", hook.IdentityID).Scan(&retired)
		if isNoRows(err) {
			return ErrIdentityHookIdentityMissing
		}
		if err != nil {
			return err
		}
		initial := identityHookRegistered
		if retired {
			initial = identityHookPending
		}
		_, err = r.exec(`INSERT INTO identity_hooks (consumer,identity_id,reference,state)
			VALUES (?,?,?,?) ON CONFLICT (consumer,identity_id,reference) DO NOTHING`,
			hook.Consumer, hook.IdentityID, hook.Reference, initial)
		if err != nil {
			return err
		}
		state, err = readIdentityHookState(r, hook)
		return err
	})
	return state, err
}

// ReadPendingIdentityHooks counts and pages only this consumer in one read snapshot.
func (s *Storage) ReadPendingIdentityHooks(ctx context.Context, consumer string, limit uint32) (IdentityHookPage, error) {
	if !ValidIdentityHookConsumer(consumer) || limit == 0 || limit > maxPendingIdentityHooks {
		return IdentityHookPage{}, errIdentityHookInvalid
	}
	var page IdentityHookPage
	err := s.transact(ctx, true, func(r records) error {
		var err error
		page.Hooks, err = scanRows(r, `SELECT identity_id,reference,attempt_count FROM identity_hooks
			WHERE consumer=? AND state='pending' ORDER BY attempt_count,identity_id,reference LIMIT ?`,
			func(row scanner) (PendingIdentityHook, error) {
				var item PendingIdentityHook
				err := row.Scan(&item.IdentityID, &item.Reference, &item.AttemptCount)
				if err == nil && !(IdentityHook{Consumer: consumer, IdentityID: item.IdentityID, Reference: item.Reference}).Valid() {
					err = errIdentityHookInvalid
				}
				return item, err
			}, consumer, limit)
		if err != nil {
			return err
		}
		return r.one("SELECT COUNT(*) FROM identity_hooks WHERE consumer=? AND state='pending'", consumer).Scan(&page.Pending)
	})
	return page, err
}

func (s *Storage) RecordIdentityHookAttempt(ctx context.Context, hook IdentityHook) (bool, error) {
	return s.updatePendingIdentityHook(ctx, hook, `UPDATE identity_hooks SET attempt_count=attempt_count+1
		WHERE consumer=? AND identity_id=? AND reference=? AND state='pending'`)
}

func (s *Storage) AcknowledgeIdentityHook(ctx context.Context, hook IdentityHook) (bool, error) {
	return s.updatePendingIdentityHook(ctx, hook, `UPDATE identity_hooks SET state='delivered'
		WHERE consumer=? AND identity_id=? AND reference=? AND state='pending'`)
}

func (s *Storage) updatePendingIdentityHook(ctx context.Context, hook IdentityHook, query string) (bool, error) {
	if !hook.Valid() {
		return false, errIdentityHookInvalid
	}
	var applied bool
	err := s.transact(ctx, false, func(r records) error {
		state, err := readIdentityHookState(r, hook)
		if err != nil {
			return err
		}
		switch state {
		case identityHookRegistered:
			return ErrIdentityHookNotPending
		case identityHookDelivered:
			return nil
		default:
			applied, err = affectedOne(r.exec(query, hook.Consumer, hook.IdentityID, hook.Reference))
			return requiredMutation(applied, err, "pending identity hook changed")
		}
	})
	return applied, err
}

func readIdentityHookState(r records, hook IdentityHook) (IdentityHookState, error) {
	var state IdentityHookState
	err := r.one("SELECT state FROM identity_hooks WHERE consumer=? AND identity_id=? AND reference=?",
		hook.Consumer, hook.IdentityID, hook.Reference).Scan(&state)
	if isNoRows(err) {
		return "", ErrIdentityHookMissing
	}
	if err != nil {
		return "", err
	}
	switch state {
	case identityHookRegistered, identityHookPending, identityHookDelivered:
		return state, nil
	default:
		return "", errIdentityHookInvalid
	}
}
