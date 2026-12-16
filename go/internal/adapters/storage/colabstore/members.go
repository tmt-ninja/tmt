package colabstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// MemberChange adds a member, removes one, or changes its role on its pages.
type MemberChange struct {
	Operation  string   `json:"operation"`
	ID         string   `json:"memberId"`
	Role       string   `json:"role,omitempty"`
	Sign, Enc  [32]byte `json:"-"`
	Pages      []string `json:"pages"`
	SignKey    string   `json:"signKey,omitempty"`
	EncryptKey string   `json:"encKey,omitempty"`
}

var roleRank = map[string]int{"viewer": 1, "commenter": 2, "editor": 3}

func MemberRoleRank(role string) int { return roleRank[role] }

// MemberDigest binds retries to the complete original selection, including
// the inspected revision and all pages affected by a reduction.
func (c MemberChange) MemberDigest(key *Keyring, operation string, expected uint64) ([32]byte, error) {
	if !colabmodel.ValidGeneratedID(operation) || !colabmodel.ValidGeneratedID(c.ID) || len(c.Pages) == 0 || len(c.Pages) > 256 {
		return [32]byte{}, ErrInvalid
	}
	for i, page := range c.Pages {
		if !colabmodel.ValidGeneratedID(page) || slices.Contains(c.Pages[:i], page) {
			return [32]byte{}, ErrInvalid
		}
	}
	switch c.Operation {
	case "member.add":
		if roleRank[c.Role] == 0 || c.Enc == [32]byte{} {
			return [32]byte{}, ErrInvalid
		}
		c.SignKey, c.EncryptKey = b64(c.Sign[:]), b64(c.Enc[:])
	case "member.role":
		if roleRank[c.Role] == 0 {
			return [32]byte{}, ErrInvalid
		}
	case "member.remove":
		c.Role = ""
	default:
		return [32]byte{}, ErrInvalid
	}
	selected, err := json.Marshal(c)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(append([]byte("tmt-colab-member-operation-v1\x00"+key.space+"\x00"+strconv.FormatUint(expected, 10)+"\x00"), selected...)), nil
}

// ChangeMember applies one member change in one owner transaction, as the
// native owner does: an added member reads the pages' retained history, or
// only a new epoch when a page shares current history; a removal cuts its
// devices' streams and advances every writable page it could read; a role
// reduction cuts its devices' streams and keeps the epoch. rotate signs one
// page's epoch advance and commits it.
func (s *Store) ChangeMember(ctx context.Context, key *Keyring, operation string, expected uint64, c MemberChange, rotate func(*PageSnapshot, CommitRotation) error) ([]byte, error) {
	digest, err := c.MemberDigest(key, operation, expected)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if saved, err := recordedTransition(ctx, tx, operation, digest); err != nil || saved != nil {
		return saved, err
	}
	a, err := readLog(ctx, tx, key, colabmodel.SpaceScopePage)
	if err != nil {
		return nil, err
	}
	if a.Head.Revision != expected {
		return nil, ErrConflict
	}
	var statements []json.RawMessage
	wrapLists := [][]json.RawMessage{}
	var rotations []string
	switch c.Operation {
	case "member.add":
		if _, exists := a.Principal("member", c.ID); exists {
			return nil, ErrConflict
		}
		current := map[string]bool{}
		for _, page := range c.Pages {
			log, err := readLog(ctx, tx, key, page)
			if err != nil {
				return nil, err
			}
			if !log.Policy.Writable() {
				return nil, ErrDenied
			}
			current[page] = log.Policy.CurrentHistory
		}
		pages, err := json.Marshal(c.Pages)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(colabmodel.StatementMemberAdd{MemberID: c.ID, Role: c.Role, SignKey: b64(c.Sign[:]), EncKey: b64(c.Enc[:]), Pages: pages})
		if err != nil {
			return nil, err
		}
		if statements, err = s.appendOwner(ctx, tx, key, a, "member.add", body, statements); err != nil {
			return nil, err
		}
		if a, err = readLog(ctx, tx, key, colabmodel.SpaceScopePage); err != nil {
			return nil, err
		}
		record, err := json.Marshal(map[string]any{"kind": "member", "id": c.ID, "role": c.Role, "signing_key": c.Sign, "encryption_key": c.Enc, "pages": c.Pages, "revoked": false})
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO recipients VALUES ('member',?,?)", c.ID, record); err != nil {
			return nil, err
		}
		for _, page := range c.Pages {
			// Current history: the member reads only a new epoch.
			if current[page] {
				rotations = append(rotations, page)
				continue
			}
			list, err := joinWraps(ctx, tx, key, page, "member", c.ID, c.Enc, a.Head.Revision)
			if err != nil {
				return nil, err
			}
			if len(list) > 0 {
				wrapLists = append(wrapLists, list)
			}
		}
	default:
		grant, ok := a.Principal("member", c.ID)
		if !ok || grant.Revoked || c.ID == a.Head.OwnerMember.ID || !slices.Equal(grant.Pages, c.Pages) {
			return nil, ErrDenied
		}
		reduction := c.Operation == "member.remove" || roleRank[c.Role] < roleRank[grant.Role]
		var cuts []colabmodel.StatementCut
		var active []string
		if reduction {
			if cuts, active, err = principalCuts(ctx, tx, key, "member", c.ID, grant.Pages); err != nil {
				return nil, err
			}
		}
		if cuts == nil {
			cuts = []colabmodel.StatementCut{}
		}
		payload := map[string]any{"memberId": c.ID, "cuts": cuts}
		if c.Operation == "member.role" {
			payload["role"] = c.Role
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		if statements, err = s.appendOwner(ctx, tx, key, a, c.Operation, body, statements); err != nil {
			return nil, err
		}
		update := `UPDATE recipients SET record=CAST(json_set(CAST(record AS TEXT),'$.role',?) AS BLOB) WHERE kind='member' AND id=?`
		value := any(c.Role)
		if c.Operation == "member.remove" {
			update, value = `UPDATE recipients SET record=CAST(json_set(CAST(record AS TEXT),'$.revoked',json(?)) AS BLOB) WHERE kind='member' AND id=?`, "true"
			devices, err := issuedDevices(ctx, tx, "member", c.ID)
			if err != nil {
				return nil, err
			}
			for _, id := range devices {
				if _, err = tx.ExecContext(ctx, `UPDATE devices SET record=CAST(json_set(CAST(record AS TEXT),'$.revoked',json('true')) AS BLOB) WHERE id=?`, id); err != nil {
					return nil, err
				}
			}
			rotations = active
		}
		if _, err = tx.ExecContext(ctx, update, value, c.ID); err != nil {
			return nil, err
		}
	}
	if len(rotations) > 0 {
		if statements, wrapLists, err = s.rotateIn(ctx, tx, key, rotations, rotate, statements, wrapLists); err != nil {
			return nil, err
		}
	}
	outcome, err := json.Marshal(map[string]any{"statements": statements, "wrapLists": wrapLists})
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO owner_operations(id,digest,outcome) VALUES (?,?,?)", operation, digest[:], outcome); err != nil {
		return nil, err
	}
	return outcome, tx.Commit()
}

// principalCuts cuts the streams of one principal's devices on the writable
// pages it reaches, and answers those pages.
func principalCuts(ctx context.Context, tx *sql.Tx, key *Keyring, kind, id string, pages []string) ([]colabmodel.StatementCut, []string, error) {
	devices, err := issuedDevices(ctx, tx, kind, id)
	if err != nil {
		return nil, nil, err
	}
	var active []string
	cuts := []colabmodel.StatementCut{}
	for _, page := range pages {
		log, err := readLog(ctx, tx, key, page)
		if err != nil {
			return nil, nil, err
		}
		if !log.Policy.Writable() {
			continue
		}
		active = append(active, page)
		p, err := snapshot(ctx, tx, key, page)
		if err != nil {
			return nil, nil, err
		}
		for _, cut := range p.Cuts {
			if !slices.Contains(devices, cut.StreamID) {
				continue
			}
			if len(cuts) >= 512 {
				return nil, nil, ErrCapacity
			}
			wire, err := cut.Encode()
			if err != nil {
				return nil, nil, err
			}
			cuts = append(cuts, colabmodel.StatementCut{PageID: page, Epoch: strconv.FormatUint(log.Policy.Epoch, 10), Namespace: cut.Namespace, Cut: b64(wire)})
		}
	}
	return cuts, active, nil
}
