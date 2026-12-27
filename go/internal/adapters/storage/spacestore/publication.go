package colabstore

import (
	"bytes"
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"strconv"
)

type JobKey struct {
	OperationID   string `json:"operationId"`
	JobDigest     string `json:"jobDigest"`
	SpaceID       string `json:"spaceId"`
	PageID        string `json:"pageId"`
	OriginalEpoch string `json:"originalEpoch"`
	StreamID      string `json:"streamId"`
}
type Position struct {
	Seq  string `json:"seq"`
	Hash string `json:"envelopeHash"`
}
type Outcome struct {
	Status   string                     `json:"status"`
	Key      JobKey                     `json:"key"`
	Count    int                        `json:"count,omitzero"`
	Position *Position                  `json:"finalPosition,omitzero"`
	Revision string                     `json:"committedRevision,omitzero"`
	Evidence *colabmodel.NativeEvidence `json:"nativeEvidence,omitzero"`
	Code     string                     `json:"code,omitzero"`
	// Reclaimed is when the owner discarded the page's content history to
	// admit this write.
	Reclaimed uint64 `json:"historyReclaimedAtMs,omitzero"`
	// Batch is set when the publication lists the pages of one batch request.
	Batch *Batch `json:"batch,omitzero"`
}

// Batch is the request a batch publication answers: how many pages it asked
// for, and the digest of what it asked.
type Batch struct {
	Pages  int    `json:"pages"`
	Digest string `json:"digest"`
}

func publicationKey(m colabmodel.Manifest) (JobKey, error) {
	digest, err := m.Digest()
	return JobKey{m.OperationID, digest, m.SpaceID, m.PageID, m.Epoch, m.StreamID}, err
}

func lookup(ctx context.Context, tx *sql.Tx, key JobKey) ([]byte, error) {
	var raw, digest []byte
	var space, page, epoch, stream sql.NullString
	err := tx.QueryRowContext(ctx, "SELECT outcome,digest,space,page,original_epoch,original_stream FROM owner_operations WHERE id=?", key.OperationID).Scan(&raw, &digest, &space, &page, &epoch, &stream)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if b64(digest) != key.JobDigest || space.String != key.SpaceID || page.String != key.PageID || epoch.String != key.OriginalEpoch || stream.String != key.StreamID {
		return nil, ErrConflict
	}
	var out Outcome
	if len(raw) > 65536 || json.Unmarshal(raw, &out, json.RejectUnknownMembers(true)) != nil || out.Key != key || out.Status != "committed" && out.Status != "rejected" {
		return nil, ErrInvalid
	}
	return raw, nil
}
func (s *Store) admitJob(ctx context.Context, tx *sql.Tx, ring *Keyring, m colabmodel.Manifest) (*PageSnapshot, colabmodel.Certificate, JobKey, []byte, error) {
	key, err := publicationKey(m)
	if err != nil || key.SpaceID != ring.space {
		return nil, colabmodel.Certificate{}, key, nil, ErrInvalid
	}
	p, err := snapshot(ctx, tx, ring, m.PageID)
	if err != nil {
		return nil, colabmodel.Certificate{}, key, nil, err
	}
	now := uint64(s.now().UnixMilli())
	cert, err := p.Authority.Writer(p.Devices[m.StreamID], m.StreamID, m.Kind, p.Authority.Head.Revision, &now)
	if err != nil {
		return nil, cert, key, nil, err
	}
	if p.Revoked[m.StreamID] {
		return nil, cert, key, nil, ErrInvalid
	}
	raw, err := lookup(ctx, tx, key)
	return p, cert, key, raw, err
}
func (s *Store) PublicationStatus(ctx context.Context, ring *Keyring, m colabmodel.Manifest) ([]byte, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, _, key, raw, err := s.admitJob(ctx, tx, ring, m)
	if err != nil || raw != nil {
		return raw, err
	}
	return json.Marshal(Outcome{Status: "unknown", Key: key})
}

// JobUpdates opens a signed job's packet as the stream updates it appends, so
// a caller that committed it can announce them without reading the page again.
func JobUpdates(job colabmodel.SignedJob, packet []byte, writer *colabmodel.CertificateChain) ([]Envelope, error) {
	cert, err := writer.Certificate()
	if err != nil {
		return nil, err
	}
	objects, err := job.Verify(packet, cert.SigningKey[:])
	if err != nil {
		return nil, err
	}
	return jobEnvelopes(job.Manifest, objects)
}

func jobEnvelopes(m colabmodel.Manifest, objects []*colabmodel.ObjectEnvelope) ([]Envelope, error) {
	epoch, _ := colabmodel.Decimal(m.Epoch, false)
	stream := Stream{m.PageID, m.StreamID, epoch}
	out := make([]Envelope, len(objects))
	for i, obj := range objects {
		h, err := obj.Header()
		if err != nil {
			return nil, err
		}
		hash, err := obj.Hash()
		if err != nil {
			return nil, err
		}
		seq, _ := colabmodel.Decimal(h.Context.StreamSeq, false)
		out[i] = Envelope{stream, Namespace(m.Kind), seq, hash, h.Context.PrevHash, obj.Bytes()}
	}
	return out, nil
}

// Publish accepts the batch checked by the page owner outside SQLite. It
// reauthenticates the exact bytes and rechecks all preparation fences.
func (s *Store) Publish(ctx context.Context, ring *Keyring, base *PageSnapshot, job colabmodel.SignedJob, packet []byte) ([]byte, Accepted, error) {
	return s.publish(ctx, ring, base, job, packet, publication{})
}

// PublishBatch is Publish for the update that lists a batch's pages. It keeps
// the request with the outcome, in the transaction that commits the update.
func (s *Store) PublishBatch(ctx context.Context, ring *Keyring, base *PageSnapshot, job colabmodel.SignedJob, packet []byte, batch Batch) ([]byte, Accepted, error) {
	return s.publish(ctx, ring, base, job, packet, publication{batch: &batch})
}

// PublishPurge is Publish for a removal of deleted content: it refuses with
// ErrConflict unless the page still qualifies for collection.
func (s *Store) PublishPurge(ctx context.Context, ring *Keyring, base *PageSnapshot, job colabmodel.SignedJob, packet []byte) ([]byte, Accepted, error) {
	return s.publish(ctx, ring, base, job, packet, publication{collect: true})
}

// PublishWriteBack is Publish for what the page store held before this store
// did. last ends the page's mark, in the same transaction: nothing newer is
// only there. It returns the page's content revision with the outcome.
func (s *Store) PublishWriteBack(ctx context.Context, ring *Keyring, base *PageSnapshot, job colabmodel.SignedJob, packet []byte, last bool) ([]byte, string, error) {
	back := writeBack{last: last}
	raw, _, err := s.publish(ctx, ring, base, job, packet, publication{back: &back})
	return raw, back.content, err
}

type writeBack struct {
	last    bool
	content string
}

// publication says what a publish does beside appending its updates.
type publication struct {
	collect bool
	batch   *Batch
	back    *writeBack
}

func (s *Store) publish(ctx context.Context, ring *Keyring, base *PageSnapshot, job colabmodel.SignedJob, packet []byte, as publication) ([]byte, Accepted, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	raw, accepted, err := s.publishIn(ctx, tx, ring, base, job, packet, as)
	if err != nil || accepted == Replay {
		return raw, accepted, err
	}
	if err = tx.Commit(); err != nil {
		return nil, 0, err
	}
	return raw, accepted, nil
}

// Joint is one of the publications that PublishTogether commits.
type Joint struct {
	Base   *PageSnapshot
	Job    colabmodel.SignedJob
	Packet []byte
	// EndsTopic takes the page out of the topics' pages in the same transaction.
	EndsTopic bool
}

// PublishTogether commits publications to several pages, all of them or none. Of
// a request that was committed before it returns those outcomes again. Unlike
// Publish it keeps no refusal: the first one comes back alone and nothing changed.
func (s *Store) PublishTogether(ctx context.Context, ring *Keyring, all []Joint) ([][]byte, Accepted, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	raws, before := make([][]byte, 0, len(all)), 0
	for _, p := range all {
		raw, accepted, err := s.publishIn(ctx, tx, ring, p.Base, p.Job, p.Packet, publication{})
		if err != nil {
			return nil, 0, err
		}
		var out Outcome
		if err = json.Unmarshal(raw, &out); err != nil {
			return nil, 0, err
		}
		if out.Status != "committed" {
			return [][]byte{raw}, accepted, nil
		}
		if p.EndsTopic {
			if _, err = tx.ExecContext(ctx, "DELETE FROM topic_pages WHERE page=?", p.Job.Manifest.PageID); err != nil {
				return nil, 0, err
			}
		}
		if accepted == Replay {
			before++
		}
		raws = append(raws, raw)
	}
	switch before {
	case len(all):
		return raws, Replay, nil
	case 0:
		return raws, New, tx.Commit()
	}
	return nil, 0, ErrConflict
}

// publishNew publishes in a transaction that the caller commits, and takes
// neither a refusal nor a publication from before.
func (s *Store) publishNew(ctx context.Context, tx *sql.Tx, ring *Keyring, p Joint) error {
	raw, accepted, err := s.publishIn(ctx, tx, ring, p.Base, p.Job, p.Packet, publication{})
	if err != nil {
		return err
	}
	var out Outcome
	if err = json.Unmarshal(raw, &out); err != nil {
		return err
	}
	switch {
	case out.Code == "COLAB_CAPACITY":
		return ErrCapacity
	case out.Status != "committed" || accepted == Replay:
		return ErrConflict
	}
	return nil
}

// publishIn is publish in a transaction that the caller commits.
func (s *Store) publishIn(ctx context.Context, tx *sql.Tx, ring *Keyring, base *PageSnapshot, job colabmodel.SignedJob, packet []byte, as publication) ([]byte, Accepted, error) {
	m := job.Manifest
	current, cert, key, saved, err := s.admitJob(ctx, tx, ring, m)
	if err != nil {
		return nil, 0, err
	}
	objects, err := job.Verify(packet, cert.SigningKey[:])
	if err != nil {
		return nil, 0, err
	}
	updates, err := jobEnvelopes(m, objects)
	if err != nil {
		return nil, 0, err
	}
	if saved != nil {
		return saved, Replay, nil
	}
	if as.collect {
		if err = fenceCollection(ctx, tx, current, base); err != nil {
			return nil, 0, err
		}
	}
	unwritten, err := isUnwritten(ctx, tx, m.PageID)
	if err != nil {
		return nil, 0, err
	}
	if as.back != nil {
		if !unwritten {
			return nil, 0, ErrConflict
		}
		if err = setUnwritten(ctx, tx, m.PageID, false); err != nil {
			return nil, 0, err
		}
	}
	out := Outcome{Key: key, Status: "rejected"}
	charge := len(key.OperationID) + 32 + len("content") + len(key.SpaceID) + len(key.PageID) + len(key.OriginalEpoch) + len(key.StreamID)
	if _, err = tx.ExecContext(ctx, "SAVEPOINT publication"); err != nil {
		return nil, 0, err
	}
	switch {
	case !current.Authority.Policy.Writable():
		out.Code = "COLAB_PAGE_INACTIVE"
	case unwritten && as.back == nil && m.Kind == string(Content), !current.same(base) || current.Revision != m.BaseRevision || current.Authority.Citation() != m.Head || strconv.FormatUint(current.Authority.Policy.Epoch, 10) != m.Epoch:
		out.Code = "COLAB_STALE_BASE"
	default:
		err = s.capacity(ctx, tx, m.PageID, charge+65536+len(packet), len(objects)+1)
		for _, e := range updates {
			if err != nil {
				break
			}
			var result Accepted
			result, err = s.appendIn(ctx, tx, e, true)
			if err == nil && result != New {
				err = ErrGap
			}
		}
		switch {
		case errors.Is(err, ErrCapacity):
			out.Code = "COLAB_CAPACITY"
		case errors.Is(err, ErrGap), errors.Is(err, ErrConflict):
			out.Code = "COLAB_STREAM_GAP"
		case err != nil:
			return nil, 0, err
		default:
			revision, err := currentRevision(ctx, tx, current.Authority)
			if err != nil {
				return nil, 0, err
			}
			last := m.Entries[len(m.Entries)-1]
			out = Outcome{Status: "committed", Key: key, Count: len(objects), Position: &Position{last.Seq, last.EnvelopeHash}, Revision: revision, Evidence: m.Evidence}
		}
	}
	if out.Status == "rejected" {
		if _, err = tx.ExecContext(ctx, "ROLLBACK TO publication"); err != nil {
			return nil, 0, err
		}
	}
	if as.back != nil {
		if out.Status == "rejected" || !as.back.last {
			if err = setUnwritten(ctx, tx, m.PageID, true); err != nil {
				return nil, 0, err
			}
		}
		if as.back.content, err = contentRevision(ctx, tx, current.Authority); err != nil && out.Status != "rejected" {
			return nil, 0, err
		}
	}
	out.Batch = as.batch
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, 0, err
	}
	if err = s.capacity(ctx, tx, m.PageID, charge+len(raw), 1); err != nil {
		return nil, 0, err
	}
	digest, _ := colabmodel.Binary(key.JobDigest, 32)
	if _, err = tx.ExecContext(ctx, `INSERT INTO owner_operations(id,digest,outcome,publication_kind,space,page,original_epoch,original_stream) VALUES (?,?,?,'content',?,?,?,?)`, m.OperationID, digest, raw, m.SpaceID, m.PageID, m.Epoch, m.StreamID); err != nil {
		return nil, 0, err
	}
	return bytes.Clone(raw), New, nil
}
