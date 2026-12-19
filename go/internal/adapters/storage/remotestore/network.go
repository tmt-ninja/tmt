package remotestore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// The v1 opener rejects later ledger numbers and uses positional inserts
// into members. Keep optional attributes in a one-to-one extension of that
// row so a rollback can still start and pair loopback devices.
const networkSchema = `
CREATE TABLE IF NOT EXISTS network_binding(singleton INTEGER PRIMARY KEY CHECK(singleton=1),origin TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS network_members(
 remote_id TEXT NOT NULL, member_id TEXT PRIMARY KEY,
 kind TEXT NOT NULL CHECK(kind IN ('person','agent')), owner_member_id TEXT REFERENCES network_members(member_id),
 CHECK((kind='agent')=(owner_member_id IS NOT NULL)),
 FOREIGN KEY(remote_id,member_id) REFERENCES members(remote_id,member_id));
CREATE TABLE IF NOT EXISTS invites(
 invite_id TEXT PRIMARY KEY, member_id TEXT NOT NULL REFERENCES network_members(member_id),
 kind TEXT NOT NULL CHECK(kind IN ('browser','cli')), secret_hash BLOB UNIQUE NOT NULL CHECK(length(secret_hash)=32),
 expires_at_ms INTEGER NOT NULL, used_at_ms INTEGER, created_by TEXT NOT NULL,
 origin TEXT NOT NULL, confirm INTEGER NOT NULL, approved_key BLOB, replace_id TEXT, claimed_id TEXT REFERENCES grants(client_id));
`

const (
	DevicesPerMember     = 5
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
			return false, remoteprotocol.NewError("REMOTE_ORIGIN_CHANGED", "Changing the public origin requires --change-origin and re-enrolment.")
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

func ownerBrowser(tx *sql.Tx, m Member, g remoteprotocol.Grant) bool {
	id, err := designated(tx)
	return err == nil && id == g.ClientID && m.Role == "owner" && g.Kind == "browser"
}

type Invitation struct {
	ID      string `json:"inviteId"`
	Member  string `json:"memberId"`
	Expires uint64 `json:"expiresAtMs"`
	Secret  string `json:"-"`
}
type InviteRequest struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	Owner   string `json:"ownerMemberId"`
	Confirm bool   `json:"confirm"`
	Self    bool   `json:"self"`
	Rotate  bool   `json:"rotate"`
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
		if actor != nil {
			m, err := networkActor(ctx, tx, *actor, now)
			if err != nil || actor.Origin != origin {
				return out, denied()
			}
			creator = actor.ClientID
			switch {
			case in.Self:
				if in.Owner != "" || in.Name != "" {
					return out, denied()
				}
				out.Member = m.MemberID
				device = actor.Kind
				if in.Rotate {
					replace = creator
				}
			case in.Owner == m.MemberID:
			case !ownerBrowser(tx, m, *actor):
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
				if err != nil || len(ids) != 1 {
					return out, remoteprotocol.NewError("REMOTE_MEMBER_AMBIGUOUS", "Choose one active person with --owner <member-id>.")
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
		if creator == "local-owner" && e.Kind == "browser" {
			m, err := personIn(tx, e.MachineID, member)
			if err != nil {
				return out, err
			}
			if m.Role == "owner" {
				if err := designate(ctx, tx, g, e.Origin, now); err != nil {
					return out, err
				}
			}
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

func (s *Store) Principal(ctx context.Context, g remoteprotocol.Grant) (id, role, kind string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT m.member_id,m.role,n.kind FROM members m JOIN network_members n USING(remote_id,member_id)
 JOIN member_machines mm USING(remote_id,member_id) JOIN grants g USING(client_id)
 WHERE g.client_id=? AND g.revision=? AND g.origin=? AND g.disabled=0 AND m.revoked_at_ms IS NULL`, g.ClientID, g.Revision, g.Origin).Scan(&id, &role, &kind)
	return
}

func (s *Store) NetworkRevoke(ctx context.Context, actor remoteprotocol.Grant, client string, revision uint64) error {
	_, err := writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (bool, error) {
		m, err := networkActor(ctx, tx, actor, now)
		if err != nil || !ownerBrowser(tx, m, actor) {
			return false, denied()
		}
		target, ok, err := grantIn(ctx, tx, client)
		if err != nil || !ok || target.Origin != actor.Origin || target.Revision != revision || target.Disabled || client == actor.ClientID {
			return false, conflict()
		}
		if err := revokeIn(ctx, tx, client, now); err != nil {
			return false, err
		}
		return true, fence(tx, client, now)
	})
	return err
}
