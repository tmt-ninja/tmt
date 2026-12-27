package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ReadLocal opens an existing store without creating or upgrading any state.
func ReadLocal(ctx context.Context, root, exe string, read func(*page.Owner) error) error {
	return readLocal(ctx, root, exe, "", read)
}

type decodeTime struct{}

// WithDecodeTime gives each decode of a local read under ctx this long. It is
// for a test whose decoder does more than decode.
func WithDecodeTime(ctx context.Context, limit time.Duration) context.Context {
	return context.WithValue(ctx, decodeTime{}, limit)
}

// readLocal names the page that the caller is about to write, if any.
func readLocal(ctx context.Context, root, exe, about string, read func(*page.Owner) error) error {
	key, err := colabstore.ReadKeyring(root)
	if err != nil {
		return err
	}
	defer key.Close()
	dec, err := colabdecoder.NewOwner(exe)
	if err != nil {
		return err
	}
	if limit, ok := ctx.Value(decodeTime{}).(time.Duration); ok {
		if err = dec.SetDeadline(limit); err != nil {
			return err
		}
	}
	db, err := colabstore.Read(ctx, root)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = db.RequireCurrentSchema(ctx); err != nil {
		return err
	}
	if unwritten, err := db.Unwritten(ctx); err != nil {
		return err
	} else if len(unwritten) > 0 {
		// Newest text is in the page store only. What comes after this is as new
		// to this command as any later edit.
		if err = settleLocal(ctx, root, exe, about); err != nil {
			return err
		}
	} else if about != "" {
		// The serve gives the page its new key before this command reads it.
		if due, err := db.KeyDue(ctx, about); err != nil {
			return err
		} else if due {
			if err = settleLocal(ctx, root, exe, about); err != nil {
				return err
			}
		}
	}
	return read(&page.Owner{Key: key, Store: db, Decoder: dec, Room: func(ctx context.Context, id string) error {
		_, err := Compact(ctx, root, exe, id)
		return err
	}})
}

// WriteWait bounds how long a command waits for others that write at the same
// moment.
const WriteWait = 20 * time.Second

// openToWrite opens the space for one command. It returns ErrAlreadyServing
// when a serve answers, which then does the write. Without a serve another
// command holds the space for a moment only, so this one waits for it.
func openToWrite(ctx context.Context, root, exe string) (*Server, error) {
	for start := time.Now(); ; {
		s, err := openOwner(ctx, root, exe, false)
		if !errors.Is(err, colabstore.ErrAlreadyServing) || time.Since(start) > WriteWait {
			return s, err
		}
		if Answers(root) {
			return nil, err
		}
		if e := Pause(ctx); e != nil {
			return nil, e
		}
	}
}

// Answers reports whether a serve listens for this space's commands.
func Answers(root string) bool {
	conn, err := net.DialTimeout("unix", filepath.Join(root, "colab", "door.sock"), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// Pause is a short wait before a command tries again. It differs each time, so
// commands that met once do not meet again.
func Pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(20*time.Millisecond + rand.N(100*time.Millisecond)):
		return nil
	}
}

// Manage selects the writer once. In particular an uncertain IPC outcome
// never triggers a second submission under the local lock.
func Manage(ctx context.Context, root, exe string, m Management) (string, []byte, error) {
	return ManageWithAssets(ctx, root, exe, m, nil)
}

// ManageWithAssets supplies packaged templates only to the offline owner.
// A running server admits creations against its own embedded assets.
func ManageWithAssets(ctx context.Context, root, exe string, m Management, tree fs.FS) (string, []byte, error) {
	s, err := openToWrite(ctx, root, exe)
	if s != nil && tree != nil {
		s.app = &App{embedded: tree}
	}
	if err != nil && !errors.Is(err, colabstore.ErrAlreadyServing) {
		return "", nil, err
	}
	var replay []byte
	prepare := func(o *page.Owner) error {
		catalog, e := o.Store.Catalog(ctx, o.Key)
		if e != nil {
			return e
		}
		// An audience confirmation is bound to the space and revision the
		// caller inspected. Never refresh it onto a different policy.
		if m.Space != "" && m.Space != catalog.Space {
			return colabstore.ErrConflict
		}
		if m.Revision != "" && m.Revision != catalog.Revision {
			switch m.Operation {
			case "link.add", "link.remove", "page.share", "page.history":
				var err error
				replay, err = recordedShare(ctx, o, m)
				return err
			}
			if m.Operation != "page.archive" && m.Operation != "page.unarchive" && m.Operation != "page.delete" && m.Operation != "retention.set" {
				return colabstore.ErrConflict
			}
			expected, ok := colabmodel.Decimal(m.Revision, false)
			fields := object{"pageId": m.Page}
			if m.Operation == "retention.set" {
				raw, valid := colabmodel.Binary(m.Payload, 16<<10)
				if !valid {
					return colabstore.ErrConflict
				}
				value, err := colabmodel.DecodeStatementPayload(m.Operation, raw)
				retention, valid := value.(colabmodel.StatementRetention)
				if err != nil || !valid || retention.PageID != m.Page {
					return colabstore.ErrConflict
				}
				fields["days"] = retention.Days
			}
			payload, err := json.Marshal(fields)
			if err != nil || !ok || m.Payload != encode(payload) || (m.Actor != "" && m.Operation != "page.delete") {
				return colabstore.ErrConflict
			}
			digest, err := colabmodel.LocalTransitionDigest(m.Space, m.ID, expected, m.Page, m.Operation, payload)
			if err != nil {
				return err
			}
			saved, err := o.Store.RecordedTransition(ctx, m.ID, digest)
			if err != nil {
				return err
			}
			if saved == nil {
				return colabstore.ErrConflict
			}
			ack, err := transitionAck(m.ID, saved)
			if err != nil {
				return err
			}
			replay, err = json.Marshal(ack)
			return err
		}
		m.Space, m.Revision = catalog.Space, catalog.Revision
		return nil
	}
	if s != nil {
		defer s.release()
	}
	// Pins carry the inspected space and no membership revision. The
	// selected writer checks the space and pin limit at submission.
	if m.Operation != "page.pin" {
		if s != nil {
			err = prepare(s.owner)
		} else {
			err = ReadLocal(ctx, root, exe, prepare)
		}
		if err != nil {
			return "", nil, err
		}
	}
	if replay != nil && m.Operation == "page.delete" {
		// A repeated delete frees what the first could not reach.
		replay, err = withStorage(ctx, root, s, m.Page, replay)
	}
	if replay != nil {
		return m.Space, replay, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", nil, err
	}
	if s != nil {
		value, e := s.manage(ctx, raw, "")
		if e != nil {
			return "", nil, e
		}
		data, e := json.Marshal(value)
		return m.Space, data, e
	}
	code, data, err := Post(ctx, root, ManagementPath, raw)
	if err != nil {
		return "", nil, err
	}
	if code != 200 {
		var refusal struct{ Code string }
		if json.Unmarshal(data, &refusal) == nil {
			switch refusal.Code {
			case sharedCode:
				return "", nil, pageowner.ErrShared
			case topicCode:
				return "", nil, pageowner.ErrTopic
			case page.ErrArchived.Error():
				return "", nil, page.ErrArchived
			case errTopicLocked.code:
				return "", nil, errTopicLocked
			case spaceFull:
				return "", nil, colabstore.ErrSpaceFull
			case agentPageKept.code:
				return "", nil, colabstore.ErrAgentPageKept
			case "STOPPED":
				return "", nil, colabstore.ErrUnsigned
			case "CAPACITY":
				return "", nil, colabstore.ErrCapacity
			case "CONFLICT":
				return "", nil, colabstore.ErrConflict
			case "INVALID":
				return "", nil, colabstore.ErrInvalid
			case "UNAVAILABLE":
				return "", nil, ErrUnavailable
			}
		}
		return "", nil, colabstore.ErrDenied
	}
	return m.Space, data, nil
}

// ErrLinkRefused reports a sub-page link that would give a page a second
// parent, close a loop or join a conflicting hierarchy.
var ErrLinkRefused = errors.New("COLAB_LINK_REFUSED")

// Edit signs an admitted content edit in the caller through Publish.
func Edit(ctx context.Context, root, exe, id, operation string, change func(*page.View) (colabdecoder.ContentEdit, error)) (*colabstore.Outcome, error) {
	return EditAs(ctx, root, exe, id, operation, func() string { return "" }, change)
}

// EditAs also names the agent that makes the edit. agent is called once the
// edit is ready.
func EditAs(ctx context.Context, root, exe, id, operation string, agent func() string, change func(*page.View) (colabdecoder.ContentEdit, error)) (*colabstore.Outcome, error) {
	return Publish(ctx, root, exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		edit, e := change(v)
		if e != nil {
			return nil, e
		}
		if edit.Structured != nil {
			// A local attach meets the same link admission as a served one.
			if edit.Structured["kind"] == "work" && edit.Structured["action"] == "subpage.attach" {
				child, _ := edit.Structured["body"].(object)["pageId"].(string)
				ok, e := CanAttach(ctx, o, id, child, false)
				if e != nil {
					return nil, e
				}
				if !ok {
					return nil, ErrLinkRefused
				}
			}
			attribute(edit.Structured, w.ID)
		}
		p, e := o.PrepareContent(ctx, v, w, operation, edit)
		if p != nil {
			p.Agent = agent()
		}
		return p, e
	})
}

// Publish signs an admitted snapshot in the caller. A live owner rechecks the
// snapshot and signature before publication, then broadcasts the commit. A nil
// publication leaves the page unchanged.
func Publish(ctx context.Context, root, exe, id string, freeze func(*page.Owner, *page.View, page.Writer) (*page.Publication, error)) (*colabstore.Outcome, error) {
	s, err := openToWrite(ctx, root, exe)
	if err != nil && !errors.Is(err, colabstore.ErrAlreadyServing) {
		return nil, err
	}
	var publication *page.Publication
	var out colabstore.Outcome
	prepare := func(o *page.Owner) error {
		read := o.Read
		if s != nil {
			read = o.ReadToWrite // a serve does this before it answers the caller
		}
		v, e := read(ctx, id)
		if e != nil {
			return e
		}
		var w page.Writer
		w.ID, w.Seed, e = o.Store.LocalWriter(ctx, o.Key)
		if e != nil {
			return e
		}
		defer clear(w.Seed[:])
		publication, e = freeze(o, v, w)
		if errors.Is(e, colabmodel.ErrInvalid) && v.Archived() {
			return page.ErrArchived
		}
		if e == nil && publication == nil {
			out.Status = "unchanged"
			out.Revision = v.Revision
		}
		return e
	}
	if s != nil {
		defer s.release()
	}
	run := func() error {
		if s != nil {
			return prepare(s.owner)
		}
		return readLocal(ctx, root, exe, id, prepare)
	}
	// A write past the page's compressed limit discards the content history
	// behind the current page, as the native owner does, and is prepared
	// once more. A full recent tail, or a page that must keep its history,
	// stays a refusal.
	err = run()
	if errors.Is(err, page.ErrCompressedCapacity) {
		var report HistoryRecovery
		if s != nil {
			report, err = s.reclaim(ctx, id)
		} else {
			report, err = Reclaim(ctx, root, exe, id)
		}
		if errors.Is(err, page.ErrNoHistory) || errors.Is(err, page.ErrHistoryBlocked) {
			return nil, page.ErrCompressedCapacity
		}
		if err != nil {
			return nil, err
		}
		out.Reclaimed = report.At
		err = run()
	}
	if err != nil {
		return nil, err
	}
	if publication == nil {
		return &out, nil
	}
	var data []byte
	var combined string
	if s != nil {
		var accepted colabstore.Accepted
		data, accepted, err = s.owner.Commit(ctx, publication)
		if err == nil && accepted == colabstore.New {
			var written colabstore.Outcome
			if json.Unmarshal(data, &written) == nil {
				combined = s.combineTailsFrom(ctx, id, written.Revision)
			}
		}
	} else {
		raw, e := publication.LocalWrite()
		if e != nil {
			return nil, e
		}
		code, reply, e := Post(ctx, root, local+"page-publish", raw)
		if e == nil && code == 400 && publication.Agent != "" {
			// A serve from before the name refuses it, and has done nothing.
			publication.Agent = ""
			if raw, e = publication.LocalWrite(); e == nil {
				code, reply, e = Post(ctx, root, local+"page-publish", raw)
			}
		}
		if e != nil {
			return nil, e
		}
		var response struct {
			Outcome  json.RawMessage `json:"outcome"`
			Revision string          `json:"revision"`
		}
		if code == 409 && refusalCode(reply) == sharedCode {
			return nil, pageowner.ErrShared
		}
		if code == 409 && refusalCode(reply) == topicCode {
			return nil, pageowner.ErrTopic
		}
		if code != 200 || strict(reply, &response) != nil {
			return nil, ErrUnavailable
		}
		data, combined = response.Outcome, response.Revision
	}
	if err != nil {
		return nil, err
	}
	m := publication.Manifest()
	digest, err := m.Digest()
	if err != nil {
		return nil, err
	}
	expected := colabstore.JobKey{OperationID: m.OperationID, JobDigest: digest, SpaceID: m.SpaceID, PageID: m.PageID, OriginalEpoch: m.Epoch, StreamID: m.StreamID}
	reclaimed := out.Reclaimed
	if strict(data, &out) != nil || out.Key != expected {
		return nil, ErrUnavailable
	}
	if out.Code == "COLAB_STALE_BASE" {
		return nil, ErrStaleBase
	}
	if out.Status != "committed" {
		return nil, colabstore.ErrConflict
	}
	out.Reclaimed = reclaimed
	if combined != "" {
		out.Revision = combined // the page as it is now, for the next change
	}
	return &out, nil
}

// ErrStaleBase reports a write the page moved under between its preparation
// and its commit. Nothing was written; a write without a revision fence may
// be prepared again.
var ErrStaleBase = fmt.Errorf("%w: the page changed before this write committed", colabstore.ErrConflict)

func Compact(ctx context.Context, root, exe, id string) (object, error) {
	s, err := openOwner(ctx, root, exe, false)
	if errors.Is(err, colabstore.ErrAlreadyServing) {
		raw, err := json.Marshal(object{"version": 1, "page": id})
		if err != nil {
			return nil, err
		}
		code, data, err := Post(ctx, root, local+"page-compact", raw)
		if err != nil {
			return nil, err
		}
		var reply object
		if code != 200 || strict(data, &reply) != nil || reply["pageId"] != id {
			return nil, ErrUnavailable
		}
		return reply, nil
	}
	if err != nil {
		return nil, err
	}
	defer s.release()
	v, err := s.owner.ReadToWrite(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.compactPage(ctx, v)
}

// filesRemovePath asks the running owner to free a deleted page's file data.
const filesRemovePath = local + "page-files-remove"

// withStorage adds to a replayed delete what freeing its file data says.
func withStorage(ctx context.Context, root string, s *Server, page string, replay []byte) ([]byte, error) {
	var ack object
	if err := json.Unmarshal(replay, &ack); err != nil {
		return nil, err
	}
	ack["storage"] = "pending"
	if s == nil {
		raw, err := json.Marshal(object{"version": 1, "page": page})
		if err != nil {
			return nil, err
		}
		var reply struct {
			Storage string `json:"storage"`
		}
		if code, data, err := Post(ctx, root, filesRemovePath, raw); err == nil && code == 200 && strict(data, &reply) == nil && reply.Storage != "" {
			ack["storage"] = reply.Storage
		}
	}
	return json.Marshal(ack)
}

// An older sharing request can only read the original receipt, never
// refresh the audience confirmation or submit another write.
func recordedShare(ctx context.Context, o *page.Owner, m Management) ([]byte, error) {
	payload, ok := colabmodel.Binary(m.Payload, 64<<10)
	if !ok || m.Actor != "" {
		return nil, colabstore.ErrConflict
	}
	var saved []byte
	var err error
	switch m.Operation {
	case "link.add", "link.remove":
		remove, add, expected, e := linkSelection(m, payload)
		if e != nil {
			return nil, colabstore.ErrConflict
		}
		if add != nil {
			defer clear(add.Seed[:])
		}
		saved, err = o.Store.RecordedLink(ctx, o.Key, m.ID, expected, remove, add)
	default:
		var req struct {
			PageID string `json:"pageId"`
			Mode   string `json:"mode"`
		}
		expected, ok := colabmodel.Decimal(m.Revision, false)
		if !ok || strict(payload, &req) != nil || req.PageID != m.Page {
			return nil, colabstore.ErrConflict
		}
		saved, err = o.Store.RecordedPolicy(ctx, o.Key, m.ID, expected, m.Page, m.Operation, req.Mode)
	}
	if err != nil {
		return nil, err
	}
	if saved == nil {
		return nil, colabstore.ErrConflict
	}
	ack, err := managementAck(m.ID, json.RawMessage(saved))
	if err != nil {
		return nil, err
	}
	return json.Marshal(ack)
}

// ReadLinkSeed checks the opened file descriptor, never a path stat.
func ReadLinkSeed(stdin io.Reader, path string) ([]byte, error) {
	const limit = 16 << 10
	var raw []byte
	var err error
	if path == "-" {
		if f, ok := stdin.(*os.File); ok {
			raw, err = process.ReadInputStdin(f, limit)
		} else if stdin != nil {
			raw, err = io.ReadAll(io.LimitReader(stdin, limit+1))
		}
	} else {
		file, e := sys.OpenReadOnlyNoFollow(path)
		if e != nil {
			return nil, colabstore.ErrInvalid
		}
		defer file.Close()
		info, e := file.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !sys.FileOwnedByEffectiveUser(info) {
			return nil, errors.New("Seed input must be an owned regular 0600 file.")
		}
		raw, err = io.ReadAll(io.LimitReader(file, limit+1))
	}
	if err != nil || len(raw) > limit {
		clear(raw)
		return nil, colabstore.ErrInvalid
	}
	return raw, nil
}
