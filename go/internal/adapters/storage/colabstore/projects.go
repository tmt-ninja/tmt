package colabstore

import (
	"context"
	"database/sql"
	"slices"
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
