package remotestore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const ManagementPageLimit = 50
const removalLimit = 1000

// ManagementInput holds the operation-specific fields validated at signed admission.
type ManagementInput struct {
	MemberTarget
	Operation, ID, ClientID, Name, Fingerprint, Setting string
	Enabled                                             bool
	Value                                               jsontext.Value
	Cursor                                              *string
	Limit                                               int
	Digest                                              [32]byte
}

type viewAccess struct{ remote, caller, member string }

func (a viewAccess) admin() bool { return a.member == "" }
func (a viewAccess) filter() any {
	if a.admin() {
		return nil
	}
	return a.member
}

func access(ctx context.Context, tx *sql.Tx, actor *remoteprotocol.Grant, now uint64) (viewAccess, error) {
	var a viewAccess
	machine, err := machineIn(ctx, tx)
	if err != nil {
		return a, err
	}
	a.remote = machine.ID
	a.caller = "local-owner"
	if actor == nil {
		return a, nil
	}
	g, ok, err := grantIn(ctx, tx, actor.ClientID)
	if err != nil {
		return a, err
	}
	if !ok || !g.LiveAt(now) || g.Revision != actor.Revision || g.PublicKey != actor.PublicKey || g.Kind != "browser" || g.Origin != actor.Origin {
		return a, denied()
	}
	m, err := memberOf(ctx, tx, g.ClientID)
	if err != nil {
		return a, err
	}
	if m.RevokedAtMs != nil || m.MemberID == "" {
		return a, denied()
	}
	owner, err := designated(tx)
	if err != nil {
		return a, err
	}
	a.caller = g.ClientID
	if owner != g.ClientID || m.Role != "owner" {
		a.member = m.MemberID
	}
	return a, nil
}

// The adapter adds session activity after releasing the store and validates
// the snapshot again before signing. Grants are never part of the response.
type ManagementView struct {
	scope  viewAccess
	target string
	Grants []remoteprotocol.Grant
	Rows   []map[string]any
	Result map[string]any
}

func (s *Store) ValidateView(ctx context.Context, actor *remoteprotocol.Grant, v ManagementView) error {
	_, err := writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (bool, error) {
		a, err := access(ctx, tx, actor, now)
		if err != nil {
			return false, err
		}
		if a != v.scope {
			return false, denied()
		}
		for _, g := range v.Grants {
			m, err := memberOf(ctx, tx, g.ClientID)
			if err != nil {
				return false, err
			}
			if v.target != "" && m.MemberID != v.target || !a.admin() && m.MemberID != a.member {
				return false, denied()
			}
			current, ok, err := grantIn(ctx, tx, g.ClientID)
			if err != nil {
				return false, err
			}
			if !ok || g.Revision != current.Revision {
				return false, denied()
			}
		}
		return true, nil
	})
	return err
}

func (s *Store) ManagementRead(ctx context.Context, actor *remoteprotocol.Grant, in ManagementInput) (ManagementView, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (ManagementView, error) {
		var v ManagementView
		a, err := access(ctx, tx, actor, now)
		if err != nil {
			return v, err
		}
		v.scope = a
		if actor == nil && in.Operation != "remote.members.list" && in.Operation != "remote.members.machines" {
			return v, invalidManagement()
		}
		switch in.Operation {
		case "remote.members.summary":
			var count, last *uint64
			if a.admin() {
				err = tx.QueryRow(`SELECT (SELECT COUNT(*) FROM members WHERE remote_id=?1 AND revoked_at_ms IS NULL),
 (SELECT MAX(u.used_at_ms) FROM device_last_use u JOIN member_machines m USING(client_id) WHERE m.remote_id=?1)`, a.remote).Scan(&count, &last)
			}
			v.Result = map[string]any{"remoteId": a.remote, "memberCount": count, "lastActiveAtMs": last}
		case "remote.settings.show":
			var reason any
			if !a.admin() {
				reason = "local_cli_required"
			}
			v.Result = map[string]any{"settings": settingsView(ReadSettingsOrDefault(filepath.Dir(s.directory))), "capabilities": map[string]bool{"settingsWrite": a.admin(), "devicesWrite": a.admin()}, "readOnlyReason": reason}
		case "remote.devices.remove-others.preview":
			if !a.admin() {
				return v, readOnly()
			}
			var ids []string
			var fingerprint string
			ids, fingerprint, err = removalTargets(tx, a.caller)
			v.Result = map[string]any{"count": len(ids), "fingerprint": fingerprint}
		case "remote.management.operation":
			v.Result, err = managementReceipt(ctx, tx, a.caller, in.ID, now)
		case "remote.members.list", "remote.members.machines", "remote.devices.list":
			if in.Limit < 1 || in.Limit > ManagementPageLimit {
				return v, invalidManagement()
			}
			if in.Operation == "remote.devices.list" {
				err = v.devicePage(tx, in)
			} else {
				err = v.memberPage(tx, in, filepath.Dir(s.directory))
			}
			if err == nil && in.Operation != "remote.members.list" {
				err = v.projectGrants(ctx, tx, now)
			}
		default:
			err = invalidManagement()
		}
		return v, err
	})
}

func (v *ManagementView) devicePage(tx *sql.Tx, in ManagementInput) error {
	a := v.scope
	after := ""
	if in.Cursor != nil {
		owner, last, ok := strings.Cut(string(decodeCursor(*in.Cursor, 98)), ":")
		if !ok || owner != a.caller || !remoteprotocol.CoreID(last) {
			return invalidManagement()
		}
		after = last
	}
	ids, err := idsIn(tx, `SELECT client_id FROM grants WHERE disabled=0 AND client_id>?1 AND (?2 IS NULL OR EXISTS(
 SELECT 1 FROM member_machines mm WHERE mm.client_id=grants.client_id AND mm.remote_id=?3 AND mm.member_id=?2))
 ORDER BY client_id LIMIT ?4`, after, a.filter(), a.remote, in.Limit+1)
	if err != nil {
		return err
	}
	var cursor any
	if len(ids) > in.Limit {
		ids = ids[:in.Limit]
		cursor = remoteprotocol.EncodeBase64URL([]byte(a.caller + ":" + ids[len(ids)-1]))
	}
	for _, id := range ids {
		v.Grants = append(v.Grants, remoteprotocol.Grant{ClientID: id})
	}
	v.Result = map[string]any{"nextCursor": cursor}
	return nil
}

func decodeCursor(token string, size int) []byte {
	if len(token) != size {
		return nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || remoteprotocol.EncodeBase64URL(raw) != token {
		return nil
	}
	return raw
}

func (v *ManagementView) memberPage(tx *sql.Tx, in ManagementInput, root string) error {
	a := v.scope
	view := "members"
	if in.Operation == "remote.members.machines" {
		view = "machines"
		v.target = in.MemberID
		if !a.admin() && a.member != v.target {
			return denied()
		}
		if _, err := personIn(tx, a.remote, v.target); err != nil {
			return invalidManagement()
		}
	}
	frame, err := json.Marshal([]any{a.remote, a.caller, a.filter(), view, v.target})
	if err != nil {
		return err
	}
	binding := sha256.Sum256(frame)
	var after int64
	if in.Cursor != nil {
		raw := decodeCursor(*in.Cursor, 54)
		if len(raw) != 40 || [32]byte(raw) != binding {
			return invalidManagement()
		}
		after = int64(binary.BigEndian.Uint64(raw[32:]))
		if after <= 0 {
			return invalidManagement()
		}
	}
	var rows *sql.Rows
	if view == "members" {
		rows, err = tx.Query(`SELECT rowid,`+personColumns+`,(SELECT MAX(u.used_at_ms) FROM member_machines m
 JOIN device_last_use u USING(client_id) WHERE m.remote_id=members.remote_id AND m.member_id=members.member_id
 AND u.used_at_ms>=m.associated_at_ms) FROM members WHERE remote_id=?1 AND (?2 IS NULL OR member_id=?2)
 AND rowid>?3 ORDER BY rowid LIMIT ?4`, a.remote, a.filter(), after, in.Limit+1)
	} else {
		rows, err = tx.Query("SELECT rowid,client_id FROM member_machines WHERE remote_id=? AND member_id=? AND rowid>? ORDER BY rowid LIMIT ?", a.remote, v.target, after, in.Limit+1)
	}
	if err != nil {
		return err
	}
	defer rows.Close()
	v.Result = map[string]any{"remoteId": a.remote, "nextCursor": nil}
	var people []map[string]any
	for rows.Next() {
		if len(people)+len(v.Grants) == in.Limit {
			v.Result["nextCursor"] = remoteprotocol.EncodeBase64URL(binary.BigEndian.AppendUint64(binding[:], uint64(after)))
			break
		}
		if view == "members" {
			var m Member
			var last *uint64
			fields := append([]any{&after}, m.fields()...)
			if err := rows.Scan(append(fields, &last)...); err != nil {
				return err
			}
			p := m.person()
			p["lastUsedAtMs"] = last
			people = append(people, p)
		} else {
			var id string
			if err := rows.Scan(&after, &id); err != nil {
				return err
			}
			v.Grants = append(v.Grants, remoteprotocol.Grant{ClientID: id})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if view == "members" {
		v.Result["administrator"] = a.admin()
		v.Result["members"] = people
		v.Result["displayName"] = nil
		if name, ok := ReadSettingsOrDefault(root).RemoteName(); ok {
			v.Result["displayName"] = name
		}
	} else {
		v.Result["memberId"] = v.target
	}
	return nil
}

func deviceSummary(g remoteprotocol.Grant) map[string]any {
	return map[string]any{"clientId": g.ClientID, "name": g.Name, "kind": g.Kind, "issuedAtMs": g.IssuedAtMs, "expiresAtMs": g.ExpiresAtMs, "revision": g.Revision, "revoked": g.Disabled, "talkEnabled": slices.Contains(g.Scopes, "talk")}
}

func (v *ManagementView) projectGrants(ctx context.Context, tx *sql.Tx, now uint64) error {
	key := "devices"
	if v.target != "" {
		key = "machines"
	}
	for i, row := range v.Grants {
		g, ok, err := grantIn(ctx, tx, row.ClientID)
		if err != nil {
			return err
		}
		if !ok {
			return invalidManagement()
		}
		v.Grants[i] = g
		d := deviceSummary(g)
		if key == "machines" {
			if _, err := g.Authority(); err != nil {
				return err
			}
			delete(d, "issuedAtMs")
			delete(d, "talkEnabled")
			d["sendingScope"] = slices.Contains(g.Scopes, "talk")
			d["delivery"] = g.Mode
			d["grantLive"] = g.LiveAt(now)
			d["recipientAccess"] = "restricted"
			if g.Agents == "all" {
				d["recipientAccess"] = "all"
			}
		}
		var used *uint64
		if err := tx.QueryRow("SELECT MAX(used_at_ms) FROM device_last_use WHERE client_id=?", g.ClientID).Scan(&used); err != nil {
			return err
		}
		d["lastUsedAtMs"] = used
		d["thisBrowser"] = g.ClientID == v.scope.caller
		d["liveSessionCount"] = nil
		d["lastActivityAtMs"] = nil
		v.Rows = append(v.Rows, d)
	}
	v.Result[key] = v.Rows
	return nil
}

func removalTargets(tx *sql.Tx, keep string) ([]string, string, error) {
	rows, err := tx.Query("SELECT client_id,revision FROM grants WHERE disabled=0 AND client_id!=? ORDER BY client_id LIMIT ?", keep, removalLimit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var ids []string
	var pairs [][]any
	for rows.Next() {
		var id string
		var revision uint64
		if err := rows.Scan(&id, &revision); err != nil {
			return nil, "", err
		}
		if len(ids) == removalLimit {
			return nil, "", remoteprotocol.NewError("REMOTE_DEVICE_REMOVAL_LIMIT", "Too many devices for one removal.")
		}
		ids = append(ids, id)
		pairs = append(pairs, []any{id, revision})
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	frame, err := json.Marshal([]any{keep, pairs})
	if err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256(frame)
	return ids, hex.EncodeToString(digest[:]), nil
}
