package colabstore

import (
	"context"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const (
	// shortPrefix is the fewest characters of a page ID that name a page.
	shortPrefix = 8
	// MaxNamedPages bounds one lookup.
	MaxNamedPages = 20
)

// NamedPage is a page a selector names. A deleted one keeps its ID and number,
// so that neither ever opens another page.
type NamedPage struct {
	ID      string `json:"pageId"`
	Deleted bool   `json:"deleted"`
	// WorkNumber stays owner-side.
	WorkNumber string `json:"-"`
}

// NamedPages are the pages, deleted ones included, that a work number or the
// start of a page ID names, in ID order. More tells that the list was cut.
type NamedPages struct {
	Pages []NamedPage `json:"pages"`
	More  bool        `json:"more"`
}

func (s *Store) NamedPages(ctx context.Context, key *Keyring, selector string) (*NamedPages, error) {
	var named *NamedPages
	err := s.Consistent(ctx, key, func(r *Reading) (err error) {
		named, err = r.NamedPages(ctx, selector)
		return err
	})
	return named, err
}

func (r *Reading) NamedPages(ctx context.Context, selector string) (*NamedPages, error) {
	out := &NamedPages{Pages: []NamedPage{}}
	where, args := "p.page>=?1 AND p.page<?1||'~'", []any{selector}
	if number := WorkNumber(selector); number != "" {
		prefix, digits, _ := strings.Cut(number, "-")
		n, err := strconv.ParseInt(digits, 10, 64)
		if err != nil {
			return out, nil
		}
		where, args = "w.prefix=? AND w.n=?", []any{prefix, n}
	} else if len(selector) < shortPrefix {
		return out, nil
	}
	// No ID holds a character after "~", so the range is every ID that starts so.
	rows, err := r.tx.QueryContext(ctx, "SELECT p.page,COALESCE(w.prefix||'-'||w.n,'') FROM pages p LEFT JOIN work_numbers w ON w.item=p.page WHERE "+where+" ORDER BY p.page LIMIT "+strconv.Itoa(MaxNamedPages+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p NamedPage
		if err := rows.Scan(&p.ID, &p.WorkNumber); err != nil {
			return nil, err
		}
		if !colabmodel.ValidGeneratedID(p.ID) {
			return nil, ErrInvalid
		}
		out.Pages = append(out.Pages, p)
	}
	if err := rows.Err(); err != nil || len(out.Pages) == 0 {
		return out, err
	}
	if out.More = len(out.Pages) > MaxNamedPages; out.More {
		out.Pages = out.Pages[:MaxNamedPages]
	}
	log, err := readMembership(ctx, r.tx, r.key)
	if err != nil {
		return nil, err
	}
	for i := range out.Pages {
		out.Pages[i].Deleted = log.Deleted(out.Pages[i].ID)
	}
	return out, nil
}

// ShortID is the start of a listed page's ID that names no other page, deleted
// ones included.
func (c *Catalog) ShortID(id string) string {
	if p := c.page(id); p != nil {
		return id[:max(shortPrefix, p.ShortLength)]
	}
	return id
}

// Number is a listed page's work number, or "" when none was issued.
func (c *Catalog) Number(id string) string {
	if p := c.page(id); p != nil {
		return p.WorkNumber
	}
	return ""
}

func (c *Catalog) page(id string) *CatalogPage {
	if c != nil {
		for i := range c.Pages {
			if c.Pages[i].ID == id {
				return &c.Pages[i]
			}
		}
	}
	return nil
}
