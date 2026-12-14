package colabstore

import (
	"context"
	"database/sql"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

type CatalogPage struct {
	ID        string  `json:"pageId"`
	Epoch     string  `json:"epoch"`
	Sharing   string  `json:"sharing"`
	History   string  `json:"history"`
	Archived  bool    `json:"archived"`
	Retention *uint64 `json:"retentionDays"`
	Updated   *int64  `json:"lastUpdateAtMs"`
}
type Catalog struct {
	Space    string        `json:"spaceId"`
	Owner    string        `json:"ownerKey"`
	Revision string        `json:"revision"`
	IDs      []string      `json:"pageIds"`
	Pages    []CatalogPage `json:"pages"`
	Projects []string      `json:"projects"`
	Pins     []string      `json:"projectPins"`
}

func (s *Store) Catalog(ctx context.Context, key *Keyring) (*Catalog, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	c := &Catalog{Space: key.space, Owner: b64(key.owner[:]), Revision: "0", IDs: []string{}, Pages: []CatalogPage{}, Projects: []string{}, Pins: []string{}}
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM owner_state)").Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		a, err := readLog(ctx, tx, key, colabmodel.SpaceScopePage)
		if err != nil {
			return nil, err
		}
		c.Revision = a.PublicationHead().Revision
	}
	rows, err := tx.QueryContext(ctx, "SELECT page,epoch,last_update_at_ms FROM pages ORDER BY page LIMIT 1001")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p CatalogPage
		if err = rows.Scan(&p.ID, &p.Epoch, &p.Updated); err != nil {
			return nil, err
		}
		if !colabmodel.ValidGeneratedID(p.ID) || len(c.Pages) >= 1000 {
			return nil, ErrInvalid
		}
		a, err := readLog(ctx, tx, key, p.ID)
		if err != nil {
			return nil, err
		}
		if a.Policy.Deleted {
			continue
		}
		if strconv.FormatUint(a.Policy.Epoch, 10) != p.Epoch {
			return nil, ErrInvalid
		}
		p.Archived = a.Policy.Archived
		p.Sharing = "private"
		if a.Policy.Public {
			p.Sharing = "public"
		} else if a.Policy.Link {
			p.Sharing = "link"
		}
		p.History = "shared"
		if a.Policy.CurrentHistory {
			p.History = "current"
		}
		p.Retention = a.Policy.RetentionDays
		if !p.Archived {
			c.IDs = append(c.IDs, p.ID)
		}
		c.Pages = append(c.Pages, p)
	}
	return c, rows.Err()
}

func (s *Store) Pages(ctx context.Context, key *Keyring) ([]string, error) {
	c, err := s.Catalog(ctx, key)
	if err != nil {
		return nil, err
	}
	return c.IDs, nil
}

type Usage struct {
	Page        string           `json:"pageId"`
	Title       *string          `json:"title"`
	Content     int64            `json:"contentBytes"`
	History     int64            `json:"historyBytes"`
	Comments    int64            `json:"commentsBytes"`
	Attachments *int64           `json:"attachmentsBytes"`
	Unused      *int64           `json:"unusedAttachmentBytes"`
	RemoveAt    *int64           `json:"unusedAttachmentsRemoveAtMs"`
	Total       *int64           `json:"totalBytes"`
	Cleaned     *int64           `json:"lastCleanedAutomaticallyAtMs"`
	Freeable    map[string]int64 `json:"freeable"`
	Skipped     *string          `json:"skipped"`
}

// Usage measures encrypted payloads, never SQLite file size. Remote object
// usage stays unknown until its owner supplies it.
func (s *Store) Usage(ctx context.Context, key *Keyring, page string) (*Usage, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	p, err := snapshot(ctx, tx, key, page)
	if err != nil {
		return nil, err
	}
	u := &Usage{Page: page, Freeable: map[string]int64{"history": 0, "files": 0}}
	var total int64
	err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(CASE WHEN namespace='content' THEN size END),0),coalesce(sum(CASE WHEN namespace='own' THEN size END),0) FROM (
 SELECT namespace,length(payload) AS size FROM receipts WHERE page=?1
 UNION ALL SELECT namespace,length(payload) FROM checkpoints WHERE page=?1
 UNION ALL SELECT 'content',length(envelope) FROM baselines WHERE page=?1)`, page).Scan(&total, &u.Comments)
	if err != nil {
		return nil, err
	}
	err = tx.QueryRowContext(ctx, "SELECT at_ms FROM page_auto_cleaned WHERE page=?", page).Scan(&u.Cleaned)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	u.Content = int64(len(p.Baseline))
	tail := false
	for _, st := range p.Streams {
		u.Content += int64(len(st.Checkpoints[Content].Bytes))
		for _, entry := range st.Updates {
			tail = true
			if entry.Namespace == Content {
				u.Content += int64(len(entry.Bytes))
			}
		}
		for _, anchor := range st.Anchors {
			if anchor.Namespace == Content {
				u.Content += int64(len(anchor.Bytes))
			}
		}
	}
	if u.Content > total {
		return nil, ErrInvalid
	}
	u.History = total - u.Content
	var reason string
	switch {
	case p.Authority.Policy.Archived:
		reason = "archived"
	case p.Authority.Policy.Public:
		reason = "public"
	case !p.Authority.Policy.CurrentHistory:
		reason = "shared-history"
	case !tail:
		reason = "no-tail"
	}
	if reason != "" {
		u.Skipped = &reason
	}
	return u, nil
}
