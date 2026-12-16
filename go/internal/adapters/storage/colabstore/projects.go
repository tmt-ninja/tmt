package colabstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Projects are display-only names in the owner store (contract: Projects).
const (
	projectPoints     = 32
	pageProjects      = 8
	spaceProjects     = 256
	spaceProjectPages = 1000
)

// ValidProject reports whether name is a project name: 1 to 32 code points,
// no control or non-space whitespace, no leading, trailing or double space.
func ValidProject(name string) bool {
	n := utf8.RuneCountInString(name)
	if n < 1 || n > projectPoints || !utf8.ValidString(name) || strings.HasPrefix(name, " ") || strings.HasSuffix(name, " ") || strings.Contains(name, "  ") {
		return false
	}
	return strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || r != ' ' && unicode.IsSpace(r) }) < 0
}

// setPageProjects replaces one open page's project set inside the caller's
// transaction. A name no project has yet creates it; a refused set leaves
// the page as it was because the transaction ends without a commit.
func setPageProjects(ctx context.Context, tx *sql.Tx, page string, names []string) error {
	var open bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM epoch_secrets WHERE page=?)", page).Scan(&open); err != nil {
		return err
	}
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	if !open || slices.ContainsFunc(sorted, func(n string) bool { return !ValidProject(n) }) || len(slices.Compact(slices.Clone(sorted))) != len(sorted) {
		return ErrInvalid
	}
	if len(sorted) > pageProjects {
		return ErrCapacity
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM page_projects WHERE page=?", page); err != nil {
		return err
	}
	created := false
	for _, name := range sorted {
		r, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO projects(name) VALUES (?)", name)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 1 {
			created = true
			if err := ensureProject(ctx, tx, name); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO page_projects(page,project) VALUES (?,?)", page, name); err != nil {
			return err
		}
	}
	var total int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM page_projects").Scan(&total); err != nil {
		return err
	}
	if total > spaceProjectPages {
		return ErrCapacity
	}
	if created {
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM projects").Scan(&total); err != nil {
			return err
		}
		if total > spaceProjects {
			return ErrCapacity
		}
	}
	return nil
}

const MaxPagePins = 20

// ProjectChange replaces one page's whole project set.
type ProjectChange struct {
	Page     string   `json:"pageId"`
	Projects []string `json:"projects"`
}

// SetProjects replaces the project sets of the named open pages, all or
// nothing. Pages come once each, in ID order.
func (s *Store) SetProjects(ctx context.Context, changes []ProjectChange) error {
	if len(changes) == 0 || len(changes) > 64 || !slices.IsSortedFunc(changes, func(a, b ProjectChange) int { return strings.Compare(a.Page, b.Page) }) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, c := range changes {
		if i > 0 && changes[i-1].Page == c.Page {
			return ErrInvalid
		}
		if err := setPageProjects(ctx, tx, c.Page, c.Projects); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetPinned pins an open page last in the pin order, or unpins it. A pin
// past the space's limit is refused, never an older pin dropped.
func (s *Store) SetPinned(ctx context.Context, page string, pinned bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var open, held bool
	var total int
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM epoch_secrets WHERE page=?), EXISTS(SELECT 1 FROM page_pins WHERE page=?), (SELECT COUNT(*) FROM page_pins)", page, page).Scan(&open, &held, &total); err != nil {
		return err
	}
	switch {
	case !open:
		return ErrInvalid
	case !pinned:
		_, err = tx.ExecContext(ctx, "DELETE FROM page_pins WHERE page=?", page)
	case held:
		return nil
	case total >= MaxPagePins:
		return ErrCapacity
	default:
		_, err = tx.ExecContext(ctx, "INSERT INTO page_pins(page,seq) SELECT ?, COALESCE(MAX(seq),0)+1 FROM page_pins", page)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ProjectOrder is the owner-local ranking. Items use the same durable
// page or page:block keys as work_numbers.
type ProjectOrder struct {
	Revision int64    `json:"revision"`
	Items    []string `json:"items"`
}

const maxProjectOrder = 256

var (
	ErrProjectNotFound  = errors.New("COLAB_PROJECT_NOT_FOUND")
	ErrWorkItemNotFound = errors.New("COLAB_WORK_ITEM_NOT_FOUND")
)

func (s *Store) ProjectOrder(ctx context.Context, project string) (ProjectOrder, error) {
	var order ProjectOrder
	var raw string
	if !ValidProject(project) {
		return order, ErrInvalid
	}
	err := s.db.QueryRowContext(ctx, "SELECT order_revision,order_items FROM project_meta WHERE name=?", project).Scan(&order.Revision, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return order, ErrProjectNotFound
	}
	if err != nil {
		return order, err
	}
	if len(raw) > 2<<20 || json.Unmarshal([]byte(raw), &order.Items) != nil || order.Items == nil || len(order.Items) > maxProjectOrder {
		return ProjectOrder{}, ErrInvalid
	}
	return order, nil
}

// NumberedItem resolves only an issued number or its exact item key.
func (s *Store) NumberedItem(ctx context.Context, selector string) (string, error) {
	var item string
	prefix, digits, _ := strings.Cut(selector, "-")
	n, err := strconv.ParseInt(digits, 10, 64)
	if err == nil && n > 0 && strconv.FormatInt(n, 10) == digits {
		err = s.db.QueryRowContext(ctx, "SELECT item FROM work_numbers WHERE prefix=? AND n=?", prefix, n).Scan(&item)
	} else {
		err = s.db.QueryRowContext(ctx, "SELECT item FROM work_numbers WHERE item=?", selector).Scan(&item)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrWorkItemNotFound
	}
	return item, err
}

// SaveProjectOrder updates only the observed revision. Owner serialization
// spans the membership read and this single SQLite statement.
func (s *Store) SaveProjectOrder(ctx context.Context, project string, revision int64, items []string) error {
	if !ValidProject(project) || revision < 0 || items == nil {
		return ErrInvalid
	}
	if revision >= 9_007_199_254_740_991 || len(items) > maxProjectOrder {
		return ErrCapacity
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, "UPDATE project_meta SET order_revision=order_revision+1,order_items=? WHERE name=? AND order_revision=?", string(raw), project, revision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}
