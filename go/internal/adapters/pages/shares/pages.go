package shares

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

var (
	ErrShared    = errors.New("the page is shared already")
	ErrNotShared = errors.New("the page is not shared")
	ErrNoAddress = errors.New("the page has no such address")
	// ErrNoPerson reports a hosted service that was not told who signs in there.
	ErrNoPerson = errors.New("the hosted share service does not know who may sign in")
	// ErrSignIn reports that a hosted service opens pages by a sign-in alone.
	ErrSignIn = errors.New("a hosted share service has no links")
)

// How far a page has come. It is stored before each step, so whatever is cut off
// can be done again.
const (
	Starting = "starting" // it may be in the service
	Shared   = "shared"
	Stopping = "stopping" // its addresses have ended; the text is not home yet
	AtHome   = "home"     // all is home and open here; the service still has the closed copy
)

// Kinds of address.
const (
	Browser = "browser"
	MCP     = "mcp"
	Person  = "person" // of a hosted service: whoever signs in there as that person
)

// Page is a local page that is shared. Its text is in the service, as the page
// Remote.
type Page struct {
	ID        string    `json:"id"`
	Workspace string    `json:"workspace"`
	Remote    string    `json:"remote"`
	State     string    `json:"state"`
	Addresses []Address `json:"addresses"`
	// By is who shared it, for the list of a hosted service.
	By    string `json:"by,omitempty"`
	Saved string `json:"saved,omitempty"` // the new page that has the text, if not this one
	// Comments are the new pages with the comments that found no room beside the text.
	Comments []string `json:"comments,omitempty"`
}

// Address opens a shared page. The service has only the hash of Secret.
type Address struct {
	ID     string `json:"id"`
	Edit   bool   `json:"edit"`
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	Secret string `json:"secret,omitempty"`
	// Person stands in the place of a secret: see Access.
	Person string `json:"person,omitempty"`
}

// NewAddress makes an address with a secret of its own.
func NewAddress(kind string, edit bool, name string) Address {
	return Address{ID: colabmodel.NewGeneratedID(), Edit: edit, Kind: kind, Name: name, Secret: NewKey()}
}

// FirstAddress is what a page is shared with. A hosted service has no address
// with a secret: there it is the one person who signs in.
func (w Workspace) FirstAddress() (Address, error) {
	if !w.Hosted {
		return NewAddress(Browser, true, ""), nil
	}
	if w.Access == nil || w.Access.Person == "" || w.Access.Name == "" {
		return Address{}, ErrNoPerson
	}
	return Address{ID: colabmodel.NewGeneratedID(), Edit: true, Kind: Person, Name: w.Access.Name, Person: w.Access.Person}, nil
}

// NewKey returns 256 random bits, for an address or for the owner of a hosted service.
func NewKey() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // it never fails
	return base64.RawURLEncoding.EncodeToString(raw)
}

// hash is what the service keeps of an address.
func (a Address) hash() string {
	if a.Kind == Person {
		return a.Person
	}
	secret, _ := colabmodel.Binary(a.Secret, 32)
	sum := sha256.Sum256(secret)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// URL is where a page opens. Whoever has one of the local share can use it. That
// of a hosted service holds no secret.
func (p Page) URL(w Workspace, a Address) string {
	switch a.Kind {
	case Person:
		return w.Address + "/" + p.Remote
	case MCP:
		return w.Address + "/mcp/" + p.Remote + "/" + a.Secret
	}
	return w.Address + "/" + p.Remote + "#" + a.Secret
}

// Address returns one of the page's addresses.
func (p Page) Address(id string) (Address, error) {
	i := slices.IndexFunc(p.Addresses, func(a Address) bool { return a.ID == id })
	if i < 0 {
		return Address{}, ErrNoAddress
	}
	return p.Addresses[i], nil
}

// Page returns what is known of a shared page.
func (w Workspaces) Page(id string) (Page, error) {
	i := slices.IndexFunc(w.Pages, func(p Page) bool { return p.ID == id })
	if i < 0 {
		return Page{}, ErrNotShared
	}
	return w.Pages[i], nil
}

// Put stores a page as it is now.
func (w *Workspaces) Put(p Page) {
	i := slices.IndexFunc(w.Pages, func(x Page) bool { return x.ID == p.ID })
	if i < 0 {
		w.Pages = append(w.Pages, p)
	} else {
		w.Pages[i] = p
	}
}

// Forget drops a page that is no longer shared.
func (w *Workspaces) Forget(id string) {
	w.Pages = slices.DeleteFunc(w.Pages, func(p Page) bool { return p.ID == id })
}

// Leave opens a page here again, and remembers which page its service still has or
// may have. AtHome tells that nobody can open that one.
func (w *Workspaces) Leave(p Page) {
	w.Forget(p.ID)
	p.Addresses = nil
	w.Unconfirmed = append(w.Unconfirmed, p)
}

// Earlier returns the unconfirmed shares of a page.
func (w Workspaces) Earlier(id string) []Page {
	return slices.DeleteFunc(slices.Clone(w.Unconfirmed), func(p Page) bool { return p.ID != id })
}

// Confirm drops an unconfirmed share that has ended.
func (w *Workspaces) Confirm(p Page) {
	w.Unconfirmed = slices.DeleteFunc(w.Unconfirmed, func(x Page) bool { return x.Remote == p.Remote })
}

// LeftOf returns the copies of a page that may still be online.
func (w Workspaces) LeftOf(id string) []Left {
	return slices.DeleteFunc(slices.Clone(w.Left), func(x Left) bool { return x.Page != id })
}

// Clear forgets them.
func (w *Workspaces) Clear(id string) {
	w.Left = slices.DeleteFunc(w.Left, func(x Left) bool { return x.Page == id })
}
