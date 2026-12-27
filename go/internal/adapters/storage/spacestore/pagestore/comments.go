package pagestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// The comments on the pages of a share service. A new one is one row, and one
// more for the thread it opens. The size is of the text.
const commentSchema = `
CREATE TABLE IF NOT EXISTS threads(page TEXT NOT NULL, id TEXT NOT NULL, writer TEXT NOT NULL, at INTEGER NOT NULL, value BLOB NOT NULL, PRIMARY KEY(page,id)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS comments(page TEXT NOT NULL, thread TEXT NOT NULL, number INTEGER NOT NULL, id TEXT NOT NULL, writer TEXT NOT NULL, revision INTEGER NOT NULL, at INTEGER NOT NULL, deleted INTEGER NOT NULL CHECK(deleted IN (0,1)), size INTEGER NOT NULL, value BLOB NOT NULL, PRIMARY KEY(page,thread,number)) STRICT, WITHOUT ROWID;`

type threadValue struct {
	Name string                 `json:"name"`
	At   pagerecord.BlockAnchor `json:"at"`
}

type commentValue struct {
	Name string `json:"name"`
	Body string `json:"body"`
}

func (h *handle) sealJSON(value any, at ...any) ([]byte, error) {
	raw, err := json.Marshal(value)
	return h.keys.seal(raw, at...), err
}

func (h *handle) openJSON(sealed []byte, into any, at ...any) error {
	raw, err := h.keys.open(sealed, at...)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// Say stores a comment. See pageowner.Beside.
func (s *Store) Say(ctx context.Context, p *pagerecord.Page, c pagerecord.Said) error {
	if !s.addresses.Load() || c.Guest == "" {
		return pagerecord.ErrDenied
	}
	if len(c.Body) > pagerecord.CommentBytes {
		return pagerecord.ErrFull
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		h, err := s.owned(ctx, tx, p)
		if err != nil {
			return err
		}
		if err = s.thawed(ctx, tx, p.ID, c.Guest); err != nil {
			return err
		}
		if err = s.admits(ctx, tx, p.ID, c.Guest); err != nil {
			return err
		}
		value, err := h.sealJSON(commentValue{c.Name, c.Body}, "comment", p.ID, c.Thread.Id, c.Sequence, c.ID, c.Writer, c.Revision, c.At, c.Deleted)
		if err != nil {
			return err
		}
		if c.Revision > 1 {
			result, err := tx.ExecContext(ctx, "UPDATE comments SET revision=?1,at=?2,deleted=?3,size=?4,value=?5 WHERE page=?6 AND thread=?7 AND number=?8 AND id=?9 AND writer=?10 AND revision=?1-1 AND deleted=0",
				c.Revision, c.At, c.Deleted, len(c.Body), value, p.ID, c.Thread.Id, c.Sequence, c.ID, c.Writer)
			if err = one(result, err, pagerecord.ErrStale); err != nil {
				return err
			}
			// The next Expire overwrites every trace of the old text.
			if _, err = tx.ExecContext(ctx, "UPDATE store SET removed=1"); err != nil {
				return err
			}
			return s.commentsFit(ctx, tx, p.ID)
		}
		var taken bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM comments WHERE page=? AND id=?)", p.ID, c.ID).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return pagerecord.ErrStale
		}
		if c.Opens != nil {
			place, err := h.sealJSON(threadValue{c.Name, *c.Opens}, "thread", p.ID, c.Thread.Id, c.Thread.Writer, c.At)
			if err != nil {
				return err
			}
			result, err := tx.ExecContext(ctx, "INSERT INTO threads VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING", p.ID, c.Thread.Id, c.Thread.Writer, c.At, place)
			if err = one(result, err, pagerecord.ErrStale); err != nil {
				return err
			}
		}
		var known bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM threads WHERE page=? AND id=? AND writer=?)", p.ID, c.Thread.Id, c.Thread.Writer).Scan(&known); err != nil {
			return err
		}
		if !known {
			return pagerecord.ErrNoThread
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO comments VALUES(?,?,?,?,?,1,?,0,?,?) ON CONFLICT DO NOTHING", p.ID, c.Thread.Id, c.Sequence, c.ID, c.Writer, c.At, len(c.Body), value)
		if err = one(result, err, pagerecord.ErrStale); err != nil {
			return err
		}
		return s.commentsFit(ctx, tx, p.ID)
	})
}

func (s *Store) commentsFit(ctx context.Context, tx *sql.Tx, page string) error {
	var count, size int
	err := tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(size),0) FROM comments WHERE page=?", page).Scan(&count, &size)
	if err == nil && (count > pagerecord.PageComments || size > pagerecord.CommentsText) {
		err = pagerecord.ErrFull
	}
	return err
}

// Threads reads a page's comments. See pageowner.Beside.
func (s *Store) Threads(ctx context.Context, p *pagerecord.Page) (list []pagerecord.Thread, err error) {
	if !s.addresses.Load() {
		return nil, nil
	}
	return list, s.read(ctx, p, func(tx *sql.Tx, h *handle) error {
		number := func(n uint64) string { return strconv.FormatUint(n, 10) }
		at := map[string]int{}
		if err := each(ctx, tx, func(rows *sql.Rows) error {
			var id, writer string
			var when uint64
			var sealed []byte
			var v threadValue
			if err := rows.Scan(&id, &writer, &when, &sealed); err != nil {
				return err
			}
			if err := h.openJSON(sealed, &v, "thread", p.ID, id, writer, when); err != nil {
				return err
			}
			at[id] = len(list)
			list = append(list, pagerecord.Thread{Writer: writer, Id: id, Revision: "1", Anchor: v.At, DeviceName: v.Name, Guest: true, At: number(when)})
			return nil
		}, "SELECT id,writer,at,value FROM threads WHERE page=? ORDER BY at,id", p.ID); err != nil {
			return err
		}
		return each(ctx, tx, func(rows *sql.Rows) error {
			var thread, id, writer string
			var n, revision, when uint64
			var deleted bool
			var sealed []byte
			var v commentValue
			if err := rows.Scan(&thread, &n, &id, &writer, &revision, &when, &deleted, &sealed); err != nil {
				return err
			}
			if err := h.openJSON(sealed, &v, "comment", p.ID, thread, n, id, writer, revision, when, deleted); err != nil {
				return err
			}
			i, known := at[thread]
			if !known {
				return ErrSealed
			}
			list[i].Comments = append(list[i].Comments, pagerecord.Comment{Writer: writer, Id: id, Revision: number(revision), Sequence: number(n), Deleted: deleted, Body: v.Body, DeviceName: v.Name, Guest: true, At: number(when)})
			return nil
		}, "SELECT thread,number,id,writer,revision,at,deleted,value FROM comments WHERE page=? ORDER BY thread,number", p.ID)
	})
}
