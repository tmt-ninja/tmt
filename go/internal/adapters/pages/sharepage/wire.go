package sharepage

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const NameLength = 64

type GivenAddress struct {
	ID   string `json:"id"`
	Hash string `json:"hash"`
	Edit bool   `json:"edit"`
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

// ValidPersonName admits what a person or an agent is called, on one line.
func ValidPersonName(name string) bool {
	return utf8.ValidString(name) && name != "" && strings.TrimSpace(name) == name && utf8.RuneCountInString(name) <= NameLength && !strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) })
}

// ReadAddresses takes addresses that open with a secret.
func ReadAddresses(page string, given []GivenAddress) (hashes [][32]byte, list []colabpage.Address, err error) {
	return readAddresses(page, given, func(g GivenAddress) bool {
		return g.Kind == colabpage.BrowserAddress && g.Name == "" || g.Kind == colabpage.MCPAddress && (g.Name == "" || ValidPersonName(g.Name))
	})
}

// ReadGrants takes what a hosted service opens a page with: people who sign in,
// and never a secret.
func ReadGrants(page string, given []GivenAddress) (hashes [][32]byte, list []colabpage.Address, err error) {
	return readAddresses(page, given, func(g GivenAddress) bool { return g.Kind == colabpage.PersonAddress && ValidPersonName(g.Name) })
}

func readAddresses(page string, given []GivenAddress, takes func(GivenAddress) bool) (hashes [][32]byte, list []colabpage.Address, err error) {
	now := uint64(time.Now().UnixMilli())
	for _, g := range given {
		hash, ok := colabmodel.Binary(g.Hash, 32)
		if !ok || len(hash) != 32 || !colabmodel.ValidGeneratedID(g.ID) || !takes(g) {
			return nil, nil, ErrInvalid
		}
		hashes = append(hashes, [32]byte(hash))
		list = append(list, colabpage.Address{ID: g.ID, Page: page, Edit: g.Edit, Kind: g.Kind, Name: g.Name, Made: now})
	}
	return hashes, list, nil
}

// GuestFrame is all that a guest's tab sends.
type GuestFrame struct {
	Type   string `json:"type"`
	Writer string `json:"writer,omitzero"`
	Fresh  bool   `json:"fresh,omitzero"`
	// Change is a page-change, and Comment a comment with its Operation.
	Change    json.RawMessage        `json:"change,omitzero"`
	Operation string                 `json:"operation,omitzero"`
	Comment   colabpage.GuestComment `json:"comment,omitzero"`
	// Name is who comments through an address.
	Name string `json:"name,omitzero"`
}

// PageJoined answers a join. A page without a store of its own has only Stored
// false, and the tab goes on with the signed updates.
type PageJoined struct {
	Stored   bool                        `json:"stored"`
	Revision uint64                      `json:"revision,omitempty"`
	Last     uint64                      `json:"last,omitempty"`
	Known    bool                        `json:"known,omitempty"`
	Page     *colabschema.PageState      `json:"page,omitempty"`
	Missed   []colabschema.AppliedChange `json:"missed,omitempty"`
	Earlier  bool                        `json:"earlier,omitempty"` // it may ask for what left the page
	// ChangeBytes is the most that a change may take in parts, for a tab that may
	// change the page. A tab sends a change whole to a host that does not say it.
	ChangeBytes int `json:"changeBytes,omitempty"`
	// Splits says that a change may have a split, and Follows.
	Splits bool `json:"splits,omitempty"`
}

// PageChange reads a change after the outer decoder rejected duplicate keys.
// The schema needs each number as written.
func PageChange(raw json.RawMessage) (c colabschema.PageChange, err error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(&c) != nil || c.Number == 0 {
		return c, ErrInvalid
	}
	return c, nil
}
