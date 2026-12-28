package spacestore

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
	for _, name := range sorted {
		if err := addProject(ctx, tx, name); err != nil {
			return err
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
	return nil
}

// Only a new project consumes capacity. Legacy spaces above the limit
// can still use or remove their existing names.
func addProject(ctx context.Context, tx *sql.Tx, name string) error {
	result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO projects(name) VALUES (?)", name)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	var total int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM projects").Scan(&total); err != nil {
		return err
	}
	if total > spaceProjects {
		return ErrCapacity
	}
	return ensureProject(ctx, tx, name)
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
	if order.Items = decodeOrder([]byte(raw)); order.Items == nil {
		return ProjectOrder{}, ErrInvalid
	}
	return order, nil
}

// decodeOrder returns nil for a stored order that cannot be read.
func decodeOrder(raw []byte) []string {
	var items []string
	if len(raw) > 2<<20 || json.Unmarshal(raw, &items) != nil || len(items) > maxProjectOrder {
		return nil
	}
	return items
}

// ListedProject is what the owner's page list says of a project.
type ListedProject struct {
	Name, Prefix, Repository string
	// Issued says that a work number with this prefix was given out.
	Issued bool
	// Order is nil when the stored one cannot be read.
	Order *ProjectOrder
}

// Projects reads the settings of every project, by name.
func (r *Reading) Projects(ctx context.Context) ([]ListedProject, error) {
	rows, err := r.tx.QueryContext(ctx, `SELECT p.name,p.prefix,`+prefixIssued+`,COALESCE(p.repository,''),p.order_revision,p.order_items
 FROM project_meta p WHERE EXISTS(SELECT 1 FROM projects WHERE name=p.name) ORDER BY p.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ListedProject
	for rows.Next() {
		var p ListedProject
		var revision any
		var raw []byte
		if err := rows.Scan(&p.Name, &p.Prefix, &p.Issued, &p.Repository, &revision, &raw); err != nil {
			return nil, err
		}
		if !validRepository(p.Repository) {
			p.Repository = ""
		}
		// The browser refuses a list with an order that names an item twice.
		items := decodeOrder(raw)
		sorted := slices.Sorted(slices.Values(items))
		at, ok := revision.(int64)
		if ok && at >= 0 && at <= 9_007_199_254_740_991 && items != nil && len(slices.Compact(sorted)) == len(items) {
			p.Order = &ProjectOrder{Revision: at, Items: items}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func validRepository(name string) bool {
	return repositoryName.MatchString(name) && !strings.HasSuffix(name, "/.") && !strings.HasSuffix(name, "/..")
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

// ProjectSettings contains the optional Work lookup settings for a project.
type ProjectSettings struct {
	Repo    *string `json:"repo,omitempty"`
	Release *string `json:"releaseTagPrefix"`
}

func (s *Store) ProjectSettings(ctx context.Context) (map[string]ProjectSettings, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name,repository,release_tag_prefix FROM project_meta WHERE name<>'' AND (repository IS NOT NULL OR release_tag_prefix IS NOT NULL)")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ProjectSettings{}
	for rows.Next() {
		var name string
		var settings ProjectSettings
		if err := rows.Scan(&name, &settings.Repo, &settings.Release); err != nil {
			return nil, err
		}
		out[name] = settings
	}
	return out, rows.Err()
}

var ErrPrefixIssued = errors.New("COLAB_PROJECT_PREFIX_ISSUED")

// SetProject changes one display setting. Prefix ownership and prior issuance
// are checked in the same transaction that creates the new counter.
func (s *Store) SetProject(ctx context.Context, name, action, value string) error {
	if !ValidProject(name) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if action == "create" {
		if value != "" {
			return ErrInvalid
		}
		if err = addProject(ctx, tx, name); err != nil {
			return err
		}
		return tx.Commit()
	}
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM project_meta WHERE name=?)", name).Scan(&exists); err != nil {
		return err
	}
	if action == "create-with-prefix" {
		if exists {
			return ErrInvalid
		}
		if err = addProject(ctx, tx, name); err != nil {
			return err
		}
		if err = setPrefix(ctx, tx, name, value); err != nil {
			return err
		}
		return tx.Commit()
	}
	if !exists {
		return ErrProjectNotFound
	}
	switch action {
	case "rename", "delete":
		if action == "rename" {
			if name == value || !ValidProject(value) {
				return ErrInvalid
			}
			if err = mergeProject(ctx, tx, name, value); err != nil {
				return err
			}
		} else if value != "" {
			return ErrInvalid
		}
		for _, q := range []string{"DELETE FROM project_pins WHERE name=?", "DELETE FROM page_projects WHERE project=?", "DELETE FROM projects WHERE name=?", "DELETE FROM project_meta WHERE name=?"} {
			if _, err = tx.ExecContext(ctx, q, name); err != nil {
				return err
			}
		}
	case "prefix":
		err = setPrefix(ctx, tx, name, value)
	case "repo", "clear-repo":
		if (action == "clear-repo") != (value == "") {
			return ErrInvalid
		}
		if value != "" && !validRepository(value) {
			return ErrInvalid
		}
		_, err = tx.ExecContext(ctx, "UPDATE project_meta SET repository=NULLIF(?, '') WHERE name=?", value, name)
		if err == nil {
			// Work status keys are either page IDs or page:block IDs.
			_, err = tx.ExecContext(ctx, `DELETE FROM work_status_cache WHERE (CASE WHEN instr(page,':')>0 THEN substr(page,1,instr(page,':')-1) ELSE page END) IN (SELECT page FROM page_projects WHERE project=?)`, name)
		}
	case "release-tag-prefix", "clear-release-tag-prefix":
		if (action == "clear-release-tag-prefix") != (value == "") {
			return ErrInvalid
		}
		if len(value) > 128 || strings.Contains(value, "..") || strings.IndexFunc(value, func(r rune) bool {
			return r > 127 || !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_./", r))
		}) >= 0 {
			return ErrInvalid
		}
		_, err = tx.ExecContext(ctx, "UPDATE project_meta SET release_tag_prefix=NULLIF(?, '') WHERE name=?", value, name)
	default:
		return ErrInvalid
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// prefixIssued is true once a work number with the prefix of project_meta p was
// given out. From then on the prefix stays.
const prefixIssued = "EXISTS(SELECT 1 FROM work_numbers n WHERE n.prefix=p.prefix)"

func setPrefix(ctx context.Context, tx *sql.Tx, name, prefix string) error {
	if prefix == "" || len(prefix) > 6 || prefix == "W" || strings.IndexFunc(prefix, func(r rune) bool { return r < 'A' || r > 'Z' }) >= 0 {
		return ErrInvalid
	}
	var issued, taken bool
	if err := tx.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT 1 FROM project_meta p WHERE p.name=? AND p.prefix<>? AND `+prefixIssued+`),
 EXISTS(SELECT 1 FROM project_meta WHERE prefix=? AND name<>?)`, name, prefix, prefix, name).Scan(&issued, &taken); err != nil {
		return err
	}
	if issued {
		return ErrPrefixIssued
	}
	if taken {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, "UPDATE project_meta SET prefix=? WHERE name=?", prefix, name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO work_counters(prefix,next) VALUES(?,1)", prefix)
	return err
}

// A rename onto a new name moves the Work settings. A merge keeps the
// destination settings, the union of pages and the earlier pin position.
func mergeProject(ctx context.Context, tx *sql.Tx, from, to string) error {
	added, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO projects(name) VALUES (?)", to)
	if err != nil {
		return err
	}
	n, err := added.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		if _, err = tx.ExecContext(ctx, "UPDATE project_meta SET name=? WHERE name=?", to, from); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO page_projects(page,project) SELECT page,? FROM page_projects WHERE project=?", to, from); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_pins(name,seq) SELECT ?,seq FROM project_pins WHERE name=?
 ON CONFLICT(name) DO UPDATE SET seq=MIN(project_pins.seq,excluded.seq)`, to, from)
	return err
}

func (s *Store) SetProjectPins(ctx context.Context, names []string) error {
	if len(names) > 20 {
		return ErrCapacity
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM project_pins"); err != nil {
		return err
	}
	for i, name := range names {
		if !ValidProject(name) || slices.Contains(names[:i], name) {
			return ErrInvalid
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO project_pins(name,seq) SELECT name,? FROM projects WHERE name=?", i+1, name)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrProjectNotFound
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO project_pin_choice(chosen) VALUES(1)"); err != nil {
		return err
	}
	return tx.Commit()
}
