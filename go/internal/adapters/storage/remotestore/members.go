package remotestore

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Member is the durable person. Association receipts retain native snake_case.
type Member struct {
	RemoteID       string  `json:"remote_id"`
	MemberID       string  `json:"member_id"`
	Role           string  `json:"role"`
	DisplayName    string  `json:"display_name"`
	SendingEnabled bool    `json:"sending_enabled"`
	Revision       uint64  `json:"revision"`
	CreatedAtMs    uint64  `json:"created_at_ms"`
	RevokedAtMs    *uint64 `json:"revoked_at_ms"`
}

func (m Member) person() map[string]any {
	return map[string]any{"remoteId": m.RemoteID, "memberId": m.MemberID, "role": m.Role, "displayName": m.DisplayName, "sendingEnabled": m.SendingEnabled, "revision": m.Revision, "createdAtMs": m.CreatedAtMs, "revokedAtMs": m.RevokedAtMs}
}

type MemberTarget struct {
	RemoteID       string
	MemberID       string
	MemberRevision uint64
}

func (m Member) Target() MemberTarget { return MemberTarget{m.RemoteID, m.MemberID, m.Revision} }

type MachineTarget struct {
	MemberTarget
	ClientID      string
	GrantRevision uint64
}

type Change struct {
	Clients []string
	Changed bool
	Result  map[string]any
}

func conflict() error {
	return remoteprotocol.NewError("REMOTE_MEMBER_CONFLICT", errMemberTime.Error())
}

func denied() error {
	return remoteprotocol.NewError("REMOTE_MEMBER_OWNER_REQUIRED", "Current administrator or permitted self-service required.")
}

func invalidManagement() error {
	return remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid Remote management input.")
}

const personColumns = "remote_id,member_id,role,display_name,sending_enabled,revision,created_at_ms,revoked_at_ms"

func (m *Member) fields() []any {
	return []any{&m.RemoteID, &m.MemberID, &m.Role, &m.DisplayName, &m.SendingEnabled, &m.Revision, &m.CreatedAtMs, &m.RevokedAtMs}
}

func personIn(tx *sql.Tx, remote, id string) (Member, error) {
	var m Member
	err := tx.QueryRow("SELECT "+personColumns+" FROM members WHERE remote_id=? AND member_id=?", remote, id).Scan(m.fields()...)
	if errors.Is(err, sql.ErrNoRows) {
		return m, conflict()
	}
	return m, err
}

func memberOf(ctx context.Context, tx *sql.Tx, client string) (Member, error) {
	id, err := currentMember(ctx, tx, client)
	if err != nil {
		return Member{}, err
	}
	machine, err := machineIn(ctx, tx)
	if err != nil {
		return Member{}, err
	}
	return personIn(tx, machine.ID, id)
}

func idsIn(tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (m Member) clients(tx *sql.Tx) ([]string, error) {
	return idsIn(tx, "SELECT client_id FROM member_machines WHERE remote_id=? AND member_id=? ORDER BY client_id", m.RemoteID, m.MemberID)
}

func one(tx *sql.Tx, query string, args ...any) error {
	result, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return conflict()
	}
	return nil
}

func (m Member) bump(tx *sql.Tx) error {
	return one(tx, "UPDATE members SET revision=revision+1 WHERE remote_id=? AND member_id=? AND revision<?", m.RemoteID, m.MemberID, maxSafeInt)
}

func fence(tx *sql.Tx, id string, now uint64) error {
	_, err := tx.Exec("UPDATE sessions SET ended_reason='REMOTE_GRANT_CHANGED',ended_at_ms=? WHERE client_id=? AND ended_reason IS NULL", now, id)
	return err
}

// Time is sampled after writer admission, including after contention.
func writerTime() (uint64, error) {
	n := uint64(time.Now().UnixMilli())
	if n > maxSafeInt {
		return 0, invalidManagement()
	}
	return n, nil
}

func writeLocal[T any](ctx context.Context, s *Store, action func(*sql.Tx, uint64) (T, error)) (T, error) {
	var zero T
	tx, cancel, err := s.immediate(ctx)
	if err != nil {
		return zero, err
	}
	defer cancel()
	defer tx.Rollback()
	now, err := writerTime()
	if err != nil {
		return zero, err
	}
	value, err := action(tx, now)
	if err != nil {
		return zero, err
	}
	if err := commit(tx); err != nil {
		return zero, err
	}
	return value, nil
}

func setScope(tx *sql.Tx, g remoteprotocol.Grant, enabled bool) (bool, error) {
	if enabled && remoteprotocol.NetworkOrigin(g.Origin) {
		return false, denied()
	}
	if slices.Contains(g.Scopes, "talk") == enabled {
		return false, nil
	}
	scopes := slices.DeleteFunc(g.Scopes, func(s string) bool { return s == "talk" })
	if enabled {
		scopes = append(scopes, "talk")
		slices.Sort(scopes)
	}
	// Keep the last safe revision for revocation.
	return true, one(tx, "UPDATE grants SET scopes=?,revision=revision+1 WHERE client_id=? AND revision<?", strings.Join(scopes, " "), g.ClientID, maxSafeInt-1)
}

func sending(ctx context.Context, tx *sql.Tx, m Member, enabled bool, now uint64) ([]string, error) {
	ids, err := m.clients(tx)
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, id := range ids {
		g, ok, err := grantIn(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, conflict()
		}
		if g.Disabled {
			continue
		}
		updated, err := setScope(tx, g, enabled)
		if err != nil {
			return nil, err
		}
		if updated {
			if err := fence(tx, id, now); err != nil {
				return nil, err
			}
			changed = append(changed, id)
		}
	}
	if m.SendingEnabled != enabled {
		if err := one(tx, "UPDATE members SET sending_enabled=? WHERE remote_id=? AND member_id=?", enabled, m.RemoteID, m.MemberID); err != nil {
			return nil, err
		}
		if err := m.bump(tx); err != nil {
			return nil, err
		}
	}
	return changed, nil
}

func revokeIn(ctx context.Context, tx *sql.Tx, id string, now uint64) error {
	if _, err := tx.Exec("UPDATE grants SET disabled=1, revision=revision+1 WHERE client_id=? AND disabled=0 AND revision<?", id, maxSafeInt); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM settings_designation WHERE client_id=?", id); err != nil {
		return err
	}
	m, err := memberOf(ctx, tx, id)
	if err != nil {
		return err
	}
	var live bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM member_machines mm JOIN grants g USING(client_id)
 WHERE mm.remote_id=? AND mm.member_id=? AND g.disabled=0)`, m.RemoteID, m.MemberID).Scan(&live); err != nil {
		return err
	}
	network, err := networkMember(tx, m.MemberID)
	if err != nil {
		return err
	}
	if !live && m.RevokedAtMs == nil && !network {
		if err := one(tx, "UPDATE members SET revoked_at_ms=?,sending_enabled=0 WHERE remote_id=? AND member_id=?", now, m.RemoteID, m.MemberID); err != nil {
			return err
		}
		if err := m.bump(tx); err != nil {
			return err
		}
	}
	if err := syncMemberDesignation(ctx, tx); err != nil {
		return err
	}
	g, ok, err := grantIn(ctx, tx, id)
	if err != nil {
		return err
	}
	if !ok || !g.Disabled {
		return conflict()
	}
	return nil
}

func deviceEffect(ctx context.Context, tx *sql.Tx, now uint64, in ManagementInput) (remoteprotocol.Grant, Change, error) {
	g, ok, err := grantIn(ctx, tx, in.ClientID)
	var change Change
	if err != nil {
		return g, change, err
	}
	if !ok {
		return g, change, remoteprotocol.NewError("REMOTE_DEVICE_NOT_FOUND", "No device with this ID.")
	}
	if g.Disabled && in.Operation != "remote.devices.revoke" {
		return g, change, remoteprotocol.NewError("REMOTE_DEVICE_REVOKED", "Device revoked.")
	}
	switch in.Operation {
	case "remote.devices.rename":
		if !remoteprotocol.ValidDeviceName(in.Name) {
			return g, change, invalidManagement()
		}
		change.Changed = g.Name != in.Name
		if change.Changed {
			err = one(tx, "UPDATE grants SET name=? WHERE client_id=?", in.Name, g.ClientID)
		}
	case "remote.devices.revoke":
		err = revokeIn(ctx, tx, g.ClientID, now)
		change.Clients = []string{g.ClientID}
		change.Changed = true
	case "remote.devices.talk":
		var m Member
		m, err = memberOf(ctx, tx, g.ClientID)
		if err == nil && m.RevokedAtMs != nil {
			err = conflict()
		}
		if err == nil {
			change.Clients, err = sending(ctx, tx, m, in.Enabled, now)
		}
		change.Changed = len(change.Clients) > 0
	default:
		return g, change, invalidManagement()
	}
	if err != nil {
		return g, change, err
	}
	g, ok, err = grantIn(ctx, tx, g.ClientID)
	if err == nil && !ok {
		err = conflict()
	}
	return g, change, err
}

func (s *Store) Revoke(ctx context.Context, id string) (remoteprotocol.Grant, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (remoteprotocol.Grant, error) {
		g, _, err := deviceEffect(ctx, tx, now, ManagementInput{Operation: "remote.devices.revoke", ClientID: id})
		return g, err
	})
}

func (s *Store) SetTalk(ctx context.Context, id string, enabled bool) (remoteprotocol.Grant, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (remoteprotocol.Grant, error) {
		g, _, err := deviceEffect(ctx, tx, now, ManagementInput{Operation: "remote.devices.talk", ClientID: id, Enabled: enabled})
		return g, err
	})
}

// RevokeIn applies the same revocation to a caller-held IMMEDIATE writer.
// The caller owns commit and any subsequent session cleanup.
func RevokeIn(ctx context.Context, tx *sql.Tx, id string) error {
	now, err := writerTime()
	if err != nil {
		return err
	}
	return revokeIn(ctx, tx, id, now)
}

// Person is the immutable member projection shared with terminal resolution.
func (m Member) Person() map[string]any { return m.person() }

// BrowserRole is an optional shell label, never an authority decision.
func (s *Store) BrowserRole(ctx context.Context, client string) string {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ""
	}
	defer tx.Rollback()
	m, err := memberOf(ctx, tx, client)
	if err != nil || m.RevokedAtMs != nil {
		return ""
	}
	return m.Role
}
