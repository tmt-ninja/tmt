package remotestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Field order and names form part of the native association digest.
type Association struct {
	OperationID    string `json:"operation_id"`
	RemoteID       string `json:"remote_id"`
	MemberID       string `json:"member_id"`
	MemberRevision uint64 `json:"member_revision"`
	ClientID       string `json:"client_id"`
	GrantRevision  uint64 `json:"grant_revision"`
}

type AssociationOutcome struct {
	Member        Member `json:"member"`
	ClientID      string `json:"client_id"`
	GrantRevision uint64 `json:"grant_revision"`
}

func managementRoom(tx *sql.Tx, client string) error {
	var own, total int
	if err := tx.QueryRow("SELECT (SELECT COUNT(*) FROM management_receipts WHERE client_id=?),COUNT(*) FROM management_receipts", client).Scan(&own, &total); err != nil {
		return err
	}
	if own >= journalOperations || total >= 4*journalOperations {
		return remoteprotocol.NewError("REMOTE_MANAGEMENT_CAPACITY", "Retained management identity limit reached.")
	}
	return nil
}

// Associate uses nil only for a private local owner. Browser authority is
// rechecked in the same writer as both revisions and the original outcome.
func (s *Store) Associate(ctx context.Context, actor *remoteprotocol.Grant, r Association) (AssociationOutcome, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (AssociationOutcome, error) {
		var out AssociationOutcome
		for _, v := range []string{r.OperationID, r.RemoteID, r.MemberID, r.ClientID} {
			if !remoteprotocol.CoreID(v) {
				return out, conflict()
			}
		}
		scope, err := access(ctx, tx, actor, now)
		if err != nil {
			return out, err
		}
		if !scope.admin() {
			return out, denied()
		}
		if scope.remote != r.RemoteID || now > maxSafeInt-recoveryHorizon {
			return out, conflict()
		}
		client, revision, who := r.ClientID, r.GrantRevision, "local-owner"
		if actor != nil {
			client, revision, who = actor.ClientID, actor.Revision, "browser:"+actor.ClientID
		}
		frame, err := json.Marshal([]any{r, who})
		if err != nil {
			return out, err
		}
		digest := sha256.Sum256(frame)
		var op, prior string
		var saved []byte
		var deadline uint64
		err = tx.QueryRow("SELECT operation,digest,outcome,deadline_ms FROM management_receipts WHERE id=?", r.OperationID).Scan(&op, &saved, &prior, &deadline)
		if err == nil {
			if op != "remote.members.associate" || !bytes.Equal(saved, digest[:]) {
				return out, remoteprotocol.NewError("REMOTE_ID_CONFLICT", "Operation ID already used.")
			}
			if now >= deadline {
				return out, remoteprotocol.NewError("REMOTE_RESULT_EXPIRED", "Original association expired.")
			}
			err = json.Unmarshal([]byte(prior), &out)
			return out, err
		}
		if err != sql.ErrNoRows {
			return out, err
		}
		if err := managementRoom(tx, client); err != nil {
			return out, err
		}
		target, err := checkedPerson(ctx, tx, MemberTarget{r.RemoteID, r.MemberID, r.MemberRevision})
		if err != nil {
			return out, err
		}
		g, ok, err := grantIn(ctx, tx, r.ClientID)
		if err != nil {
			return out, err
		}
		if !ok || !g.LiveAt(now) || g.Revision != r.GrantRevision || target.RevokedAtMs != nil {
			return out, conflict()
		}
		source, err := memberOf(ctx, tx, r.ClientID)
		if err != nil {
			return out, err
		}
		for _, id := range []string{source.MemberID, target.MemberID} {
			network, err := networkMember(tx, id)
			if err != nil {
				return out, err
			}
			if network {
				return out, conflict()
			}
		}
		if source.RevokedAtMs != nil {
			return out, conflict()
		}
		if source.MemberID != target.MemberID {
			if err := moveMachine(ctx, tx, g, source, target, now); err != nil {
				return out, err
			}
		}
		out.Member, err = personIn(tx, r.RemoteID, r.MemberID)
		if err != nil {
			return out, err
		}
		out.ClientID = r.ClientID
		if err := tx.QueryRow("SELECT revision FROM grants WHERE client_id=?", r.ClientID).Scan(&out.GrantRevision); err != nil {
			return out, err
		}
		encoded, err := json.Marshal(out)
		if err != nil {
			return out, err
		}
		err = one(tx, "INSERT INTO management_receipts VALUES(?,?,'remote.members.associate',?,?,?,?,?)", r.OperationID, client, digest[:], revision, now, now+recoveryHorizon, string(encoded))
		return out, err
	})
}

func moveMachine(ctx context.Context, tx *sql.Tx, g remoteprotocol.Grant, source, target Member, now uint64) error {
	changed := false
	if !target.SendingEnabled {
		var err error
		changed, err = setScope(tx, g, false)
		if err != nil {
			return err
		}
	}
	if !changed {
		if err := one(tx, "UPDATE grants SET revision=revision+1 WHERE client_id=? AND revision<?", g.ClientID, maxSafeInt); err != nil {
			return err
		}
	}
	if err := one(tx, "UPDATE member_machines SET member_id=?,associated_at_ms=? WHERE remote_id=? AND client_id=?", target.MemberID, now, target.RemoteID, g.ClientID); err != nil {
		return err
	}
	if err := target.bump(tx); err != nil {
		return err
	}
	if err := source.bump(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE members SET revoked_at_ms=?,sending_enabled=0 WHERE remote_id=? AND member_id=?
 AND NOT EXISTS(SELECT 1 FROM member_machines WHERE remote_id=members.remote_id AND member_id=members.member_id)`, now, source.RemoteID, source.MemberID); err != nil {
		return err
	}
	if err := fence(tx, g.ClientID, now); err != nil {
		return err
	}
	return syncMemberDesignation(ctx, tx)
}

func (s *Store) ConfirmMemberGrant(ctx context.Context, g remoteprotocol.Grant) (Member, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, _ uint64) (Member, error) { return confirmMemberGrant(ctx, tx, g) })
}

// Confirmation can compose with the original pairing receipt in one writer.
func confirmMemberGrant(ctx context.Context, tx *sql.Tx, g remoteprotocol.Grant) (Member, error) {
	if !remoteprotocol.CoreID(g.ClientID) {
		return Member{}, remoteprotocol.StateUnavailable("invalid grant identity for member association")
	}
	if g.Disabled || g.Revision != 1 {
		return Member{}, conflict()
	}
	g.Mode = "direct"
	g.Scopes = slices.DeleteFunc(slices.Clone(g.Scopes), func(scope string) bool { return scope == "talk" })
	if _, err := g.Authority(); err != nil {
		return Member{}, err
	}
	prior, exists, err := grantIn(ctx, tx, g.ClientID)
	if err != nil {
		return Member{}, err
	}
	if !exists {
		if err := insertGrant(ctx, tx, g); err != nil {
			return Member{}, err
		}
		return memberOf(ctx, tx, g.ClientID)
	}
	if !prior.Disabled {
		return Member{}, errAlreadyPaired
	}
	if prior.Revision >= maxSafeInt-1 {
		return Member{}, conflict()
	}
	machine, err := machineIn(ctx, tx)
	if err != nil {
		return Member{}, err
	}
	id := remoteprotocol.NewID()
	if err := one(tx, "INSERT INTO members VALUES(?,?,'user',?,0,1,?,NULL)", machine.ID, id, g.Name, g.IssuedAtMs); err != nil {
		return Member{}, err
	}
	if err := one(tx, `UPDATE grants SET public_key=?,kind=?,origin=?,name=?,agents=?,scopes=?,mode='direct',
 issued_at_ms=?,expires_at_ms=?,revision=revision+1,disabled=0 WHERE client_id=? AND disabled=1 AND revision=?`,
		g.PublicKey[:], g.Kind, g.Origin, g.Name, g.Agents, strings.Join(g.Scopes, " "), g.IssuedAtMs, g.ExpiresAtMs, g.ClientID, prior.Revision); err != nil {
		return Member{}, err
	}
	if err := one(tx, "UPDATE member_machines SET member_id=?,associated_at_ms=? WHERE remote_id=? AND client_id=?", id, g.IssuedAtMs, machine.ID, g.ClientID); err != nil {
		return Member{}, err
	}
	if err := fence(tx, g.ClientID, g.IssuedAtMs); err != nil {
		return Member{}, err
	}
	if err := syncMemberDesignation(ctx, tx); err != nil {
		return Member{}, err
	}
	return memberOf(ctx, tx, g.ClientID)
}
