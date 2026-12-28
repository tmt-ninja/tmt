package spacestore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"reflect"
	"slices"
	"strconv"
)

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
func appendStatement(ctx context.Context, tx *sql.Tx, key *Keyring, prev *pagemodel.StatementHead, e *pagemodel.StatementEnvelope) (pagemodel.VerifiedStatement, error) {
	v, err := e.VerifyNext(key.space, key.owner, prev)
	if err != nil {
		return v, err
	}
	raw, err := e.JSON()
	if err != nil {
		return v, err
	}
	head := v.Head
	member := head.OwnerMember
	if _, err = tx.ExecContext(ctx, "INSERT INTO membership_log VALUES (?,?,?)", sequence(head.Revision), head.Hash[:], raw); err != nil {
		return v, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO owner_state VALUES (1,?,?,?,?,?,?,?) ON CONFLICT(singleton) DO UPDATE SET revision=excluded.revision,hash=excluded.hash`, key.space, key.owner[:], sequence(head.Revision), head.Hash[:], member.ID, member.SigningKey[:], member.EncryptionKey[:])
	return v, err
}
func bootstrap(ctx context.Context, tx *sql.Tx, key *Keyring, page string) (*pagemodel.Authority, error) {
	log, err := bootstrapMembership(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	return log.Fold(page)
}

func bootstrapMembership(ctx context.Context, tx *sql.Tx, key *Keyring) (*pagemodel.VerifiedLog, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM owner_state)").Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		member, err := key.ManagementMember()
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(pagemodel.StatementMemberAdd{MemberID: member.ID, Role: "editor", SignKey: b64(member.SigningKey[:]), EncKey: b64(member.EncryptionKey[:]), Pages: []byte("[]")})
		if err != nil {
			return nil, err
		}
		e, err := key.SignStatement(nil, "member.add", body)
		if err != nil {
			return nil, err
		}
		if _, err = appendStatement(ctx, tx, key, nil, e); err != nil {
			return nil, err
		}
		record, err := json.Marshal(map[string]any{"kind": "member", "id": member.ID, "role": "editor", "signing_key": member.SigningKey, "encryption_key": member.EncryptionKey, "pages": []string{}, "revoked": false})
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO recipients VALUES ('member',?,?)", member.ID, record); err != nil {
			return nil, err
		}
	}
	return readMembership(ctx, tx, key)
}

// RegisterOwnerDevice creates the space's management enrollment once and
// issues only a certificate for the supplied device public keys.
func (s *Store) RegisterOwnerDevice(ctx context.Context, key *Keyring, id string, sign, enc [32]byte, expires uint64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = s.issueDevice(ctx, tx, key, id, sign, enc, expires, ""); err != nil {
		return err
	}
	return tx.Commit()
}

// issueDevice certifies a device of the owner, or the hub's own writer for guest,
// a member. The record says so: the certificate alone reads as the owner's.
func (s *Store) issueDevice(ctx context.Context, tx *sql.Tx, key *Keyring, id string, sign, enc [32]byte, expires uint64, guest string) error {
	a, err := bootstrap(ctx, tx, key, pagemodel.SpaceScopePage)
	if err != nil {
		return err
	}
	var hash []byte
	if err = tx.QueryRowContext(ctx, "SELECT hash FROM membership_log WHERE revision=?", sequence(1)).Scan(&hash); err != nil {
		return err
	}
	if len(hash) != 32 {
		return ErrInvalid
	}
	c := pagemodel.Certificate{Space: key.space, IssuerKind: "member", IssuerID: a.Head.OwnerMember.ID, DeviceID: id, MembershipRevision: "1", SigningKey: sign, EncryptionKey: enc, IssuedAt: uint64(s.now().UnixMilli()), ExpiresAt: expires}
	chain, err := pagemodel.ManagementCertificate(key.seed, c, [32]byte(hash))
	if err != nil {
		return err
	}
	if _, err = a.Writer(chain, id, "content", a.Head.Revision, &c.IssuedAt); err != nil {
		return err
	}
	raw, err := chain.JSON()
	if err != nil {
		return err
	}
	list := make([]int, len(raw))
	for i, b := range raw {
		list[i] = int(b)
	}
	fields := map[string]any{"chain": list, "revoked": false}
	if guest != "" {
		fields["guest"] = guest
	}
	record, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO devices VALUES (?,?)", id, record); err != nil {
		return err
	}
	return nil
}

func (s *Store) NewPage(ctx context.Context, key *Keyring, page string, shell bool, project string, seed func(*pagemodel.Authority, [32]byte) ([]Envelope, error)) error {
	if !pagemodel.ValidGeneratedID(page) || page == pagemodel.SpaceScopePage {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	log, err := bootstrapMembership(ctx, tx, key)
	if err != nil {
		return err
	}
	a, err := log.Fold(page)
	if err != nil {
		return err
	}
	if a.Policy.Epoch != 1 || !a.Policy.Writable() {
		return ErrInvalid
	}
	if err = admitPages(ctx, tx, log, 1); err != nil {
		return err
	}
	var secret [32]byte
	rand.Read(secret[:])
	if _, err = tx.ExecContext(ctx, "INSERT INTO pages(page,epoch) VALUES (?,'1')", page); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO epoch_secrets VALUES (?,?,?)", page, sequence(1), secret[:]); err != nil {
		return err
	}
	// A new page may join one project, which also prefixes its work label.
	if project != "" {
		if shell {
			return ErrInvalid
		}
		if err := setPageProjects(ctx, tx, page, []string{project}); err != nil {
			return err
		}
	}
	// Shell pages are space navigation and have no owner-local work label.
	if !shell {
		if err := allocateWorkNumber(ctx, tx, page, sql.NullString{String: project, Valid: project != ""}); err != nil {
			return err
		}
	}
	// The browser proves the page epoch against a signed share, even for
	// a new private page. Bind the initial updates to that exact head.
	share, err := shareStatement(ctx, tx, key, page, "private", 1, false, &a.Head)
	if err != nil {
		return err
	}
	if _, err = appendStatement(ctx, tx, key, &a.Head, share); err != nil {
		return err
	}
	a, err = readLog(ctx, tx, key, page)
	if err != nil {
		return err
	}
	entries, err := seed(a, secret)
	if err != nil {
		return err
	}
	if len(entries) == 0 || len(entries) > 200 {
		return ErrInvalid
	}
	state, err := snapshot(ctx, tx, key, page)
	if err != nil {
		return err
	}
	now := uint64(s.now().UnixMilli())
	for _, e := range entries {
		if !e.valid() || e.Stream.Page != page || e.Stream.Epoch != 1 || e.Namespace != Content {
			return ErrInvalid
		}
		cert, err := a.Writer(state.Devices[e.Stream.ID], e.Stream.ID, "content", a.Head.Revision, &now)
		if err != nil || state.Revoked[e.Stream.ID] || cert.IssuerKind != "member" || cert.IssuerID != a.Head.OwnerMember.ID {
			return ErrInvalid
		}
		obj, err := pagemodel.ParseObjectBytes(e.Bytes)
		if err != nil {
			return err
		}
		hash, err := obj.Hash()
		if err != nil || hash != e.Hash {
			return ErrInvalid
		}
		expected := pagemodel.ObjectContext{Space: key.space, Page: page, Epoch: "1", Kind: "update", Namespace: "content", AuthorDevice: e.Stream.ID, MembershipRevision: a.Citation().Revision, StreamSeq: strconv.FormatUint(e.Sequence, 10), PrevHash: e.Previous}
		if _, err = obj.OpenObject(expected, secret, cert.SigningKey); err != nil {
			return err
		}
		if _, err = s.appendIn(ctx, tx, e, true); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (k *Keyring) SealBaseline(c pagemodel.ObjectContext, secret [32]byte, body []byte) (*pagemodel.ObjectEnvelope, error) {
	if k.closed || c.Space != k.space {
		return nil, ErrInvalid
	}
	return pagemodel.SealBaseline(k.seed, secret, c, body)
}

type EpochChange struct {
	Secret   [32]byte
	Baseline *pagemodel.ObjectEnvelope
}

// Transition commits a change of a page's policy. The publications with it, to
// other pages, are committed in the same transaction: all of it or nothing.
func (s *Store) Transition(ctx context.Context, key *Keyring, base *PageSnapshot, statement *pagemodel.StatementEnvelope, epoch *EpochChange, operation string, by *DeleteActor, with ...Joint) ([]byte, error) {
	return s.transition(ctx, key, base, statement, epoch, operation, by, agentKept, nil, with...)
}

// transition asks may, if it is given, before anything changes. mark says who
// archived the page or brought it back; other statements leave no mark.
func (s *Store) transition(ctx context.Context, key *Keyring, base *PageSnapshot, statement *pagemodel.StatementEnvelope, epoch *EpochChange, operation string, by *DeleteActor, mark string, may func(*sql.Tx, *pagemodel.Authority) error, with ...Joint) ([]byte, error) {
	if !pagemodel.ValidGeneratedID(operation) {
		return nil, ErrInvalid
	}
	digest, err := statement.TransitionDigest(key.space, operation, base.Authority.Head.Revision, base.Authority.Page)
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
	for _, p := range with {
		if err = s.publishNew(ctx, tx, key, p); err != nil {
			return nil, err
		}
	}
	page := base.Authority.Page
	current, err := snapshot(ctx, tx, key, page)
	if err != nil {
		return nil, err
	}
	if !current.same(base) || !reflect.DeepEqual(current.Revoked, base.Revoked) {
		return nil, ErrConflict
	}
	if may != nil {
		if err = may(tx, current.Authority); err != nil {
			return nil, err
		}
	}
	outcome, err := s.applyTransition(ctx, tx, key, current, statement, epoch, by, mark)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO owner_operations(id,digest,outcome) VALUES (?,?,?)", operation, digest[:], outcome); err != nil {
		return nil, err
	}
	return outcome, tx.Commit()
}

func (s *Store) applyTransition(ctx context.Context, tx *sql.Tx, key *Keyring, current *PageSnapshot, statement *pagemodel.StatementEnvelope, epoch *EpochChange, by *DeleteActor, mark string) ([]byte, error) {
	page := current.Authority.Page
	v, err := appendStatement(ctx, tx, key, &current.Authority.Head, statement)
	if err != nil {
		return nil, err
	}
	policy := current.Authority.Policy
	if policy.Deleted {
		return nil, ErrInvalid
	}
	if policy.Archived {
		switch v.Header.Operation {
		case "page.unarchive", "page.delete", "retention.set":
		default:
			return nil, ErrInvalid
		}
	}
	switch v.Header.Operation {
	case "page.archive", "page.delete":
		unwritten, err := isUnwritten(ctx, tx, page)
		if err != nil {
			return nil, err
		}
		if unwritten && v.Header.Operation == "page.archive" {
			return nil, ErrConflict // an archived page could not take it any more
		}
		if unwritten {
			if err = setUnwritten(ctx, tx, page, false); err != nil {
				return nil, err
			}
		}
	}
	statementJSON, err := statement.JSON()
	if err != nil {
		return nil, err
	}
	statements := []json.RawMessage{statementJSON}
	wrapLists := [][]json.RawMessage{}
	switch payload := v.Payload.(type) {
	case pagemodel.StatementEpochAdvance:
		n, ok := pagemodel.Decimal(payload.Epoch, false)
		if !ok || n != current.Authority.Policy.Epoch+1 || epoch == nil || epoch.Baseline == nil || payload.PageID != page {
			return nil, ErrInvalid
		}
		if len(payload.Cuts) != len(current.Cuts) {
			return nil, ErrConflict
		}
		for i, cut := range current.Cuts {
			raw, err := cut.Encode()
			if err != nil || b64(raw) != payload.Cuts[i].Cut || payload.Cuts[i].Epoch != strconv.FormatUint(current.Authority.Policy.Epoch, 10) {
				return nil, ErrConflict
			}
			if cut.CheckpointHash == nil {
				continue
			}
			seq, _ := pagemodel.Decimal(cut.CheckpointSeq, false)
			result, err := tx.ExecContext(ctx, "UPDATE checkpoints SET pinned=1 WHERE page=? AND epoch=? AND stream=? AND namespace=? AND seq=? AND hash=? AND payload IS NOT NULL", page, payload.Cuts[i].Epoch, cut.StreamID, cut.Namespace, sequence(seq), cut.CheckpointHash[:])
			if err != nil {
				return nil, err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return nil, ErrConflict
			}
		}
		hash, err := epoch.Baseline.Hash()
		if err != nil || payload.Baseline.ObjectEnvelopeHash != b64(hash[:]) {
			return nil, ErrInvalid
		}
		desc, err := json.Marshal(payload.Baseline)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE pages SET epoch=? WHERE page=?", payload.Epoch, page); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO epoch_secrets VALUES(?,?,?)", page, sequence(n), epoch.Secret[:]); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO baselines VALUES(?,?,?,?)", page, sequence(n), desc, epoch.Baseline.Bytes()); err != nil {
			return nil, err
		}
		var list []json.RawMessage
		for _, wrap := range payload.Wraps {
			h, err := wrap.Header()
			if err != nil {
				return nil, err
			}
			raw, err := wrap.JSON()
			if err != nil {
				return nil, err
			}
			list = append(list, raw)
			if _, err = tx.ExecContext(ctx, "INSERT INTO wraps VALUES(?,?,?,?,?,?)", page, sequence(n), h.RecipientKind, h.RecipientID, sequence(v.Head.Revision), raw); err != nil {
				return nil, err
			}
		}
		if len(list) > 0 {
			wrapLists = append(wrapLists, list)
		}
		if current.Authority.Policy.Public {
			share, err := shareStatement(ctx, tx, key, page, "public", n, current.Authority.Policy.CurrentHistory, &v.Head)
			if err != nil {
				return nil, err
			}
			if _, err = appendStatement(ctx, tx, key, &v.Head, share); err != nil {
				return nil, err
			}
			wire, err := share.JSON()
			if err != nil {
				return nil, err
			}
			statements = append(statements, wire)
		}
	case pagemodel.StatementPage:
		if payload.PageID != page {
			return nil, ErrInvalid
		}
		switch v.Header.Operation {
		case "page.delete":
			if by == nil {
				return nil, ErrInvalid
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO page_deletions(page,revision,at_ms,actor_kind,actor) VALUES(?,?,?,?,?)", page, v.Head.Revision, s.now().UnixMilli(), by.Kind, by.ID); err != nil {
				return nil, err
			}
			// A page's items are itself and its to-dos, page:block. A semicolon follows the colon.
			if _, err = tx.ExecContext(ctx, "DELETE FROM work_observed WHERE item=?1 OR item>?1||':' AND item<?1||';'", page); err != nil {
				return nil, err
			}
			fallthrough
		case "page.archive":
			if _, err = tx.ExecContext(ctx, "DELETE FROM page_pins WHERE page=?", page); err != nil {
				return nil, err
			}
		case "page.unarchive":
			if !policy.Archived {
				return nil, ErrInvalid
			}
			if err = s.touchActivity(ctx, tx, page, Own); err != nil {
				return nil, err
			}
		}
		if v.Header.Operation != "page.delete" {
			if err = setAgentMark(ctx, tx, page, mark); err != nil {
				return nil, err
			}
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM page_titles WHERE page=?", page); err != nil {
			return nil, err
		}
	case pagemodel.StatementRetention:
		if payload.PageID != page {
			return nil, ErrInvalid
		}
	case pagemodel.StatementPageHistory:
		if payload.PageID != page {
			return nil, ErrInvalid
		}
	case pagemodel.StatementPageShare:
		if payload.PageID != page {
			return nil, ErrInvalid
		}
	default:
		return nil, ErrInvalid
	}
	_, err = readLog(ctx, tx, key, page)
	if err != nil {
		return nil, err
	}
	if err = s.capacity(ctx, tx, page, 0, 0); err != nil {
		return nil, err
	}
	outcome, err := json.Marshal(map[string]any{"statements": statements, "wrapLists": wrapLists})
	if err != nil {
		return nil, err
	}
	return outcome, nil
}

func shareStatement(ctx context.Context, tx *sql.Tx, key *Keyring, page, mode string, epoch uint64, current bool, head *pagemodel.StatementHead) (*pagemodel.StatementEnvelope, error) {
	keys := []pagemodel.StatementPublishedKey{}
	if mode == "public" {
		limit := 64
		if current {
			limit = 1
		}
		rows, err := tx.QueryContext(ctx, "SELECT epoch,secret FROM epoch_secrets WHERE page=? AND epoch<=? ORDER BY epoch DESC LIMIT ?", page, sequence(epoch), limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var seq string
			var raw []byte
			if err = rows.Scan(&seq, &raw); err != nil {
				return nil, err
			}
			n, err := strconv.ParseUint(seq, 10, 64)
			if err != nil || len(raw) != 32 {
				return nil, ErrInvalid
			}
			keys = append(keys, pagemodel.StatementPublishedKey{Epoch: strconv.FormatUint(n, 10), Key: b64(raw)})
			clear(raw)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
		slices.Reverse(keys)
	}
	payload, err := json.Marshal(map[string]any{"pageId": page, "epoch": strconv.FormatUint(epoch, 10), "mode": mode, "publishedKeys": keys})
	if err != nil {
		return nil, err
	}
	return key.SignStatement(head, "page.share", payload)
}

// ChangeShare derives public keys from retained epochs, never caller input.
// ChangeShare sets a page's sharing mode in one owner transaction. Going
// public or narrowing advances the page's epoch, as the native owner does.
// Narrowing first ends every live link that reads the page, in a transaction of
// its own; the other pages those links reach change their keys when written.
// rotate signs one page's epoch advance and commits it.
func (s *Store) ChangeShare(ctx context.Context, key *Keyring, base *PageSnapshot, operation, mode string, rotate func(*PageSnapshot, CommitRotation) error) ([]byte, error) {
	a := base.Authority
	if !a.Policy.Writable() || !pagemodel.ValidGeneratedID(operation) {
		return nil, ErrInvalid
	}
	narrowing := a.Policy.Link && !a.Policy.Public && mode == "private" || a.Policy.Public && mode != "public"
	if narrowing {
		if err := s.endPageLinks(ctx, key, base); err != nil {
			return nil, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	statement, err := shareStatement(ctx, tx, key, a.Page, mode, a.Policy.Epoch, a.Policy.CurrentHistory, &a.Head)
	if err != nil {
		return nil, err
	}
	digest, err := statement.TransitionDigest(key.space, operation, a.Head.Revision, a.Page)
	if err != nil {
		return nil, err
	}
	if saved, err := recordedTransition(ctx, tx, operation, digest); err != nil || saved != nil {
		return saved, err
	}
	current, err := snapshot(ctx, tx, key, a.Page)
	if err != nil {
		return nil, err
	}
	if !current.same(base) {
		return nil, ErrConflict
	}
	shared, err := s.applyTransition(ctx, tx, key, current, statement, nil, nil, "")
	if err != nil {
		return nil, err
	}
	var applied struct {
		Statements []json.RawMessage `json:"statements"`
		WrapLists  [][]json.RawMessage
	}
	if json.Unmarshal(shared, &applied) != nil {
		return nil, ErrInvalid
	}
	statements, wrapLists := applied.Statements, applied.WrapLists
	if narrowing {
		links, err := unsignedPageLinks(ctx, tx, key, a.Page)
		if err != nil {
			return nil, err
		}
		for _, link := range links {
			signed, _, err := s.signEnd(ctx, tx, key, Ended{"link", link}, statements)
			if errors.Is(err, ErrCapacity) {
				continue // it is stopped, and its statement follows
			}
			if err != nil {
				return nil, err
			}
			statements = signed
		}
	}
	if mode == "public" || narrowing {
		if statements, wrapLists, err = s.rotateIn(ctx, tx, key, []string{a.Page}, rotate, statements, wrapLists); err != nil {
			return nil, err
		}
	}
	outcome := shared
	if len(statements) != len(applied.Statements) {
		if outcome, err = json.Marshal(map[string]any{"statements": statements, "wrapLists": wrapLists}); err != nil {
			return nil, err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO owner_operations(id,digest,outcome) VALUES (?,?,?)", operation, digest[:], outcome); err != nil {
		return nil, err
	}
	return outcome, tx.Commit()
}

// endPageLinks ends every live link that reads the page.
func (s *Store) endPageLinks(ctx context.Context, key *Keyring, base *PageSnapshot) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	page := base.Authority.Page
	current, err := snapshot(ctx, tx, key, page)
	if err != nil {
		return err
	}
	if !current.same(base) {
		return nil // the change itself says why it is refused, or repeats its receipt
	}
	links, err := unsignedPageLinks(ctx, tx, key, page)
	if err != nil {
		return err
	}
	for _, link := range links {
		if err = endLink(ctx, tx, link); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// unsignedPageLinks lists the links that read a page as the signed log has
// them, in ID order, also those that have ended here already.
func unsignedPageLinks(ctx context.Context, tx *sql.Tx, key *Keyring, page string) ([]string, error) {
	space, err := signedLog(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	ids, err := catalogNames(ctx, tx, "SELECT id FROM recipients WHERE kind='link' ORDER BY id")
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ids, func(id string) bool {
		grant, ok := space.Principal("link", id)
		return !ok || grant.Revoked || !slices.Contains(grant.Pages, page)
	}), nil
}

func recordedTransition(ctx context.Context, tx *sql.Tx, operation string, digest [32]byte) ([]byte, error) {
	var saved []byte
	var matches bool
	err := tx.QueryRowContext(ctx, "SELECT outcome,digest=? AND publication_kind IS NULL FROM owner_operations WHERE id=?", digest[:], operation).Scan(&saved, &matches)
	if err == nil {
		if !matches {
			return nil, ErrConflict
		}
		return saved, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return nil, err
}

// RecordedTransition never submits a stale request. It returns only an
// existing receipt with the caller's exact transition digest.
func (s *Store) RecordedTransition(ctx context.Context, operation string, digest [32]byte) ([]byte, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return recordedTransition(ctx, tx, operation, digest)
}

// RecordedPolicy checks the original signed selection. A public share
// contains published epoch keys that cannot be rebuilt from today's page.
func (s *Store) RecordedPolicy(ctx context.Context, key *Keyring, operation string, expected uint64, page, action, mode string) ([]byte, error) {
	var raw, digest []byte
	err := s.db.QueryRowContext(ctx, "SELECT outcome,digest FROM owner_operations WHERE id=? AND publication_kind IS NULL", operation).Scan(&raw, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrConflict
	}
	if err != nil {
		return nil, err
	}
	var receipt struct{ Statements []json.RawMessage }
	if json.Unmarshal(raw, &receipt) != nil || len(receipt.Statements) == 0 {
		return nil, ErrConflict
	}
	stmt, err := pagemodel.ParseStatementJSON(receipt.Statements[0])
	if err != nil || !stmt.MatchesPolicy(page, action, mode) {
		return nil, ErrConflict
	}
	want, err := stmt.TransitionDigest(key.space, operation, expected, page)
	if err != nil || !slices.Equal(want[:], digest) {
		return nil, ErrConflict
	}
	return raw, nil
}
