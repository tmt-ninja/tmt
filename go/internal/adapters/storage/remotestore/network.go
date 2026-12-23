package remotestore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const (
	DevicesPerMember = 5
	// AgentsPerMember and OpenInvitesPerMember bound what a member adds from
	// a device. The local owner has no such limit.
	AgentsPerMember      = 20
	OpenInvitesPerMember = 5
	InviteLifetime       = 24 * time.Hour
	NetworkGrantLifetime = 30 * 24 * time.Hour
)

func networkMember(tx *sql.Tx, id string) (bool, error) {
	var yes bool
	err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM network_members WHERE member_id=?)", id).Scan(&yes)
	return yes, err
}

func (s *Store) BindOrigin(ctx context.Context, origin string, change bool) error {
	if !remoteprotocol.NetworkOrigin(origin) {
		return invalidManagement()
	}
	_, err := writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (bool, error) {
		var old string
		err := tx.QueryRow("SELECT origin FROM network_binding").Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return true, one(tx, "INSERT INTO network_binding VALUES(1,?)", origin)
		}
		if err != nil || old == origin {
			return false, err
		}
		ids, err := idsIn(tx, "SELECT client_id FROM grants WHERE origin=? AND disabled=0", old)
		if err != nil {
			return false, err
		}
		if len(ids) > 0 && !change {
			return false, remoteprotocol.NewError("REMOTE_ORIGIN_CHANGED", "Remote did not start, because devices are paired for "+old+" and not for "+origin+". To keep them, start it with --public-origin "+old+". To move, add --change-origin: this ends the access of those devices, and each needs a new invitation.")
		}
		for _, id := range ids {
			if err := revokeIn(ctx, tx, id, now); err != nil {
				return false, err
			}
			if err := fence(tx, id, now); err != nil {
				return false, err
			}
		}
		if _, err = tx.Exec("UPDATE invites SET expires_at_ms=? WHERE origin=?", now, old); err != nil {
			return false, err
		}
		return true, one(tx, "UPDATE network_binding SET origin=?", origin)
	})
	return err
}

type Invitation struct {
	ID      string `json:"inviteId"`
	Member  string `json:"memberId"`
	Expires uint64 `json:"expiresAtMs"`
	Secret  string `json:"-"`
}

// MemberLimit is the refusal of an invitation above a member's limit.
const MemberLimit = "REMOTE_MEMBER_LIMIT"

type InviteRequest struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	Owner   string `json:"ownerMemberId"`
	Confirm bool   `json:"confirm"`
	Self    bool   `json:"self"`
	Rotate  bool   `json:"rotate"`
	// By is the managing device that asked Colab for the invitation. Only this
	// machine names it. The invitation ends with that device's right.
	By string `json:"by,omitzero"`
}

func networkActor(ctx context.Context, tx *sql.Tx, actor remoteprotocol.Grant, now uint64) (Member, error) {
	g, ok, err := grantIn(ctx, tx, actor.ClientID)
	if err != nil || !ok || !g.LiveAt(now) || g.PublicKey != actor.PublicKey || g.Revision != actor.Revision || g.Kind != actor.Kind || g.Origin != actor.Origin || !remoteprotocol.NetworkOrigin(g.Origin) {
		return Member{}, denied()
	}
	m, err := memberOf(ctx, tx, g.ClientID)
	if err != nil || m.RevokedAtMs != nil {
		return Member{}, denied()
	}
	return m, nil
}

// dropUnusedInvites removes what a member and its agents left unused: ended
// invitations, and agents whose only invitations have ended.
func dropUnusedInvites(tx *sql.Tx, member string, now uint64) error {
	if _, err := tx.Exec(`DELETE FROM invites WHERE used_at_ms IS NULL AND expires_at_ms<=?1
 AND member_id IN (SELECT member_id FROM network_members WHERE member_id=?2 OR owner_member_id=?2)`, now, member); err != nil {
		return err
	}
	ids, err := idsIn(tx, `SELECT n.member_id FROM network_members n JOIN members m USING(remote_id,member_id)
 WHERE n.owner_member_id=? AND m.revoked_at_ms IS NULL
 AND NOT EXISTS(SELECT 1 FROM invites i WHERE i.member_id=n.member_id)
 AND NOT EXISTS(SELECT 1 FROM member_machines d WHERE d.member_id=n.member_id)`, member)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := one(tx, "DELETE FROM network_members WHERE member_id=?", id); err != nil {
			return err
		}
		if err := one(tx, "DELETE FROM members WHERE member_id=?", id); err != nil {
			return err
		}
	}
	return nil
}

func memberRoom(tx *sql.Tx, limit int, count, member, refusal string) error {
	var used int
	if err := tx.QueryRow(count, member).Scan(&used); err != nil {
		return err
	}
	if used >= limit {
		return remoteprotocol.NewError(MemberLimit, refusal)
	}
	return nil
}

// A nil actor is reserved for private control socket calls.
func (s *Store) Invite(ctx context.Context, origin string, actor *remoteprotocol.Grant, in InviteRequest) (Invitation, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (Invitation, error) {
		var out Invitation
		var configured string
		if tx.QueryRow("SELECT origin FROM network_binding").Scan(&configured) != nil || configured != origin {
			return out, denied()
		}
		creator, kind, device := "local-owner", "person", "browser"
		var parent, replace any
		if in.Role == "" {
			in.Role = "user"
		}
		if in.Role != "user" && in.Role != "owner" || in.Role == "owner" && (actor != nil || in.Owner != "") {
			return out, denied()
		}
		if in.By != "" {
			if actor != nil || in.Role != "user" || in.Owner != "" || in.Self {
				return out, denied()
			}
			if ok, err := managesIn(tx, in.By, origin, now); err != nil || !ok {
				return out, denied()
			}
			creator = in.By
		}
		if actor != nil {
			m, err := networkActor(ctx, tx, *actor, now)
			if err != nil || actor.Origin != origin {
				return out, denied()
			}
			creator = actor.ClientID
			if err := dropUnusedInvites(tx, m.MemberID, now); err != nil {
				return out, err
			}
			switch {
			case in.Self:
				if in.Owner != "" || in.Name != "" {
					return out, denied()
				}
				if in.Rotate {
					// A new rotation takes the place of one that was never claimed.
					if _, err := tx.Exec("DELETE FROM invites WHERE replace_id=? AND used_at_ms IS NULL", creator); err != nil {
						return out, err
					}
				} else if err := memberRoom(tx, OpenInvitesPerMember, "SELECT count(*) FROM invites WHERE member_id=? AND replace_id IS NULL AND used_at_ms IS NULL", m.MemberID,
					fmt.Sprintf("No invitation was made, because this member already has %d open ones. Use one of them, or try again later: an unused invitation ends after 24 hours.", OpenInvitesPerMember)); err != nil {
					return out, err
				}
				out.Member = m.MemberID
				device = actor.Kind
				if in.Rotate {
					replace = creator
				}
			case in.Owner == m.MemberID:
				if err := memberRoom(tx, AgentsPerMember, "SELECT count(*) FROM network_members JOIN members USING(remote_id,member_id) WHERE owner_member_id=? AND revoked_at_ms IS NULL", m.MemberID,
					fmt.Sprintf("No agent was invited, because this member already has %d agents. The owner of the machine can remove one there with tmt remote members revoke <member-id>.", AgentsPerMember)); err != nil {
					return out, err
				}
			default:
				// Inviting people is the local owner's act, on this machine.
				return out, denied()
			}
		} else if in.Self {
			return out, denied()
		}
		if in.Rotate && !in.Self {
			return out, denied()
		}
		if !in.Self {
			if !remoteprotocol.ValidDeviceName(in.Name) {
				return out, invalidManagement()
			}
			machine, err := machineIn(ctx, tx)
			if err != nil {
				return out, err
			}
			if in.Owner == "@owner" && actor == nil {
				ids, err := idsIn(tx, "SELECT member_id FROM network_members JOIN members USING(remote_id,member_id) WHERE role='owner' AND revoked_at_ms IS NULL LIMIT 2")
				if err != nil {
					return out, err
				}
				switch len(ids) {
				case 0:
					return out, remoteprotocol.NewError("REMOTE_MEMBER_AMBIGUOUS", "No agent was invited, because there is no owner to put it under. Invite one with tmt remote members invite <name> --role owner, or name a person with --owner <member-id>; tmt remote members lists them.")
				case 1:
				default:
					return out, remoteprotocol.NewError("REMOTE_MEMBER_AMBIGUOUS", "No agent was invited, because there is more than one owner. Say whose agent it is with --owner <member-id>; tmt remote members lists them.")
				}
				in.Owner = ids[0]
			}
			if in.Owner != "" {
				var id string
				if tx.QueryRow("SELECT member_id FROM network_members JOIN members USING(remote_id,member_id) WHERE remote_id=? AND member_id=? AND kind='person' AND revoked_at_ms IS NULL", machine.ID, in.Owner).Scan(&id) != nil {
					return out, denied()
				}
				parent, kind, device = id, "agent", "cli"
			}
			out.Member = remoteprotocol.NewID()
			if err := one(tx, "INSERT INTO members VALUES(?,?,?,?,0,1,?,NULL)", machine.ID, out.Member, in.Role, in.Name, now); err != nil {
				return out, err
			}
			if err := one(tx, "INSERT INTO network_members VALUES(?,?,?,?)", machine.ID, out.Member, kind, parent); err != nil {
				return out, err
			}
		}
		var code [16]byte
		rand.Read(code[:])
		digest := sha256.Sum256(code[:])
		out.Secret = remoteprotocol.PairingCodeText(code)
		out.ID = remoteprotocol.NewID()
		out.Expires = now + uint64(InviteLifetime.Milliseconds())
		return out, one(tx, "INSERT INTO invites(invite_id,member_id,kind,secret_hash,expires_at_ms,created_by,origin,confirm,replace_id) VALUES(?,?,?,?,?,?,?,?,?)", out.ID, out.Member, device, digest[:], out.Expires, creator, origin, in.Confirm, replace)
	})
}

type Offer struct {
	ID, Kind string
	Confirm  bool
}

func (s *Store) Offer(ctx context.Context, origin string, code [16]byte) (Offer, error) {
	var o Offer
	hash := sha256.Sum256(code[:])
	err := s.db.QueryRowContext(ctx, "SELECT invite_id,kind,confirm AND approved_key IS NULL FROM invites WHERE origin=? AND secret_hash=? AND expires_at_ms>? AND (used_at_ms IS NULL OR replace_id IS NOT NULL)", origin, hash[:], time.Now().UnixMilli()).Scan(&o.ID, &o.Kind, &o.Confirm)
	return o, err
}

func (s *Store) ConfirmInvite(ctx context.Context, id string, key [32]byte) error {
	_, err := writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (bool, error) {
		return true, one(tx, "UPDATE invites SET approved_key=? WHERE invite_id=? AND confirm=1 AND approved_key IS NULL AND used_at_ms IS NULL AND expires_at_ms>?", key[:], id, now)
	})
	return err
}

type Claim struct {
	Grant    remoteprotocol.Grant
	Replaced string
}

func (s *Store) ClaimInvite(ctx context.Context, e remoteprotocol.Enrollment, code [16]byte, machineKey [32]byte) (Claim, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (Claim, error) {
		var out Claim
		hash := sha256.Sum256(code[:])
		var member, claimed, creator string
		err := tx.QueryRow(`SELECT i.member_id,coalesce(i.replace_id,''),coalesce(i.claimed_id,''),i.created_by
 FROM invites i JOIN network_members n USING(member_id) JOIN members m USING(remote_id,member_id)
 JOIN network_binding b ON b.origin=i.origin
 WHERE i.origin=? AND i.invite_id=? AND i.kind=? AND i.secret_hash=? AND i.expires_at_ms>?
 AND m.remote_id=? AND m.revoked_at_ms IS NULL AND (i.confirm=0 OR i.approved_key=?)`, e.Origin, e.OfferID, e.Kind, hash[:], now, e.MachineID, e.PublicKey[:]).Scan(&member, &out.Replaced, &claimed, &creator)
		if err != nil {
			return out, denied()
		}
		if claimed != "" {
			g, ok, err := grantIn(ctx, tx, claimed)
			if out.Replaced == "" || err != nil || !ok || !g.LiveAt(now) || g.PublicKey != e.PublicKey || g.Name != e.Name {
				return out, denied()
			}
			out.Grant = g
			return out, nil
		}
		if creator != "local-owner" {
			g, ok, err := grantIn(ctx, tx, creator)
			if err != nil || !ok || !g.LiveAt(now) || g.Origin != e.Origin {
				return out, denied()
			}
			invitedByManager, err := personInvitedIn(tx, e.OfferID)
			if err != nil {
				return out, err
			}
			if invitedByManager {
				if ok, err := managesIn(tx, creator, e.Origin, now); err != nil || !ok {
					return out, denied()
				}
			}
		}
		var count int
		if err := tx.QueryRow(`SELECT count(*) FROM member_machines JOIN grants USING(client_id)
 WHERE member_id=? AND disabled=0 AND expires_at_ms>? AND client_id<>?`, member, now, out.Replaced).Scan(&count); err != nil || count >= DevicesPerMember {
			return out, denied()
		}
		expires := now + uint64(NetworkGrantLifetime.Milliseconds())
		g := remoteprotocol.Grant{ClientID: e.OfferID, PublicKey: e.PublicKey, Kind: e.Kind, Origin: e.Origin, Name: e.Name, Agents: "[]", Scopes: []string{"ext.use"}, Mode: "direct", IssuedAtMs: now, ExpiresAtMs: &expires, Revision: 1}
		receipt, err := remoteprotocol.ReceiptBytes(g, e.MachineID, machineKey)
		if err != nil {
			return out, err
		}
		if err := insertGrantRow(ctx, tx, g); err != nil {
			return out, err
		}
		if err := one(tx, "INSERT INTO member_machines VALUES(?,?,?,?)", e.MachineID, g.ClientID, member, now); err != nil {
			return out, err
		}
		if err := one(tx, "UPDATE invites SET used_at_ms=?,claimed_id=? WHERE invite_id=? AND used_at_ms IS NULL", now, g.ClientID, e.OfferID); err != nil {
			return out, err
		}
		if out.Replaced != "" {
			if err := revokeIn(ctx, tx, out.Replaced, now); err != nil {
				return out, err
			}
			if err := fence(tx, out.Replaced, now); err != nil {
				return out, err
			}
		}
		if err := one(tx, "UPDATE members SET revision=revision+1 WHERE remote_id=? AND member_id=?", e.MachineID, member); err != nil {
			return out, err
		}
		digest := sha256.Sum256(receipt)
		out.Grant = g
		return out, appendAudit(ctx, tx, auditEvent{time: now, client: g.ClientID, request: e.OfferID, operation: "remote.pair", resources: []string{member, g.ClientID}, digest: digest[:], revision: 1, decision: "committed"})
	})
}

// Principal is the network member that a grant belongs to.
type Principal struct {
	ID, Role, Kind string
	// Confirmed is true if the local owner compared this device's key with
	// "tmt remote members confirm" on this machine.
	Confirmed bool
	// Manages is the right that the owner gave to this one device here, on top
	// of Confirmed. It is asked for on every request and stored in no session.
	Manages bool
}

func (s *Store) Principal(ctx context.Context, g remoteprotocol.Grant) (p Principal, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT m.member_id,m.role,n.kind,
 EXISTS(SELECT 1 FROM invites i WHERE i.claimed_id=g.client_id AND i.confirm=1 AND i.approved_key=g.public_key),
 EXISTS(SELECT 1 FROM network_managers x WHERE x.client_id=g.client_id AND x.public_key=g.public_key)
 FROM members m JOIN network_members n USING(remote_id,member_id)
 JOIN member_machines mm USING(remote_id,member_id) JOIN grants g USING(client_id)
 WHERE g.client_id=? AND g.revision=? AND g.origin=? AND g.disabled=0 AND m.revoked_at_ms IS NULL`, g.ClientID, g.Revision, g.Origin).Scan(&p.ID, &p.Role, &p.Kind, &p.Confirmed, &p.Manages)
	p.Manages = p.Manages && p.Confirmed && p.Role == "owner" && p.Kind == "person"
	return
}
