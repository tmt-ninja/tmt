package remotestore

import (
	"context"
	"database/sql"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func (s *Store) ResolveMember(ctx context.Context, reference string) (Member, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, _ uint64) (Member, error) {
		if reference == "" {
			return Member{}, invalidManagement()
		}
		machine, err := machineIn(ctx, tx)
		if err != nil {
			return Member{}, err
		}
		ids, err := idsIn(tx, `SELECT member_id FROM members WHERE remote_id=? AND (member_id=? OR display_name=?)
 ORDER BY member_id=? DESC,member_id LIMIT 2`, machine.ID, reference, reference, reference)
		if err != nil {
			return Member{}, err
		}
		if len(ids) == 0 {
			return Member{}, remoteprotocol.NewError("REMOTE_MEMBER_NOT_FOUND", "No matching member.")
		}
		if len(ids) > 1 && ids[0] != reference {
			return Member{}, remoteprotocol.NewError("REMOTE_MEMBER_AMBIGUOUS", "Use the exact member ID.")
		}
		return personIn(tx, machine.ID, ids[0])
	})
}

func (s *Store) ResolveMachine(ctx context.Context, id string) (MachineTarget, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, _ uint64) (MachineTarget, error) {
		return machineTarget(ctx, tx, id)
	})
}

// DesignatedMachine resolves the current designation and both revisions in
// one store snapshot. An absent designation has no target.
func (s *Store) DesignatedMachine(ctx context.Context) (*MachineTarget, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, _ uint64) (*MachineTarget, error) {
		id, err := designated(tx)
		if err != nil || id == "" {
			return nil, err
		}
		target, err := machineTarget(ctx, tx, id)
		return &target, err
	})
}
func machineTarget(ctx context.Context, tx *sql.Tx, id string) (MachineTarget, error) {
	g, ok, err := grantIn(ctx, tx, id)
	if err != nil {
		return MachineTarget{}, err
	}
	if !ok {
		return MachineTarget{}, remoteprotocol.NewError("REMOTE_MACHINE_NOT_FOUND", "No matching machine.")
	}
	m, err := memberOf(ctx, tx, id)
	return MachineTarget{m.Target(), id, g.Revision}, err
}

func designated(tx *sql.Tx) (string, error) {
	var client string
	err := tx.QueryRow(`SELECT d.client_id FROM settings_designation d JOIN machine m USING(singleton)
 JOIN grants g USING(client_id) WHERE d.machine_id=m.machine_id AND d.public_key=g.public_key`).Scan(&client)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return client, err
}

func designate(ctx context.Context, tx *sql.Tx, g remoteprotocol.Grant, origin string, now uint64) error {
	if remoteprotocol.NetworkOrigin(origin) {
		m, err := memberOf(ctx, tx, g.ClientID)
		if err != nil || m.Role != "owner" || m.RevokedAtMs != nil {
			return denied()
		}
	}
	if g.Kind != "browser" || g.Origin != origin || !g.LiveAt(now) {
		return invalidManagement()
	}
	if err := one(tx, `INSERT INTO settings_designation SELECT 1,machine_id,?,? FROM machine WHERE singleton=1
 ON CONFLICT(singleton) DO UPDATE SET machine_id=excluded.machine_id,client_id=excluded.client_id,public_key=excluded.public_key`, g.ClientID, g.PublicKey[:]); err != nil {
		return err
	}
	return syncMemberDesignation(ctx, tx)
}

func (s *Store) Designate(ctx context.Context, id, origin string) (remoteprotocol.Grant, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (remoteprotocol.Grant, error) {
		g, ok, err := grantIn(ctx, tx, id)
		if err != nil {
			return g, err
		}
		if !ok {
			return g, invalidManagement()
		}
		return g, designate(ctx, tx, g, origin, now)
	})
}

func (s *Store) TerminalMachine(ctx context.Context, target MachineTarget, action, name, origin string) (Change, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (Change, error) {
		var c Change
		owner, err := designated(tx)
		if err != nil {
			return c, err
		}
		if action == "undesignate" && target == (MachineTarget{}) {
			if owner != "" {
				return c, conflict()
			}
			c.Result = map[string]any{"designatedClientId": nil, "changed": false, "state": "committed"}
			return c, nil
		}
		g, ok, err := grantIn(ctx, tx, target.ClientID)
		if err != nil {
			return c, err
		}
		if !ok || g.Revision != target.GrantRevision {
			return c, conflict()
		}
		m, err := memberOf(ctx, tx, g.ClientID)
		if err != nil {
			return c, err
		}
		if target.MemberTarget != m.Target() {
			return c, conflict()
		}
		switch action {
		case "rename", "remove":
			if action == "rename" || !g.Disabled {
				op := "remote.devices.rename"
				if action == "remove" {
					op = "remote.devices.revoke"
				}
				g, c, err = deviceEffect(ctx, tx, now, ManagementInput{Operation: op, ClientID: g.ClientID, Name: name})
				if err != nil {
					return c, err
				}
			}
			c.Result = map[string]any{"machine": map[string]any{"clientId": g.ClientID, "name": g.Name, "revision": g.Revision, "revoked": g.Disabled}}
		case "designate":
			if origin == "" {
				return c, remoteprotocol.NewError("REMOTE_NOT_RUNNING", "No remembered door origin. Run tmt remote serve first.")
			}
			if err := designate(ctx, tx, g, origin, now); err != nil {
				return c, err
			}
			c.Changed = owner != g.ClientID
			c.Result = map[string]any{"designatedClientId": g.ClientID}
		case "undesignate":
			if owner != g.ClientID {
				return c, conflict()
			}
			if _, err := tx.Exec("DELETE FROM settings_designation"); err != nil {
				return c, err
			}
			if err := syncMemberDesignation(ctx, tx); err != nil {
				return c, err
			}
			c.Changed = true
			c.Result = map[string]any{"designatedClientId": nil}
		default:
			return c, invalidManagement()
		}
		c.Result["changed"] = c.Changed
		c.Result["state"] = "committed"
		return c, nil
	})
}

func checkedPerson(ctx context.Context, tx *sql.Tx, target MemberTarget) (Member, error) {
	machine, err := machineIn(ctx, tx)
	if err != nil {
		return Member{}, err
	}
	if target.RemoteID != machine.ID {
		return Member{}, denied()
	}
	m, err := personIn(tx, target.RemoteID, target.MemberID)
	if err != nil {
		return m, err
	}
	if m.Revision != target.MemberRevision {
		return m, conflict()
	}
	return m, nil
}

func personEffect(ctx context.Context, tx *sql.Tx, m Member, action, name string, enabled bool, now uint64) (Change, error) {
	var c Change
	if m.RevokedAtMs != nil {
		return c, conflict()
	}
	switch action {
	case "rename":
		if !remoteprotocol.ValidDeviceName(name) {
			return c, invalidManagement()
		}
		if name != m.DisplayName {
			if err := one(tx, "UPDATE members SET display_name=? WHERE remote_id=? AND member_id=?", name, m.RemoteID, m.MemberID); err != nil {
				return c, err
			}
			if err := m.bump(tx); err != nil {
				return c, err
			}
		}
	case "sending":
		ids, err := sending(ctx, tx, m, enabled, now)
		if err != nil {
			return c, err
		}
		c.Clients = ids
	case "revoke":
		ids, err := m.clients(tx)
		if err != nil {
			return c, err
		}
		for _, id := range ids {
			if err := revokeIn(ctx, tx, id, now); err != nil {
				return c, err
			}
			if err := fence(tx, id, now); err != nil {
				return c, err
			}
		}
		c.Clients = ids
		children, err := idsIn(tx, "SELECT n.member_id FROM network_members n JOIN members m USING(member_id,remote_id) WHERE n.owner_member_id=? AND m.revoked_at_ms IS NULL", m.MemberID)
		if err != nil {
			return c, err
		}
		for _, child := range children {
			agent, err := personIn(tx, m.RemoteID, child)
			if err != nil {
				return c, err
			}
			change, err := personEffect(ctx, tx, agent, "revoke", "", false, now)
			if err != nil {
				return c, err
			}
			c.Clients = append(c.Clients, change.Clients...)
		}
		if err := one(tx, "UPDATE members SET revoked_at_ms=?,sending_enabled=0 WHERE remote_id=? AND member_id=?", now, m.RemoteID, m.MemberID); err != nil {
			return c, err
		}
		if err := m.bump(tx); err != nil {
			return c, err
		}
		if err := syncMemberDesignation(ctx, tx); err != nil {
			return c, err
		}
	default:
		return c, invalidManagement()
	}
	after, err := personIn(tx, m.RemoteID, m.MemberID)
	c.Changed = after.Revision != m.Revision || len(c.Clients) > 0
	c.Result = map[string]any{"member": after.person()}
	return c, err
}

func (s *Store) TerminalMember(ctx context.Context, target MemberTarget, action, name string, enabled bool) (Change, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (Change, error) {
		m, err := checkedPerson(ctx, tx, target)
		if err != nil {
			return Change{}, err
		}
		revoked := m.RevokedAtMs != nil
		// Repeating the current terminal policy must preserve narrower machine grants.
		same := revoked && action == "revoke" || !revoked && (action == "rename" && name == m.DisplayName || action == "sending" && enabled == m.SendingEnabled)
		c := Change{Result: map[string]any{"member": m.person()}}
		if !same {
			c, err = personEffect(ctx, tx, m, action, name, enabled, now)
			if err != nil {
				return c, err
			}
		}
		c.Result["alreadyRevoked"] = revoked
		c.Result["state"] = "committed"
		c.Result["changed"] = c.Changed
		return c, nil
	})
}
