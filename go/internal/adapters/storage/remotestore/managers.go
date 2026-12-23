package remotestore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// managingDevice is a live browser of an owner whose key the owner compared on
// this machine. Only such a device can hold the manage right.
const managingDevice = `SELECT g.public_key FROM grants g
 JOIN member_machines mm USING(client_id) JOIN members m USING(remote_id,member_id) JOIN network_members n USING(remote_id,member_id)
 JOIN network_binding b ON b.origin=g.origin
 JOIN invites i ON i.claimed_id=g.client_id AND i.confirm=1 AND i.approved_key=g.public_key
 WHERE g.client_id=? AND g.kind='browser' AND g.disabled=0 AND (g.expires_at_ms IS NULL OR g.expires_at_ms>?)
 AND m.role='owner' AND m.revoked_at_ms IS NULL AND n.kind='person'`

func managesIn(tx *sql.Tx, client, origin string, now uint64) (bool, error) {
	var yes bool
	err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM ("+managingDevice+" AND g.origin=?) d JOIN network_managers x ON x.client_id=? AND x.public_key=d.public_key)", client, now, origin, client).Scan(&yes)
	return yes, err
}

// personInvitedIn reports whether an invitation is for another person, not for
// a device or an agent of the member who made it.
func personInvitedIn(tx *sql.Tx, invite string) (bool, error) {
	var yes bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM invites i JOIN network_members n USING(member_id)
 WHERE i.invite_id=? AND n.kind='person' AND NOT EXISTS(SELECT 1 FROM member_machines mm WHERE mm.client_id=i.created_by AND mm.member_id=i.member_id))`, invite).Scan(&yes)
	return yes, err
}

// SetManager gives one device the manage right, or takes it back. It is the
// local owner's act; no request of the network reaches it.
func (s *Store) SetManager(ctx context.Context, client string, on bool) error {
	_, err := writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (bool, error) {
		if !on {
			// Ended first, so that a session does not live longer than the right.
			if _, err := tx.Exec("DELETE FROM network_managers WHERE client_id=?", client); err != nil {
				return false, err
			}
			return true, fence(tx, client, now)
		}
		var key []byte
		err := tx.QueryRow(managingDevice, client, now).Scan(&key)
		if errors.Is(err, sql.ErrNoRows) {
			return false, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Only a browser that you invited as an owner with --confirm, and confirmed here, can manage pages.")
		}
		if err != nil {
			return false, err
		}
		return true, one(tx, "INSERT INTO network_managers VALUES(?,?,?) ON CONFLICT(client_id) DO UPDATE SET public_key=excluded.public_key,granted_at_ms=excluded.granted_at_ms", client, key, now)
	})
	return err
}

// NetworkGuest is a person of role user, and the device that invited them.
type NetworkGuest struct {
	Member    string  `json:"memberId"`
	Name      string  `json:"name"`
	Joined    bool    `json:"joined"`
	InvitedBy *Device `json:"invitedBy"` // absent for an invitation made on this machine
}

type Device struct {
	ID   string `json:"clientId"`
	Name string `json:"name"`
}

// NetworkGuests lists the people who can come in, or still have an invitation.
func (s *Store) NetworkGuests(ctx context.Context) ([]NetworkGuest, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.member_id,m.display_name,
 EXISTS(SELECT 1 FROM member_machines mm WHERE mm.member_id=m.member_id), coalesce(g.client_id,''), coalesce(g.name,'')
 FROM members m JOIN network_members n USING(remote_id,member_id)
 LEFT JOIN invites i ON i.invite_id=(SELECT f.invite_id FROM invites f WHERE f.member_id=m.member_id ORDER BY f.rowid LIMIT 1)
 LEFT JOIN grants g ON g.client_id=i.created_by
 WHERE m.role='user' AND n.kind='person' AND m.revoked_at_ms IS NULL ORDER BY m.created_at_ms,m.member_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []NetworkGuest{}
	for rows.Next() {
		var g NetworkGuest
		var by Device
		if err := rows.Scan(&g.Member, &g.Name, &g.Joined, &by.ID, &by.Name); err != nil {
			return nil, err
		}
		if by.ID != "" {
			g.InvitedBy = &by
		}
		list = append(list, g)
	}
	return list, rows.Err()
}
