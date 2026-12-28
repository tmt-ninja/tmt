package spacestore

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

// ListedID is one entry of Catalog.PageIDs.
type ListedID struct {
	ID      string `json:"pageId"`
	Deleted bool   `json:"deleted"`
}
type ProjectPins struct {
	Names     []string `json:"names"`
	Automatic bool     `json:"automatic"`
}
type CatalogPage struct {
	// The CLI combines these with space settings for auto-archive.
	Activity       *int64          `json:"-"`
	RetentionSet   bool            `json:"-"`
	ComputedStatus json.RawMessage `json:"computedStatus,omitempty"`
	// Summary is filled by the serve's verified fold and never stored.
	Summary     json.RawMessage `json:"summary,omitempty"`
	Fingerprint string          `json:"-"`
	// Only the owner's page list of the serve fills these three. State is null
	// beside a StateError, which says that the summary could not be read or sent.
	Repository string          `json:"ticketRepository,omitempty"`
	State      json.RawMessage `json:"state,omitempty"`
	StateError string          `json:"stateError,omitempty"`
	// Topic says that the page holds what an archived topic had. No list names it.
	Topic           bool   `json:"-"`
	Revision        string `json:"revision,omitempty"`
	ContentRevision string `json:"contentRevision,omitempty"`

	Projects []string `json:"projects"`
	Title    string   `json:"title,omitempty"`
	Pinned   bool     `json:"pinned,omitempty"`
	// Reclaimed is when the owner last discarded this page's content history.
	Reclaimed  *int64 `json:"historyReclaimedAtMs,omitempty"`
	WorkNumber string `json:"workNumber,omitempty"`

	ID string `json:"pageId"`
	// ShortLength is how much of the ID names this page and no other one the
	// space has had. It is left out when the usual 8 characters do.
	ShortLength int `json:"shortLength,omitempty"`

	Epoch     string  `json:"epoch"`
	Sharing   string  `json:"sharing"`
	History   string  `json:"history"`
	Archived  bool    `json:"archived"`
	Retention *uint64 `json:"retentionDays"`
	Updated   *int64  `json:"lastUpdateAtMs"`
}
type Catalog struct {
	StatementHash string `json:"-"`
	Token         string `json:"listToken"`
	// PageIDs repeats the IDs of Pages, in ID order. An app loaded before
	// #8678 refuses a list without them, and could then not tell its reader to
	// reload. This app does not read them.
	PageIDs  []ListedID    `json:"pageIds"`
	Space    string        `json:"spaceId"`
	Owner    string        `json:"ownerKey"`
	Revision string        `json:"revision"`
	IDs      []string      `json:"-"`
	Pages    []CatalogPage `json:"pages"`
	Projects []string      `json:"projects"`
	Pins     ProjectPins   `json:"projectPins"`
}

func (s *Store) Catalog(ctx context.Context, key *Keyring) (*Catalog, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return catalog(ctx, tx, key)
}

func catalog(ctx context.Context, tx *sql.Tx, key *Keyring) (*Catalog, error) {
	var err error
	c := &Catalog{Space: key.space, Owner: b64(key.owner[:]), Revision: "0", IDs: []string{}, Pages: []CatalogPage{}, Projects: []string{}, PageIDs: []ListedID{}, Pins: ProjectPins{Names: []string{}}}
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM owner_state)").Scan(&exists); err != nil {
		return nil, err
	}
	var membership *pagemodel.VerifiedLog
	if exists {
		membership, err = readMembership(ctx, tx, key)
		if err != nil {
			return nil, err
		}
		a, err := membership.Fold(pagemodel.SpaceScopePage)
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
	live, err := livePages(ctx, tx, membership)
	if err != nil {
		return nil, err
	}
	topics, err := topicPages(ctx, tx)
	if err != nil {
		return nil, err
	}
	projects, err := projectsByPage(ctx, tx)
	if err != nil {
		return nil, err
	}
	pins := map[string]int64{}
	recent := map[string]int64{}
	rows, err := tx.QueryContext(ctx, `SELECT p.page,p.epoch,p.last_update_at_ms,p.last_activity_at_ms,pin.seq,COALESCE(w.prefix||'-'||w.n,''),COALESCE(t.progress,''),COALESCE(t.title,''),p.history_reclaimed_at_ms
FROM pages p
LEFT JOIN page_titles t ON t.page=p.page AND length(CAST(t.title AS BLOB))<=512
LEFT JOIN page_pins pin ON pin.page=p.page LEFT JOIN work_numbers w ON w.item=p.page
WHERE `+notRecordedDeleted+` ORDER BY p.page`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p CatalogPage
		var pin *int64
		var title, at string
		if err = rows.Scan(&p.ID, &p.Epoch, &p.Updated, &p.Activity, &pin, &p.WorkNumber, &at, &title, &p.Reclaimed); err != nil {
			return nil, err
		}
		if membership.Deleted(p.ID) {
			continue
		}
		// The signed log and the rows name the same pages, both in ID order.
		if len(live) == 0 || live[0].ID != p.ID {
			return nil, ErrInvalid
		}
		p.ShortLength, live = live[0].ShortLength, live[1:]
		p.Topic = topics[p.ID]
		c.PageIDs = append(c.PageIDs, ListedID{ID: p.ID})
		a, err := membership.Fold(p.ID)
		if err != nil {
			return nil, err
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
			p.ContentRevision, err = pagemodel.ContentRevision(p.ID, progress[p.ID].content)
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
		if p.Projects = projects[p.ID]; p.Projects == nil {
			p.Projects = []string{}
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
	if len(live) != 0 {
		return nil, ErrInvalid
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

// projectsByPage is each page's projects by name. One query for all pages keeps a large list fast.
func projectsByPage(ctx context.Context, tx *sql.Tx) (map[string][]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT page,project FROM page_projects ORDER BY page,project")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var page, project string
		if err := rows.Scan(&page, &project); err != nil {
			return nil, err
		}
		out[page] = append(out[page], project)
	}
	return out, rows.Err()
}

// WithoutTopics leaves out the pages that hold what a topic had: a person finds
// them by the line that the topic left. The one with the ID in open stays, for
// who opens it.
func (c *Catalog) WithoutTopics(open string) {
	topics := map[string]bool{}
	c.Pages = slices.DeleteFunc(c.Pages, func(p CatalogPage) bool {
		if p.Topic && p.ID != open {
			topics[p.ID] = true
		}
		return topics[p.ID]
	})
	c.PageIDs = slices.DeleteFunc(c.PageIDs, func(p ListedID) bool { return topics[p.ID] })
	c.IDs = slices.DeleteFunc(c.IDs, func(id string) bool { return topics[id] })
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
	u, _, err := measureUsage(ctx, tx, key, page)
	return u, err
}

func measureUsage(ctx context.Context, tx *sql.Tx, key *Keyring, page string) (*Usage, *PageSnapshot, error) {
	p, err := snapshot(ctx, tx, key, page)
	if err != nil {
		return nil, nil, err
	}
	u := &Usage{Page: page, Freeable: map[string]int64{"history": 0, "files": 0}}
	var total int64
	err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(CASE WHEN namespace='content' THEN size END),0),coalesce(sum(CASE WHEN namespace='own' THEN size END),0) FROM (
 SELECT namespace,length(payload) AS size FROM receipts WHERE page=?1
 UNION ALL SELECT namespace,length(payload) FROM checkpoints WHERE page=?1
 UNION ALL SELECT 'content',length(envelope) FROM baselines WHERE page=?1)`, page).Scan(&total, &u.Comments)
	if err != nil {
		return nil, nil, err
	}
	err = tx.QueryRowContext(ctx, "SELECT at_ms FROM page_auto_cleaned WHERE page=?", page).Scan(&u.Cleaned)
	if err != nil && err != sql.ErrNoRows {
		return nil, nil, err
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
		return nil, nil, ErrInvalid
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
				return nil, nil, err
			}
			u.Freeable["history"] += n
		}
		u.Freeable["history"] = min(u.Freeable["history"], u.History)
	}
	return u, p, nil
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
	pagemodel.Deletion
	At *int64       `json:"deletedAt,omitempty"`
	By *DeleteActor `json:"by,omitempty"`
}
type DeletedListing struct {
	Space   string                    `json:"spaceId"`
	Head    pagemodel.PublicationHead `json:"membershipHead"`
	Deleted []DeletedPage             `json:"deleted"`
	// Next is the revision to read on after, when there are more.
	Next string `json:"next,omitempty"`
}

// MaxDeletedPages bounds one read of the deleted pages.
const MaxDeletedPages = 1000

// DeletedPages reads the deletions after a revision, up to MaxDeletedPages. It
// takes their order and revision from the verified log. Local audit data can
// annotate an existing tombstone, never create one.
func (s *Store) DeletedPages(ctx context.Context, key *Keyring, after uint64) (*DeletedListing, error) {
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
	signed, next := log.Deletions(after, MaxDeletedPages), ""
	if len(signed) > MaxDeletedPages {
		signed = signed[:MaxDeletedPages]
		next = signed[MaxDeletedPages-1].Revision
	}
	deleted, err := readDeletions(ctx, tx, signed)
	if err != nil {
		return nil, err
	}
	result := &DeletedListing{
		Space: key.space,
		Head: pagemodel.PublicationHead{
			Revision:      strconv.FormatUint(head.Revision, 10),
			StatementHash: b64(head.Hash[:]),
		},
		Deleted: deleted,
		Next:    next,
	}
	return result, tx.Commit()
}

func readDeletions(ctx context.Context, tx *sql.Tx, signed []pagemodel.Deletion) ([]DeletedPage, error) {
	deleted := make([]DeletedPage, len(signed))
	for i, d := range signed {
		deleted[i].Deletion = d
		var rev string
		var at int64
		var by DeleteActor
		err := tx.QueryRowContext(ctx, "SELECT revision,at_ms,actor_kind,actor FROM page_deletions WHERE page=?", d.PageID).Scan(&rev, &at, &by.Kind, &by.ID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if rev == d.Revision {
			deleted[i].At, deleted[i].By = &at, &by
		}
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
