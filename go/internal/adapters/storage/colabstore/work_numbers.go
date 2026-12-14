package colabstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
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
	header, err := colabmodel.DecodeStatementHeader(decode("statement", 1024))
	if err != nil {
		return ""
	}
	payload := decode("payload", colabmodel.MaxStatementPayloadBytes)
	if sha256.Sum256(payload) != header.PayloadDigest {
		return ""
	}
	value, err := colabmodel.DecodeStatementPayload(header.Operation, payload)
	if err != nil {
		return ""
	}
	switch p := value.(type) {
	case colabmodel.StatementEpochAdvance:
		return p.PageID
	case colabmodel.StatementPageShare:
		return p.PageID
	case colabmodel.StatementPageHistory:
		return p.PageID
	case colabmodel.StatementRetention:
		return p.PageID
	case colabmodel.StatementPage:
		return p.PageID
	default:
		return ""
	}
}

// TodoNumbers only discloses labels already issued for the requested
// page and blocks. A caller cannot reserve numbers by guessing block IDs.
func (s *Store) TodoNumbers(ctx context.Context, key *Keyring, page string, blocks []string) (map[string]string, error) {
	if !colabmodel.ValidGeneratedID(page) || blocks == nil || len(blocks) > 2048 {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	for _, id := range blocks {
		if !colabmodel.ValidGeneratedID(id) || seen[id] {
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
		if !colabmodel.ValidGeneratedID(id) {
			return ErrInvalid
		}
		if err := allocateWorkNumber(ctx, tx, page+":"+id, project); err != nil {
			return err
		}
	}
	return nil
}
