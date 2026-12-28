package spacestore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

const maxLegacyProjects = 1000 // Native Colab's legacy page bound.

func ensureProject(ctx context.Context, tx *sql.Tx, name string) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM project_meta WHERE name=?)", name).Scan(&exists); err != nil || exists {
		return err
	}
	prefix := "W"
	if name != "" {
		var err error
		prefix, err = derivedPrefix(ctx, tx, name)
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO project_meta(name,prefix) VALUES (?,?)", name, prefix); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO work_counters(prefix,next) VALUES (?,1)", prefix)
	return err
}

func derivedPrefix(ctx context.Context, tx *sql.Tx, name string) (string, error) {
	var base []byte
	for i := range len(name) {
		b := name[i]
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			base = append(base, b)
			if len(base) == 6 {
				break
			}
		}
	}
	prefix := string(base)
	if prefix == "" || prefix == "W" {
		prefix = "P"
	}
	for i := 0; i <= maxLegacyProjects+1; i++ {
		suffix := projectSuffix(i)
		candidate := prefix[:min(len(prefix), 6-len(suffix))] + suffix
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM project_meta WHERE prefix=?)", candidate).Scan(&exists); err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", ErrCapacity
}

func projectSuffix(index int) string {
	var reversed [6]byte
	pos := len(reversed)
	for index > 0 {
		index--
		pos--
		reversed[pos] = byte('A' + index%26)
		index /= 26
	}
	return string(reversed[pos:])
}

func allocateWorkNumber(ctx context.Context, tx *sql.Tx, item string, project sql.NullString) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM work_numbers WHERE item=?)", item).Scan(&exists); err != nil || exists {
		return err
	}
	if err := ensureProject(ctx, tx, project.String); err != nil {
		return err
	}
	var prefix string
	var num int64
	if err := tx.QueryRowContext(ctx, `SELECT p.prefix,c.next FROM project_meta p
		JOIN work_counters c ON c.prefix=p.prefix WHERE p.name=?`, project.String).Scan(&prefix, &num); err != nil {
		return err
	}
	for num < math.MaxInt64 {
		var held bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM work_numbers WHERE prefix=? AND n=?)", prefix, num).Scan(&held); err != nil {
			return err
		}
		if !held {
			if _, err := tx.ExecContext(ctx, "INSERT INTO work_numbers(item,prefix,n) VALUES (?,?,?)", item, prefix, num); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE work_counters SET next=? WHERE prefix=?", num+1, prefix)
			return err
		}
		num++
	}
	return ErrCapacity
}

func backfillWorkNumbers(ctx context.Context, tx *sql.Tx) error {
	if err := ensureProject(ctx, tx, ""); err != nil {
		return err
	}
	projectRows, err := tx.QueryContext(ctx, "SELECT name FROM projects ORDER BY name")
	if err != nil {
		return err
	}
	var projects []string
	for projectRows.Next() {
		var project string
		if err := projectRows.Scan(&project); err != nil {
			projectRows.Close()
			return err
		}
		projects = append(projects, project)
	}
	if err := projectRows.Err(); err != nil {
		return err
	}
	for _, project := range projects {
		if err := ensureProject(ctx, tx, project); err != nil {
			return err
		}
	}
	var owner bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM owner_state WHERE singleton=1)").Scan(&owner); err != nil || !owner {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT envelope FROM membership_log ORDER BY revision")
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	var history []string
	for rows.Next() {
		var envelope []byte
		if err := rows.Scan(&envelope); err != nil {
			continue // Native skips unreadable historical envelope rows.
		}
		page := historicalStatementPage(envelope)
		if page != "" && !seen[page] {
			seen[page] = true
			history = append(history, page)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, page := range history {
		var project sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT (SELECT project FROM page_projects WHERE page=e.page ORDER BY project LIMIT 1)
			FROM epoch_secrets e WHERE e.page=? LIMIT 1`, page).Scan(&project)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := allocateWorkNumber(ctx, tx, page, project); err != nil {
			return err
		}
	}
	fallbackRows, err := tx.QueryContext(ctx, `SELECT p.page,
		(SELECT project FROM page_projects WHERE page=p.page ORDER BY project LIMIT 1)
		FROM pages p WHERE EXISTS(SELECT 1 FROM epoch_secrets e WHERE e.page=p.page)
		AND NOT EXISTS(SELECT 1 FROM work_numbers n WHERE n.item=p.page) ORDER BY p.page`)
	if err != nil {
		return err
	}
	type pending struct {
		page    string
		project sql.NullString
	}
	var fallback []pending
	for fallbackRows.Next() {
		var p pending
		if err := fallbackRows.Scan(&p.page, &p.project); err != nil {
			fallbackRows.Close()
			return err
		}
		fallback = append(fallback, p)
	}
	if err := fallbackRows.Err(); err != nil {
		return err
	}
	for _, p := range fallback {
		if err := allocateWorkNumber(ctx, tx, p.page, p.project); err != nil {
			return err
		}
	}
	return nil
}

// v23 uses historic, digest-bound payloads only to recover display order.
// This legacy reader deliberately does not use the current signature-bearing
// wire admission path.
func historicalStatementPage(raw []byte) string {
	if !utf8.Valid(raw) {
		return ""
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		return ""
	}
	decode := func(field string, maxSize int) []byte {
		var encoded string
		if err := json.Unmarshal(wire[field], &encoded); err != nil || len(encoded) > base64.RawURLEncoding.EncodedLen(maxSize) {
			return nil
		}
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if err != nil || strings.ContainsAny(encoded, "\r\n") {
			return nil
		}
		return decoded
	}
	header, err := pagemodel.DecodeStatementHeader(decode("statement", 1024))
	if err != nil {
		return ""
	}
	payload := decode("payload", pagemodel.MaxStatementPayloadBytes)
	if sha256.Sum256(payload) != header.PayloadDigest {
		return ""
	}
	value, err := pagemodel.DecodeStatementPayload(header.Operation, payload)
	if err != nil {
		return ""
	}
	switch p := value.(type) {
	case pagemodel.StatementEpochAdvance:
		return p.PageID
	case pagemodel.StatementPageShare:
		return p.PageID
	case pagemodel.StatementPageHistory:
		return p.PageID
	case pagemodel.StatementRetention:
		return p.PageID
	case pagemodel.StatementPage:
		return p.PageID
	default:
		return ""
	}
}

// TodoNumbers only discloses labels already issued for the requested
// page and blocks. A caller cannot reserve numbers by guessing block IDs.
func (s *Store) TodoNumbers(ctx context.Context, key *Keyring, page string, blocks []string) (map[string]string, error) {
	if !pagemodel.ValidGeneratedID(page) || blocks == nil || len(blocks) > 2048 {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	for _, id := range blocks {
		if !pagemodel.ValidGeneratedID(id) || seen[id] {
			return nil, ErrInvalid
		}
		seen[id] = true
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pages WHERE page=?)", page).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrInvalid
	}
	if _, err := readLog(ctx, tx, key, page); err != nil {
		return nil, err
	}
	lookup, err := tx.PrepareContext(ctx, "SELECT prefix,n FROM work_numbers WHERE item=?")
	if err != nil {
		return nil, err
	}
	defer lookup.Close()
	numbers := map[string]string{}
	for _, block := range blocks {
		var prefix string
		var n int64
		err := lookup.QueryRowContext(ctx, page+":"+block).Scan(&prefix, &n)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		numbers[block] = prefix + "-" + strconv.FormatInt(n, 10)
	}
	return numbers, nil
}

func allocateTodos(ctx context.Context, tx *sql.Tx, page string, blocks []string) error {
	if len(blocks) == 0 {
		return nil
	}
	if len(blocks) > 2048 {
		return ErrInvalid
	}
	var project sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT (SELECT project FROM page_projects WHERE page=? ORDER BY project LIMIT 1)", page).Scan(&project); err != nil {
		return err
	}
	for _, id := range blocks {
		if !pagemodel.ValidGeneratedID(id) {
			return ErrInvalid
		}
		if err := allocateWorkNumber(ctx, tx, page+":"+id, project); err != nil {
			return err
		}
	}
	return nil
}

// WorkSource is the first configured repository and release filter in
// project order. The two settings can come from different projects.
type WorkSource struct{ Repository, Prefix string }

func (s *Store) WorkSource(ctx context.Context, page string) (WorkSource, error) {
	var src WorkSource
	err := s.db.QueryRowContext(ctx, `WITH settings AS (
 SELECT p.project, m.repository,m.release_tag_prefix FROM page_projects p JOIN project_meta m ON m.name=p.project WHERE p.page=?)
 SELECT COALESCE((SELECT repository FROM settings WHERE repository IS NOT NULL ORDER BY project LIMIT 1),''),
 COALESCE((SELECT release_tag_prefix FROM settings WHERE release_tag_prefix IS NOT NULL ORDER BY project LIMIT 1),'')`, page).Scan(&src.Repository, &src.Prefix)
	return src, err
}

// workNumber is a permanent number as the owner issues it: a project prefix
// and a positive count, such as W-116.
var workNumber = regexp.MustCompile(`^[A-Z]{1,6}-[1-9][0-9]{0,18}$`)

// WorkNumber is the canonical form of an operand naming a work number, in
// any letter case, or "" when it is not one.
func WorkNumber(operand string) string {
	if canonical := strings.ToUpper(operand); workNumber.MatchString(canonical) {
		return canonical
	}
	return ""
}

var repositoryName = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,37}[a-zA-Z0-9])?/[a-zA-Z0-9_.][a-zA-Z0-9_.-]{0,99}$`)

func (s *Store) TitleExclusions(ctx context.Context, item, repo string, number int64, ignore bool) ([]int64, error) {
	repo = strings.ToLower(repo)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if number > 0 {
		if ignore {
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO work_title_exclusions SELECT ?1,?2,?3 WHERE (SELECT count(*) FROM work_title_exclusions WHERE item=?1 AND repo=?2)<20`, item, repo, number)
		} else {
			_, err = tx.ExecContext(ctx, "DELETE FROM work_title_exclusions WHERE item=? AND repo=? AND number=?", item, repo, number)
		}
		if err != nil {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT number FROM work_title_exclusions WHERE item=? AND repo=? ORDER BY number LIMIT 21", item, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		if n <= 0 || len(ids) == 20 {
			return nil, ErrInvalid
		}
		ids = append(ids, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, tx.Commit()
}

func (s *Store) RememberWorkStatus(ctx context.Context, item, fingerprint string, status any) error {
	raw, err := json.Marshal(status)
	if err != nil || len(raw) > 32<<10 {
		return ErrInvalid
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO work_status_cache(page,fingerprint,value) VALUES(?,?,?)
 ON CONFLICT(page) DO UPDATE SET fingerprint=excluded.fingerprint,value=excluded.value`, item, fingerprint, string(raw))
	return err
}

// LoadWorkStatus reads only observations of the same verified page fold.
func (s *Store) LoadWorkStatus(ctx context.Context, row *CatalogPage) error {
	if row.Archived || row.Fingerprint == "" {
		return nil
	}
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM work_status_cache WHERE page=? AND fingerprint=? AND length(CAST(value AS BLOB))<=32768", row.ID, row.Fingerprint).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if currentStatus(row.ID, raw) {
		row.ComputedStatus = json.RawMessage(raw)
	}
	return nil
}

// KeptStatus is what the last page view left of a page's work. State and Release
// are of the listed fingerprint. State is empty once it is too old. Release does
// not age: a tag that has a merged change keeps it. Last is the state at any age
// and of any fingerprint, and Same says whether that is the listed one.
type KeptStatus struct {
	State, Release, Last string
	Same                 bool
}

// WorkStatuses reads what is kept of many pages in one query, by page.
func (r *Reading) WorkStatuses(ctx context.Context, pages []CatalogPage) (map[string]KeptStatus, error) {
	prints := map[string]string{}
	ids := []string{}
	for _, row := range pages {
		if !row.Archived && row.Fingerprint != "" {
			prints[row.ID] = row.Fingerprint
			ids = append(ids, row.ID)
		}
	}
	out := map[string]KeptStatus{}
	if len(ids) == 0 {
		return out, nil
	}
	wanted, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := r.tx.QueryContext(ctx, `SELECT page,fingerprint,value FROM work_status_cache
 WHERE page IN (SELECT value FROM json_each(?)) AND length(CAST(value AS BLOB))<=32768`, string(wanted))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var page, fingerprint, raw string
		if err := rows.Scan(&page, &fingerprint, &raw); err != nil {
			return nil, err
		}
		kept := keptStatus(page, raw)
		if fingerprint != prints[page] {
			kept = KeptStatus{Last: kept.Last}
		}
		out[page] = kept
	}
	return out, rows.Err()
}

// currentStatus says whether a kept status is one of this page and still new enough.
func currentStatus(page, raw string) bool { return keptStatus(page, raw).State != "" }

func keptStatus(page, raw string) KeptStatus {
	var status struct {
		PageID, State string
		AsOfMs        int64
		Pulls         []struct {
			Fact *struct {
				Released bool
				Tag      string
			}
		}
	}
	var kept KeptStatus
	if json.Unmarshal([]byte(raw), &status) != nil || status.PageID != page {
		return kept
	}
	switch status.State {
	case "done", "blocked", "needs-you", "waiting-ci", "waiting-release", "working", "possibly-stalled", "discussing", "unknown":
	default:
		return kept
	}
	kept.Last, kept.Same = status.State, true
	for _, pull := range status.Pulls {
		if pull.Fact != nil && pull.Fact.Released && pull.Fact.Tag != "" {
			kept.Release = pull.Fact.Tag
		}
	}
	if age := time.Now().UnixMilli() - status.AsOfMs; age >= 0 && age < 60000 {
		kept.State = status.State
	}
	return kept
}
