package colabstore

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// agentPagesSQL remembers who archived a page or brought it back last (#9613):
// the sync of the agents' pages, or a person. Each mark is written in the
// transaction of the statement that it is about. Other builds can ignore the
// table. It has only pages that the sync archived at some time. Of any other
// page the signed log says whether it was ever archived.
const agentPagesSQL = "CREATE TABLE IF NOT EXISTS agent_pages(page TEXT PRIMARY KEY, state TEXT NOT NULL) WITHOUT ROWID"

const (
	agentArchived = "archived" // by the sync, which may bring it back
	agentRestored = "restored" // by the sync, which may archive it again
	agentKept     = "kept"     // a person decided, and the sync leaves it
)

// ErrAgentPageKept says that the sync may not archive this page or bring it back.
var ErrAgentPageKept = errors.New("COLAB_AGENT_PAGE_KEPT")

// ArchiveAgentPage archives a page that no agent has any more. It refuses one
// that a person archived or brought back before, and one that anything in the
// space belongs to. The caller checks the content and the other stores.
func (s *Store) ArchiveAgentPage(ctx context.Context, key *Keyring, base *PageSnapshot, statement *colabmodel.StatementEnvelope, operation string) ([]byte, error) {
	return s.transition(ctx, key, base, statement, nil, operation, nil, agentArchived, func(tx *sql.Tx, a *colabmodel.Authority) error {
		return mayArchiveAgent(ctx, tx, a)
	})
}

// RestoreAgentPage brings back a page that the sync archived.
func (s *Store) RestoreAgentPage(ctx context.Context, key *Keyring, base *PageSnapshot, statement *colabmodel.StatementEnvelope, operation string) ([]byte, error) {
	return s.transition(ctx, key, base, statement, nil, operation, nil, agentRestored, func(tx *sql.Tx, a *colabmodel.Authority) error {
		state, err := agentMark(ctx, tx, a.Page)
		if err == nil && state != agentArchived {
			err = ErrAgentPageKept
		}
		return err
	})
}

// AgentPageUnused asks what ArchiveAgentPage asks, and changes nothing.
func (s *Store) AgentPageUnused(ctx context.Context, p *PageSnapshot) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	err = mayArchiveAgent(ctx, tx, p.Authority)
	if errors.Is(err, ErrAgentPageKept) {
		return false, nil
	}
	return err == nil, err
}

// AgentArchived reports whether it was the sync that archived this page.
func (s *Store) AgentArchived(ctx context.Context, page string) (bool, error) {
	state, err := agentMark(ctx, s.db, page)
	return state == agentArchived, err
}

func mayArchiveAgent(ctx context.Context, tx *sql.Tx, a *colabmodel.Authority) error {
	state, err := agentMark(ctx, tx, a.Page)
	if err != nil {
		return err
	}
	// The signed log also knows the pages that a person brought back before
	// there were marks, and by a release that writes none.
	if state != agentRestored && a.WasArchived() {
		return ErrAgentPageKept
	}
	used, err := pageUsed(ctx, tx, a.Page)
	if err == nil && used {
		err = ErrAgentPageKept
	}
	return err
}

func agentMark(ctx context.Context, q rowQuerier, page string) (state string, err error) {
	there, err := hasAgentPages(ctx, q)
	if err != nil || !there {
		return "", err
	}
	err = q.QueryRowContext(ctx, "SELECT state FROM agent_pages WHERE page=?", page).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return state, err
}

// hasAgentPages is false in a space that only an earlier build has opened.
func hasAgentPages(ctx context.Context, q rowQuerier) (there bool, err error) {
	err = q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='agent_pages')").Scan(&there)
	return there, err
}

// setAgentMark notes a person's decision only about a page that has a mark.
func setAgentMark(ctx context.Context, tx *sql.Tx, page, state string) error {
	if state == agentKept {
		there, err := hasAgentPages(ctx, tx)
		if err == nil && there {
			_, err = tx.ExecContext(ctx, "UPDATE agent_pages SET state=? WHERE page=?", state, page)
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, agentPagesSQL); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO agent_pages VALUES(?,?) ON CONFLICT(page) DO UPDATE SET state=excluded.state", page, state)
	return err
}

// plainTables are the tables whose rows do not say that anything belongs to a
// page. Every page has the first ones, the next only remember something that
// can be computed again, and the last name no page. What the content and
// own streams hold is read from the page itself.
var plainTables = []string{
	"pages", "streams", "receipts", "checkpoints", "epoch_secrets", "wraps", "baselines", "owner_operations", "agent_pages",
	"page_titles", "page_views", "page_usage", "work_status_cache", "page_auto_cleaned",
	"owner_state", "membership_log", "recipients", "devices", "device_registrations", "link_admissions", "projects",
	"project_pins", "project_pin_choice", "work_counters", "work_release_facts", "work_release_checks", "recovery_operations",
}

// pageUsed reports whether anything in the space beside its content belongs to
// a page. A table that is not known here counts, so a later one keeps the page
// until somebody decides about it.
func pageUsed(ctx context.Context, tx *sql.Tx, page string) (used bool, err error) {
	names, err := catalogNames(ctx, tx, "SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\'")
	if err != nil {
		return true, err
	}
	for _, name := range names {
		if slices.Contains(plainTables, name) {
			continue
		}
		query, args := "", []any{page}
		switch name {
		case "work_numbers": // every page has a number; one of a part of it is work
			query = "SELECT EXISTS(SELECT 1 FROM work_numbers WHERE item LIKE ?||':%')"
		case "work_observed", "work_title_exclusions":
			query, args = "SELECT EXISTS(SELECT 1 FROM "+name+" WHERE item=? OR item LIKE ?||':%')", []any{page, page}
		case "project_meta": // where a page stands in the order of a project
			query = "SELECT EXISTS(SELECT 1 FROM project_meta WHERE instr(order_items,?)>0)"
		default:
			var column bool
			if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='page')", name).Scan(&column); err != nil {
				return true, err
			}
			query = `SELECT EXISTS(SELECT 1 FROM "` + strings.ReplaceAll(name, `"`, `""`) + `"`
			if column {
				query += " WHERE page=?"
			} else {
				args = nil
			}
			query += ")"
		}
		if err = tx.QueryRowContext(ctx, query, args...).Scan(&used); err != nil || used {
			return true, err
		}
	}
	err = tx.QueryRowContext(ctx, "SELECT history_reclaimed_at_ms IS NOT NULL FROM pages WHERE page=?", page).Scan(&used)
	return used || err != nil, err
}
