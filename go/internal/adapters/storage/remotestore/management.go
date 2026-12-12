package remotestore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func readOnly() error {
	return remoteprotocol.NewError("REMOTE_MANAGEMENT_READ_ONLY", "Read-only in this browser. Use the local CLI.")
}

func unavailableReceipt() error {
	return remoteprotocol.NewError("REMOTE_MANAGEMENT_UNAVAILABLE", "Original management outcome is unavailable.")
}

func intentConflict() error {
	return remoteprotocol.NewError("REMOTE_INTENT_CONFLICT", "Original management intent conflicts.")
}

func UnknownManagement(id string) map[string]any {
	return map[string]any{"operationId": id, "state": "unknown", "reason": "effect_outcome_unconfirmed"}
}

func refusedManagement(id, code string) map[string]any {
	return map[string]any{"operationId": id, "state": "refused", "reason": code}
}

func settingsView(s Settings) map[string]any {
	var capValue, warning any
	if s.Malformed {
		warning = SettingsUnreadable
		s = Settings{}
	}
	if s.sessionsPerDevice != nil {
		capValue = strconv.FormatUint(*s.sessionsPerDevice, 10)
	}
	return map[string]any{"open": s.Open(), "source": s.Source(), "sessionsPerDevice": capValue, "sessionsPerDeviceSource": s.SessionsSource(), "warning": warning}
}

func (in ManagementInput) authorize(ctx context.Context, tx *sql.Tx, g remoteprotocol.Grant, now uint64) error {
	a, err := access(ctx, tx, &g, now)
	if err != nil {
		return err
	}
	if strings.HasPrefix(in.Operation, "remote.members.") || in.Operation == "remote.name.set" {
		if a.remote != in.RemoteID || !a.admin() && (in.Operation != "remote.members.rename" || in.MemberID != a.member) {
			return denied()
		}
	} else if !a.admin() {
		return readOnly()
	}
	return nil
}

func managementReceipt(ctx context.Context, tx *sql.Tx, client, id string, now uint64) (map[string]any, error) {
	var stored string
	err := tx.QueryRow("SELECT outcome FROM management_receipts WHERE id=? AND client_id=? AND deadline_ms>?", id, client, now).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, unavailableReceipt()
	}
	if err != nil {
		return nil, err
	}
	actor, err := currentMember(ctx, tx, client)
	if err != nil {
		return nil, unavailableReceipt()
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(stored), &value); err != nil || value == nil {
		return nil, unavailableReceipt()
	}
	if member, bound := value["actorMemberId"]; bound {
		out, ok := value["outcome"].(map[string]any)
		if len(value) != 2 || member != actor || !ok {
			return nil, unavailableReceipt()
		}
		return out, nil
	}
	// Legacy records predate explicit binding. Never rewrite or transfer them.
	if actor != client {
		return nil, unavailableReceipt()
	}
	return value, nil
}

func encodeReceipt(actor string, outcome map[string]any) (string, error) {
	data, err := json.Marshal(map[string]any{"actorMemberId": actor, "outcome": outcome}, json.Deterministic(true))
	return string(data), err
}

func (in ManagementInput) audit(ctx context.Context, tx *sql.Tx, g remoteprotocol.Grant, now uint64, decision, reason string) error {
	return appendAudit(ctx, tx, auditEvent{time: now, client: g.ClientID, request: in.ID, operation: in.Operation, operationID: in.ID, digest: in.Digest[:], revision: g.Revision, decision: decision, code: reason})
}

// BeginManagement returns either a read-only original or a single effect for
// the caller to run under a fresh live-session fence.
func (s *Store) BeginManagement(ctx context.Context, g remoteprotocol.Grant, in ManagementInput) (map[string]any, func(*Store) (Change, error), error) {
	prior, err := s.adoptManagement(ctx, g, in)
	if err != nil || prior != nil {
		return prior, nil, err
	}
	var once sync.Once
	return nil, func(store *Store) (Change, error) {
		var change Change
		err := intentConflict()
		once.Do(func() {
			if store == s {
				change, err = s.effectManagement(ctx, g, in)
			}
		})
		return change, err
	}, nil
}

func (s *Store) adoptManagement(ctx context.Context, g remoteprotocol.Grant, in ManagementInput) (map[string]any, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (map[string]any, error) {
		if err := in.authorize(ctx, tx, g, now); err != nil {
			return nil, err
		}
		var used bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM operations WHERE id=?)", in.ID).Scan(&used); err != nil {
			return nil, err
		}
		if used {
			return nil, intentConflict()
		}
		var owner, op string
		var digest []byte
		err := tx.QueryRow("SELECT client_id,operation,digest FROM management_receipts WHERE id=?", in.ID).Scan(&owner, &op, &digest)
		if err == nil {
			if owner != g.ClientID || op != in.Operation || !bytes.Equal(digest, in.Digest[:]) {
				return nil, intentConflict()
			}
			return managementReceipt(ctx, tx, g.ClientID, in.ID, now)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err := managementRoom(tx, g.ClientID); err != nil {
			return nil, err
		}
		if now > maxSafeInt-recoveryHorizon {
			return nil, invalidManagement()
		}
		actor, err := currentMember(ctx, tx, g.ClientID)
		if err != nil {
			return nil, err
		}
		encoded, err := encodeReceipt(actor, UnknownManagement(in.ID))
		if err != nil {
			return nil, err
		}
		if err := one(tx, "INSERT INTO management_receipts VALUES(?,?,?,?,?,?,?,?)", in.ID, g.ClientID, in.Operation, in.Digest[:], g.Revision, now, now+recoveryHorizon, encoded); err != nil {
			return nil, err
		}
		return nil, in.audit(ctx, tx, g, now, "adopted", "")
	})
}

func (s *Store) effectManagement(ctx context.Context, g remoteprotocol.Grant, in ManagementInput) (Change, error) {
	return s.effectObserved(ctx, g, in, nil)
}

func (s *Store) effectObserved(ctx context.Context, g remoteprotocol.Grant, in ManagementInput, observe func(string)) (Change, error) {
	change, err := writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (Change, error) {
		if err := in.authorize(ctx, tx, g, now); err != nil {
			return Change{}, err
		}
		original, err := managementReceipt(ctx, tx, g.ClientID, in.ID, now)
		if err != nil {
			return Change{}, err
		}
		if original["state"] != "unknown" {
			return Change{}, intentConflict()
		}
		actor, err := currentMember(ctx, tx, g.ClientID)
		if err != nil {
			return Change{}, err
		}
		c, err := applyManagement(ctx, tx, g, in, now, filepath.Dir(s.directory), observe)
		if err != nil {
			return Change{}, err
		}
		encoded, err := encodeReceipt(actor, c.Result)
		if err != nil {
			return Change{}, err
		}
		if err := one(tx, "UPDATE management_receipts SET outcome=? WHERE id=?", encoded, in.ID); err != nil {
			return Change{}, err
		}
		decision := c.Result["state"].(string)
		if decision == "unknown" {
			decision = "uncertain"
		}
		code, _ := c.Result["reason"].(string)
		if err := in.audit(ctx, tx, g, now, decision, code); err != nil {
			return Change{}, err
		}
		if observe != nil {
			observe("beforeCommit")
		}
		return c, nil
	})
	if err == nil && observe != nil {
		observe("committed")
	}
	return change, err
}

func applyManagement(ctx context.Context, tx *sql.Tx, g remoteprotocol.Grant, in ManagementInput, now uint64, root string, observe func(string)) (Change, error) {
	var c Change
	var err error
	refuse := func(code string) (Change, error) { return Change{Result: refusedManagement(in.ID, code)}, nil }
	switch in.Operation {
	case "remote.settings.set", "remote.name.set":
		touched := false
		loaded, err := writeSettingObserved(root, in.Setting, in.Value, func(stage string) {
			touched = true
			if observe != nil {
				observe(stage)
			}
		})
		if err != nil {
			if !touched {
				return refuse("REMOTE_SETTINGS_UNAVAILABLE")
			}
			return Change{Result: UnknownManagement(in.ID)}, nil
		}
		c.Result = map[string]any{"settings": settingsView(loaded)}
		if in.Operation == "remote.name.set" {
			name, _ := loaded.RemoteName()
			c.Result = map[string]any{"remote": map[string]any{"remoteId": in.RemoteID, "displayName": name}}
			c.Changed = true
		}
	case "remote.members.rename", "remote.members.sending", "remote.members.revoke":
		m, check := checkedPerson(ctx, tx, in.MemberTarget)
		if check != nil {
			var coded *remoteprotocol.Error
			if errors.As(check, &coded) && coded.Code == "REMOTE_MEMBER_CONFLICT" {
				return refuse(coded.Code)
			}
			return c, check
		}
		if m.RevokedAtMs != nil {
			return refuse("REMOTE_MEMBER_CONFLICT")
		}
		c, err = personEffect(ctx, tx, m, strings.TrimPrefix(in.Operation, "remote.members."), in.Name, in.Enabled, now)
		// A writer failure after validation must roll back, even if its error code
		// looks like a refusal. The adopted unknown remains the only original.
		if err != nil {
			return Change{}, err
		}
		c.Changed = true
	case "remote.devices.remove-others":
		ids, fingerprint, err := removalTargets(tx, g.ClientID)
		if err != nil {
			var coded *remoteprotocol.Error
			if errors.As(err, &coded) && coded.Code == "REMOTE_DEVICE_REMOVAL_LIMIT" {
				return refuse(coded.Code)
			}
			return c, err
		}
		if fingerprint != in.Fingerprint {
			return refuse("REMOTE_DEVICE_LIST_CHANGED")
		}
		for _, id := range ids {
			if err := revokeIn(ctx, tx, id, now); err != nil {
				return Change{}, err
			}
		}
		c = Change{Clients: ids, Changed: true, Result: map[string]any{"removed": len(ids)}}
	case "remote.devices.rename", "remote.devices.revoke", "remote.devices.talk":
		var target remoteprotocol.Grant
		target, c, err = deviceEffect(ctx, tx, now, in)
		if err != nil {
			var coded *remoteprotocol.Error
			if errors.As(err, &coded) && (coded.Code == "REMOTE_DEVICE_NOT_FOUND" || coded.Code == "REMOTE_DEVICE_REVOKED") {
				return refuse(coded.Code)
			}
			return Change{}, err
		}
		c.Result = map[string]any{"device": deviceSummary(target)}
	default:
		return c, invalidManagement()
	}
	c.Result = map[string]any{"operationId": in.ID, "state": "committed", "sessionEnded": slices.Contains(c.Clients, g.ClientID), "result": c.Result}
	return c, nil
}
