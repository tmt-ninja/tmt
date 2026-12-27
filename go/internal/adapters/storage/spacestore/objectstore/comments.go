package objectstore

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

func (s *Store) Say(ctx context.Context, p *pagerecord.Page, c pagerecord.Said) error {
	return s.run(ctx, p, func(t *tx) error {
		if c.Guest == "" {
			return pagerecord.ErrDenied
		}
		if err := t.guestMay(c.Guest, c.Guest); err != nil {
			return err
		}
		if len(c.Body) > pagerecord.CommentBytes {
			return pagerecord.ErrFull
		}
		id := c.Thread.Id
		added, old := 1, 0
		if c.Revision > 1 {
			added = 0
			for _, row := range t.query("SELECT size FROM comments WHERE thread=? AND seq=?", id, c.Sequence) {
				old = int(t.number(row[0]))
			}
			if c.Deleted {
				c.Body = ""
			}
			if len(t.query("UPDATE comments SET revision=?,at=?,deleted=?,body=?,name=?,size=? WHERE thread=? AND seq=? AND id=? AND writer=? AND revision=? AND deleted=0 RETURNING id", c.Revision, c.At, c.Deleted, c.Body, c.Name, len(c.Body), id, c.Sequence, c.ID, c.Writer, c.Revision-1)) != 1 {
				return pagerecord.ErrStale
			}
		} else {
			// Deleted rows still own their IDs. Check before creating a thread.
			if len(t.query("SELECT 1 FROM comments WHERE id=?", c.ID)) != 0 {
				return pagerecord.ErrStale
			}
			if c.Opens != nil && len(t.query("INSERT OR IGNORE INTO threads VALUES(?,?,?,?,?) RETURNING id", id, c.Thread.Writer, c.At, t.encode(c.Opens), c.Name)) != 1 {
				return pagerecord.ErrStale
			}
			if len(t.query("SELECT 1 FROM threads WHERE id=? AND writer=?", id, c.Thread.Writer)) != 1 {
				return pagerecord.ErrNoThread
			}
			if c.Revision != 1 || len(t.query("INSERT INTO comments SELECT ?,?,?,?,1,?,0,?,?,? WHERE ?=(SELECT coalesce(max(seq),0)+1 FROM comments WHERE thread=?) RETURNING id", id, c.Sequence, c.ID, c.Writer, c.At, c.Body, c.Name, len(c.Body), c.Sequence, id)) != 1 {
				return pagerecord.ErrStale
			}
		}
		// The totals and the comment commit together. Editing a comment
		// replaces its byte count. A deletion still occupies one place.
		if len(t.query("UPDATE page SET comment_count=comment_count+?1,comment_bytes=comment_bytes+?2 WHERE comment_count+?1<=?3 AND comment_bytes+?2<=?4 RETURNING id", added, len(c.Body)-old, pagerecord.PageComments, pagerecord.CommentsText)) != 1 {
			return pagerecord.ErrFull
		}
		return nil
	})
}

func (s *Store) Threads(ctx context.Context, p *pagerecord.Page) (list []pagerecord.Thread, err error) {
	err = s.run(ctx, p, func(t *tx) error {
		at := map[string]int{}
		for _, r := range t.query("SELECT id,writer,at,anchor,name FROM threads ORDER BY at,id") {
			var anchor pagerecord.BlockAnchor
			t.decode(r[3], &anchor)
			at[r[0]] = len(list)
			list = append(list, pagerecord.Thread{Id: r[0], Writer: r[1], At: r[2], Anchor: anchor, DeviceName: r[4], Revision: "1", Guest: true})
		}
		for _, r := range t.query("SELECT thread,seq,id,writer,revision,at,deleted,body,name FROM comments ORDER BY thread,seq") {
			i, ok := at[r[0]]
			if !ok {
				return pagerecord.ErrNoThread
			}
			list[i].Comments = append(list[i].Comments, pagerecord.Comment{Sequence: r[1], Id: r[2], Writer: r[3], Revision: r[4], At: r[5], Deleted: r[6] == "1", Body: r[7], DeviceName: r[8], Guest: true})
		}
		return nil
	})
	return
}
