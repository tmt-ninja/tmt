// Package shares keeps what this computer shares: the workspaces a page can go
// to, with their keys, and the pages that are in one, with their addresses. It
// also speaks to the share service of a workspace.
package shares

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

// The file is private because it holds the keys and the addresses.
const (
	fileName  = "shares.json"
	fileBytes = 4 << 20
)

var (
	ErrName        = errors.New("a workspace name is 1 to 40 lowercase letters, digits and hyphens")
	ErrUnfinished  = errors.New("the hosted share service is not finished")
	ErrAddress     = errors.New("a workspace address is on this computer, or https for a hosted one")
	ErrKey         = errors.New("a workspace key is 32 bytes in base64url")
	ErrTaken       = errors.New("there is a workspace with this name")
	ErrUnknown     = errors.New("there is no workspace with this name")
	ErrNoWorkspace = errors.New("there is no workspace")
	ErrInUse       = errors.New("this workspace has a page, or may still have one")
)

// Workspace is one share service. Key is its owner key.
type Workspace struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Key     string `json:"key"`
	// Hosted is a service on the internet, which takes a page in pieces.
	Hosted bool `json:"hosted,omitempty"`
	// Unmade is a hosted service that never answered yet, and Next the key that
	// the service is being given. Until it takes that, nobody can say which it has.
	Unmade bool   `json:"unmade,omitempty"`
	Next   string `json:"next,omitempty"`
	// Takes is a service of another computer that a person moves here. Until it took
	// this one's key, that one shares there.
	Takes bool `json:"takes,omitempty"`
	// Closed is a hosted service that a person shut down.
	Closed bool `json:"closed,omitempty"`
	// Registration is this computer's number at a hosted service, which takes no
	// other. Each change of the whole service raises it; 0 is none.
	Registration uint64 `json:"registration,omitempty"`
	// Raised is the number that a change of the whole service puts there. It takes
	// the place of Registration once the service answered to it.
	Raised uint64 `json:"raised,omitempty"`
	// Access is what a hosted service is closed with.
	Access *Access `json:"access,omitempty"`
}

// Workspaces is the list, with the one that a share goes to when none is named.
type Workspaces struct {
	List    []Workspace `json:"workspaces"`
	Default string      `json:"default"`
	Pages   []Page      `json:"pages,omitempty"`
	// Unconfirmed are earlier shares of pages that are open here again. Their
	// service never said that nobody can open them.
	Unconfirmed []Page `json:"unconfirmed,omitempty"`
	// Left are copies whose workspace a person removed all the same.
	Left []Left `json:"left,omitempty"`
}

// Left is a copy that may still be online and that nobody can close from here. It
// has no key and no secret, and stays until a person clears it.
type Left struct {
	Page      string    `json:"page"`
	Title     string    `json:"title,omitempty"`
	Workspace string    `json:"workspace"`
	Remote    string    `json:"remote"`
	Address   string    `json:"address"`
	At        time.Time `json:"at"`
	Answer    string    `json:"answer"` // what its service said last
}

// Find returns the named workspace, or the default one without a name. It never
// returns another one instead.
func (w Workspaces) Find(name string) (Workspace, error) {
	if len(w.List) == 0 {
		return Workspace{}, ErrNoWorkspace
	}
	if name == "" {
		name = w.Default
	}
	i := w.index(name)
	if i < 0 {
		return Workspace{}, ErrUnknown
	}
	return w.List[i], nil
}

func (w Workspaces) index(name string) int {
	return slices.IndexFunc(w.List, func(x Workspace) bool { return x.Name == name })
}

// Ready reports ErrUnfinished while a deployment has to be done again first.
func (w Workspace) Ready() error {
	if w.Unmade || w.Next != "" {
		return ErrUnfinished
	}
	return nil
}

// Host is what a hosted workspace's address names.
func (w Workspace) Host() string { return strings.TrimPrefix(w.Address, "https://") }

// Hosting changes a hosted workspace.
func (w *Workspaces) Hosting(name string, change func(*Workspace)) error {
	i := w.index(name)
	if i < 0 || !w.List[i].Hosted {
		return ErrUnknown
	}
	change(&w.List[i])
	return nil
}

// Uses returns the pages that a workspace has or may still have.
func (w Workspaces) Uses(name string) []string {
	return idsIn(name, slices.Concat(w.Pages, w.Unconfirmed))
}

// Active returns the pages that are shared in a workspace now.
func (w Workspaces) Active(name string) []string { return idsIn(name, w.Pages) }

func idsIn(name string, pages []Page) (ids []string) {
	for _, p := range pages {
		if p.Workspace == name && !slices.Contains(ids, p.ID) {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// HostedFolder is where a hosted workspace's program is kept, so that it can be
// shut down without building it again.
func HostedFolder(root, name string) (string, error) {
	if !validName.MatchString(name) {
		return "", ErrName
	}
	layout, err := extstate.OpenLayout(root, "colab", []string{fileName})
	if err != nil {
		return "", err
	}
	return filepath.Join(layout.Directory, "hosted", name), nil
}

// Add takes in a workspace. The first one becomes the default.
func (w *Workspaces) Add(x Workspace) error {
	if !validName.MatchString(x.Name) {
		return ErrName
	}
	check := loopback
	if x.Hosted {
		check = hostAddress
	}
	address, err := check(x.Address)
	if err != nil {
		return err
	}
	if key, ok := colabmodel.Binary(x.Key, 32); !ok || len(key) != 32 {
		return ErrKey
	}
	if w.index(x.Name) >= 0 {
		return ErrTaken
	}
	x.Address = address
	w.List = append(w.List, x)
	if len(w.List) == 1 {
		w.Default = x.Name
	}
	return nil
}

// Remove forgets a workspace. When it was the default and others are left, a
// person names the next one, so that no page goes to one they did not choose. left
// are the copies that the person leaves there, and any other one keeps it.
func (w *Workspaces) Remove(name string, left ...Left) error {
	i := w.index(name)
	if i < 0 {
		return ErrUnknown
	}
	// Without its key nobody could end the addresses, take the text home or
	// delete a copy. A service that does not answer may still have one.
	in := func(p Page) bool { return p.Workspace == name }
	named := func(p Page) func(Left) bool { return func(x Left) bool { return x.Remote == p.Remote } }
	if slices.ContainsFunc(w.Pages, in) || slices.ContainsFunc(w.Unconfirmed, func(p Page) bool { return in(p) && !slices.ContainsFunc(left, named(p)) }) {
		return ErrInUse
	}
	for _, p := range w.Unconfirmed {
		if in(p) {
			w.Left = append(w.Left, left[slices.IndexFunc(left, named(p))])
		}
	}
	w.Unconfirmed = slices.DeleteFunc(w.Unconfirmed, in)
	w.List = slices.Delete(w.List, i, i+1)
	if w.Default == name {
		w.Default = ""
		if len(w.List) == 1 {
			w.Default = w.List[0].Name
		}
	}
	return nil
}

func (w *Workspaces) SetDefault(name string) error {
	if w.index(name) < 0 {
		return ErrUnknown
	}
	w.Default = name
	return nil
}

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// loopback accepts http://HOST:PORT on this computer and nothing after it.
func loopback(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", ErrAddress
	}
	ip, port := net.ParseIP(u.Hostname()), u.Port()
	if n, err := strconv.ParseUint(port, 10, 16); ip == nil || !ip.IsLoopback() || err != nil || n == 0 {
		return "", ErrAddress
	}
	return "http://" + net.JoinHostPort(ip.String(), port), nil
}

// Read returns the workspaces of the TMT data folder at root.
func Read(root string) (Workspaces, error) {
	layout, err := extstate.ExistingLayout(root, "colab", []string{fileName})
	if err != nil || layout == nil {
		return Workspaces{}, err
	}
	doc, err := document(root, layout)
	if err != nil {
		return Workspaces{}, err
	}
	raw, err := doc.Read()
	if err != nil {
		return Workspaces{}, err
	}
	return parse(raw)
}

// Change changes the workspaces and stores them, or neither.
func Change(ctx context.Context, root string, change func(*Workspaces) error) (Workspaces, error) {
	var w Workspaces
	layout, err := extstate.OpenLayout(root, "colab", []string{fileName})
	if err != nil {
		return w, err
	}
	doc, err := document(root, layout)
	if err != nil {
		return w, err
	}
	err = doc.Update(ctx, func(current []byte) ([]byte, error) {
		var err error
		if w, err = parse(current); err != nil {
			return nil, err
		}
		if err = change(&w); err != nil {
			return nil, err
		}
		return json.Marshal(w)
	})
	return w, err
}

func document(root string, layout *extstate.Layout) (*extstate.Document, error) {
	doc, err := extstate.New(root, filepath.Join(layout.Directory, fileName), fileBytes, "the same tmt page share workspace command")
	if err == nil {
		doc.PublishMode = 0600
	}
	return doc, err
}

func parse(raw []byte) (w Workspaces, err error) {
	if raw != nil {
		err = json.Unmarshal(raw, &w)
	}
	return w, err
}

// Raise prepares a change of the whole service where the number there holds now, and
// returns the number that the change puts there. No two changes have the same one, so
// a slow one never passes for a later one. The clock is in it, so that another
// computer's is higher without asking for this one.
func (w *Workspace) Raise(now time.Time, there uint64) uint64 {
	w.Registration = max(w.Registration, there)
	w.Raised = max(w.Registration, w.Raised, uint64(now.Unix())-1) + 1
	return w.Raised
}

// Took notes that the service answered to a number, and reports whether no later
// change has begun here since.
func (w *Workspace) Took(number uint64) bool {
	w.Registration = max(w.Registration, number)
	if w.Raised > number {
		return false
	}
	w.Raised = 0
	return w.Registration == number
}

// Number is what the next deployment puts there.
func (w Workspace) Number() uint64 {
	return max(w.Raised, w.Registration, 1)
}
