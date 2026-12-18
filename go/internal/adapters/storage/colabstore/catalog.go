package colabstore

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

type PageID struct {
	ID      string `json:"pageId"`
	Deleted bool   `json:"deleted"`
	// WorkNumber stays owner-side: the app reads numbers from Pages rows.
	WorkNumber string `json:"-"`
}
type ProjectPins struct {
	Names     []string `json:"names"`
	Automatic bool     `json:"automatic"`
}
type CatalogPage struct {
	// The CLI combines these with space settings. Cloud expiry is independent.
	Activity       *int64          `json:"-"`
	RetentionSet   bool            `json:"-"`
	ComputedStatus json.RawMessage `json:"computedStatus,omitempty"`
	// Summary is filled by the serve's verified fold and never stored.
	Summary         json.RawMessage `json:"summary,omitempty"`
	Fingerprint     string          `json:"-"`
	Revision        string          `json:"revision,omitempty"`
	ContentRevision string          `json:"contentRevision,omitempty"`

	Expires  *int64   `json:"expiresAtMs"`
	Warnings []string `json:"warnings"`
	Projects []string `json:"projects"`
	Title    string   `json:"title,omitempty"`
	Pinned   bool     `json:"pinned,omitempty"`
	// Reclaimed is when the owner last discarded this page's content history.
	Reclaimed  *int64 `json:"historyReclaimedAtMs,omitempty"`
	WorkNumber string `json:"workNumber,omitempty"`

	ID        string  `json:"pageId"`
	Epoch     string  `json:"epoch"`
	Sharing   string  `json:"sharing"`
	History   string  `json:"history"`
	Archived  bool    `json:"archived"`
	Retention *uint64 `json:"retentionDays"`
	Updated   *int64  `json:"lastUpdateAtMs"`
}
type Catalog struct {
	StatementHash string        `json:"-"`
	Token         string        `json:"listToken"`
	All           []PageID      `json:"pageIds"`
	Space         string        `json:"spaceId"`
	Owner         string        `json:"ownerKey"`
	Revision      string        `json:"revision"`
	IDs           []string      `json:"-"`
	Pages         []CatalogPage `json:"pages"`
	Projects      []string      `json:"projects"`
	Pins          ProjectPins   `json:"projectPins"`
}

func (s *Store) Catalog(ctx context.Context, key *Keyring) (*Catalog, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	c := &Catalog{Space: key.space, Owner: b64(key.owner[:]), Revision: "0", IDs: []string{}, Pages: []CatalogPage{}, Projects: []string{}, All: []PageID{}, Pins: ProjectPins{Names: []string{}}}
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM owner_state)").Scan(&exists); err != nil {
		return nil, err
	}
	var membership *colabmodel.VerifiedLog
	if exists {
		membership, err = readMembership(ctx, tx, key)
		if err != nil {
			return nil, err
		}
		a, err := membership.Fold(colabmodel.SpaceScopePage)
		if err != nil {
			return nil, err
		}
		c.Revision = a.PublicationHead().Revision
		c.StatementHash = b64(a.Head.Hash[:])
	}
	progress, token, err := pageProgress(ctx, tx, c.Revision)
	if err != nil {
		return nil, err
	}
	c.Token = token
	if err = tx.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT 1 FROM project_pin_choice)").Scan(&c.Pins.Automatic); err != nil {
		return nil, err
	}
	if c.Projects, err = catalogNames(ctx, tx, "SELECT name FROM projects ORDER BY name"); err != nil {
		return nil, err
	}
	if !c.Pins.Automatic {
		if c.Pins.Names, err = catalogNames(ctx, tx, "SELECT name FROM project_pins ORDER BY seq"); err != nil {
			return nil, err
		}
	}
	var cloud bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM cloud_page_rows)").Scan(&cloud); err != nil {
		return nil, err
	}
	now := s.now().UnixMilli()
	pins := map[string]int64{}
	recent := map[string]int64{}
	rows, err := tx.QueryContext(ctx, `SELECT p.page,p.epoch,p.last_update_at_ms,p.last_activity_at_ms,cloud.expires_at_ms,pin.seq,COALESCE(w.prefix||'-'||w.n,''),COALESCE(t.progress,''),COALESCE(t.title,''),p.history_reclaimed_at_ms
FROM pages p LEFT JOIN cloud_page_rows cloud ON p.page=cloud.page AND p.epoch=cloud.epoch
LEFT JOIN page_titles t ON t.page=p.page AND length(CAST(t.title AS BLOB))<=512
LEFT JOIN page_pins pin ON pin.page=p.page LEFT JOIN work_numbers w ON w.item=p.page
ORDER BY p.page LIMIT 1001`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		p := CatalogPage{Warnings: []string{}}
		var pin *int64
		var title, at string
		if err = rows.Scan(&p.ID, &p.Epoch, &p.Updated, &p.Activity, &p.Expires, &pin, &p.WorkNumber, &at, &title, &p.Reclaimed); err != nil {
			return nil, err
		}
		if !colabmodel.ValidGeneratedID(p.ID) || len(c.All) >= 1000 {
			return nil, ErrInvalid
		}
		a, err := membership.Fold(p.ID)
		if err != nil {
			return nil, err
		}
		c.All = append(c.All, PageID{ID: p.ID, Deleted: a.Policy.Deleted, WorkNumber: p.WorkNumber})
		if a.Policy.Deleted {
			continue
		}
		if strconv.FormatUint(a.Policy.Epoch, 10) != p.Epoch {
			return nil, ErrInvalid
		}
		p.Fingerprint = progress[p.ID].fingerprint
		p.Revision, err = listedRevision(ctx, tx, a)
		if err != nil {
			return nil, err
		}
		if p.Revision != "" {
			p.ContentRevision, err = colabmodel.ContentRevision(p.ID, progress[p.ID].content)
			if err != nil {
				return nil, err
			}
		}
		p.Archived = a.Policy.Archived
		if !p.Archived && at == progress[p.ID].content {
			p.Title = DisplayTitle(title)
		}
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
		p.RetentionSet = a.Policy.RetentionSet
		if p.Updated != nil && (p.Activity == nil || *p.Updated > *p.Activity) {
			p.Activity = p.Updated
		}
		if p.Projects, err = catalogNames(ctx, tx, "SELECT project FROM page_projects WHERE page=? ORDER BY project", p.ID); err != nil {
			return nil, err
		}
		switch {
		case p.Expires == nil && p.Retention != nil && cloud || p.Expires != nil && *p.Expires <= now:
			p.Warnings = append(p.Warnings, "not-in-cloud")
		case p.Expires != nil && *p.Expires-now <= 7*86400000:
			p.Warnings = append(p.Warnings, "expires-soon")
		}
		if !p.Archived {
			if pin != nil {
				p.Pinned = true
				pins[p.ID] = *pin
			}
			if p.Updated != nil {
				for _, project := range p.Projects {
					recent[project] = max(recent[project], *p.Updated)
				}
			}
			c.IDs = append(c.IDs, p.ID)
		}
		c.Pages = append(c.Pages, p)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if c.Pins.Automatic {
		for name := range recent {
			c.Pins.Names = append(c.Pins.Names, name)
		}
		slices.SortFunc(c.Pins.Names, func(a, b string) int { return cmp.Or(cmp.Compare(recent[b], recent[a]), cmp.Compare(a, b)) })
		c.Pins.Names = c.Pins.Names[:min(5, len(c.Pins.Names))]
	}
	slices.SortStableFunc(c.Pages, func(a, b CatalogPage) int {
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		return cmp.Compare(pins[a.ID], pins[b.ID])
	})
	return c, nil
}

// DisplayTitle follows the owner-only page_titles projection. Never render
// control characters or directional overrides from a stored page name.
func DisplayTitle(title string) string {
	clean := strings.Join(strings.FieldsFunc(title, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == 0x61c || r == 0x200e || r == 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
	}), " ")
	if len(clean) > 512 {
		return ""
	}
	return clean
}

func (s *Store) RecordDisplay(ctx context.Context, p CatalogPage, title string, todos []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var revision string
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM owner_state").Scan(&revision); err != nil {
		return err
	}
	n, err := strconv.ParseUint(revision, 10, 64)
	if err != nil {
		return err
	}
	values, _, err := pageProgress(ctx, tx, strconv.FormatUint(n, 10))
	if err != nil {
		return err
	}
	at, ok := values[p.ID]
	if !ok || p.Archived || at.fingerprint != p.Fingerprint {
		return ErrConflict
	}
	if err := allocateTodos(ctx, tx, p.ID, todos); err != nil {
		return err
	}
	if title = DisplayTitle(title); title == "" {
		_, err = tx.ExecContext(ctx, "DELETE FROM page_titles WHERE page=?", p.ID)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO page_titles(page,progress,title) VALUES (?,?,?)
ON CONFLICT(page) DO UPDATE SET progress=excluded.progress,title=excluded.title`, p.ID, at.content, title)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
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
	} else if u.History > 0 {
		for id, st := range p.Streams {
			if len(st.Updates) == 0 || p.Revoked[id] || !p.OwnerDevice(id) {
				continue
			}
			n, err := eligibleHistory(ctx, tx, st.Updates[0].Stream)
			if err != nil {
				return nil, err
			}
			u.Freeable["history"] += n
		}
		u.Freeable["history"] = min(u.Freeable["history"], u.History)
	}
	return u, nil
}

// Number is a page's work number, or "" when none was issued.
func (c *Catalog) Number(id string) string {
	if c != nil {
		for _, entry := range c.All {
			if entry.ID == id {
				return entry.WorkNumber
			}
		}
	}
	return ""
}

// ShortID considers the complete history, including archived and deleted pages.
func (c *Catalog) ShortID(id string) string {
	if c == nil {
		return id
	}
	known := false
	length := 8
	for _, entry := range c.All {
		other := entry.ID
		if other == id {
			known = true
			continue
		}
		for length < len(id) && strings.HasPrefix(other, id[:length]) {
			length++
		}
	}
	if !known || len(id) < length {
		return id
	}
	return id[:length]
}

func catalogNames(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

type DeleteActor struct {
	Kind string  `json:"kind"`
	ID   *string `json:"id"`
}
type DeletedPage struct {
	colabmodel.Deletion
	At *int64       `json:"deletedAt,omitempty"`
	By *DeleteActor `json:"by,omitempty"`
}
type DeletedListing struct {
	Space   string                     `json:"spaceId"`
	Head    colabmodel.PublicationHead `json:"membershipHead"`
	Deleted []DeletedPage              `json:"deleted"`
}

// DeletedPages takes the order and revision from the verified log. Local
// audit data can annotate an existing tombstone, never create one.
func (s *Store) DeletedPages(ctx context.Context, key *Keyring) (*DeletedListing, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	log, err := readMembership(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	head := log.Head()
	deleted, err := readDeletions(ctx, tx, log.Deletions())
	if err != nil {
		return nil, err
	}
	result := &DeletedListing{
		Space: key.space,
		Head: colabmodel.PublicationHead{
			Revision:      strconv.FormatUint(head.Revision, 10),
			StatementHash: b64(head.Hash[:]),
		},
		Deleted: deleted,
	}
	return result, tx.Commit()
}

func readDeletions(ctx context.Context, tx *sql.Tx, signed []colabmodel.Deletion) ([]DeletedPage, error) {
	deleted := make([]DeletedPage, len(signed))
	index := make(map[string]int, len(signed))
	for i, d := range signed {
		index[d.PageID] = i
		deleted[i].Deletion = d
	}
	rows, err := tx.QueryContext(ctx, "SELECT page,revision,at_ms,actor_kind,actor FROM page_deletions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, rev string
		var at int64
		var by DeleteActor
		if err := rows.Scan(&id, &rev, &at, &by.Kind, &by.ID); err != nil {
			return nil, err
		}
		if i, ok := index[id]; ok && deleted[i].Revision == rev {
			deleted[i].At = &at
			deleted[i].By = &by
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return deleted, nil
}

// UnusedAttachments reads the recorded clocks without starting a grace
// period or changing any object. A nil time means no recorded objects.
func (s *Store) UnusedAttachments(ctx context.Context, page string) (int64, *int64, error) {
	var bytes int64
	var since *int64
	err := s.db.QueryRowContext(ctx, "SELECT coalesce(sum(payload_bytes),0), min(since_ms) FROM attachment_unreferenced WHERE page=?", page).Scan(&bytes, &since)
	return bytes, since, err
}
