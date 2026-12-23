package door

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
)

const describeID = 32

type rail struct {
	Label string  `json:"label"`
	Icon  string  `json:"icon"`
	Path  string  `json:"path"`
	Order *uint16 `json:"order"`
}
type count struct {
	Value *uint16 `json:"value"`
	Kind  string  `json:"kind"`
}
type link struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
}
type menuItem struct {
	link
	Group *string `json:"group,omitzero"`
	Count *count  `json:"count,omitzero"`
}
type home struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path"`
}
type navigation struct {
	Rail     rail       `json:"rail"`
	Menu     []menuItem `json:"menu"`
	Settings []link     `json:"settings"`
	Entry    *string    `json:"entry,omitzero"`
}
type extraModule struct {
	navigation
	ID            string  `json:"id"`
	RootAppFamily *string `json:"rootAppFamily,omitzero"`
}
type display struct {
	navigation
	NeedsYou *uint16 `json:"needsYou,omitzero"`
	Home     []home  `json:"home,omitzero"`
	HomePage *string `json:"homePage,omitzero"`
}
type declaration struct {
	display
	Version uint8         `json:"version"`
	Modules []extraModule `json:"modules"`
	// Hub says that the extension takes other people than the owner.
	Hub bool `json:"hub,omitzero"`
}
type module struct {
	display
	Extension     string `json:"extension"`
	Module        string `json:"module,omitzero"`
	RootAppFamily string `json:"rootAppFamily,omitzero"`
}

func label(s string, n int) bool {
	if s == "" || utf8.RuneCountInString(s) > n {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) || c == 0x61c || c == 0x200e || c == 0x200f || c >= 0x202a && c <= 0x202e || c >= 0x2066 && c <= 0x2069 {
			return false
		}
	}
	return true
}
func slug(s string) bool {
	return s != "" && strings.IndexFunc(s, func(c rune) bool { return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') }) < 0
}
func displayPath(s string) bool {
	if !strings.HasPrefix(s, "/") || len(s) > 256 || strings.Contains(s, "//") || slices.Contains(strings.Split(s, "/"), "..") {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._~/-", c)) {
			return false
		}
	}
	return true
}

type ids map[string]bool

func (i ids) add(s string) bool {
	if len(s) > describeID || !slug(s) || i[s] {
		return false
	}
	i[s] = true
	return true
}
func (n *navigation) valid() bool {
	r := &n.Rail
	if !label(r.Label, 16) || !displayPath(r.Path) || r.Order == nil || *r.Order > 999 || !slug(r.Icon) || n.Menu == nil || n.Settings == nil || len(n.Menu) > 24 || len(n.Settings) > 16 {
		return false
	}
	seen := ids{}
	for _, m := range n.Menu {
		if !seen.add(m.ID) || !label(m.Label, 40) || !displayPath(m.Path) || m.Group != nil && !label(*m.Group, 24) {
			return false
		}
		if c := m.Count; c != nil && (c.Value == nil || *c.Value > 9999 || c.Kind != "plain" && c.Kind != "needs-you") {
			return false
		}
	}
	seen = ids{}
	for _, m := range n.Settings {
		if !seen.add(m.ID) || !label(m.Label, 40) || !displayPath(m.Path) {
			return false
		}
	}
	switch r.Icon {
	case "house", "file-text", "monitor-smartphone", "users", "chart-column", "search", "settings", "box", "palette":
	default:
		r.Icon = "box"
	}
	if n.Entry != nil && (!displayPath(*n.Entry) || !strings.HasSuffix(*n.Entry, ".js")) {
		n.Entry = nil
	}
	return true
}
func description(data []byte) (declaration, bool) {
	var d declaration
	if len(data) > 16384 || json.Unmarshal(data, &d, json.RejectUnknownMembers(true)) != nil {
		return d, false
	}
	// Optional fields may be absent but cannot be null.
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	for dec.PeekKind() != 0 {
		t, err := dec.ReadToken()
		if err != nil || t.Kind() == 'n' {
			return d, false
		}
	}
	if d.Version != 1 || !d.valid() || d.NeedsYou != nil && *d.NeedsYou > 9999 || len(d.Home) > 8 || d.HomePage != nil && !displayPath(*d.HomePage) || len(d.Modules) > 1 {
		return d, false
	}
	seen := ids{}
	for _, h := range d.Home {
		if !seen.add(h.ID) || !label(h.Title, 40) || !displayPath(h.Path) {
			return d, false
		}
	}
	for i := range d.Modules {
		m := &d.Modules[i]
		if !m.valid() || len(m.ID) > describeID || !slug(m.ID) || m.RootAppFamily != nil && !RootAppFamily(*m.RootAppFamily) {
			return d, false
		}
	}
	return d, true
}

// Never mutate cached slices or resolve script authority at an app root.
func (m module) resolve(origin, base string) module {
	mountPath := origin + strings.TrimSuffix(base, "/")
	nav := func(p string) string {
		if m.RootAppFamily != "" && mount.AppFamily(p, m.RootAppFamily) {
			return origin + p
		}
		return mountPath + p
	}
	m.Rail.Path = nav(m.Rail.Path)
	m.Menu = slices.Clone(m.Menu)
	for i, v := range m.Menu {
		m.Menu[i].Path = nav(v.Path)
	}
	m.Settings = slices.Clone(m.Settings)
	for i, v := range m.Settings {
		m.Settings[i].Path = nav(v.Path)
	}
	m.Home = slices.Clone(m.Home)
	for i, v := range m.Home {
		m.Home[i].Path = mountPath + v.Path
	}
	if m.HomePage != nil {
		m.HomePage = new(mountPath + *m.HomePage)
	}
	if m.Entry != nil {
		m.Entry = new(mountPath + *m.Entry)
	}
	return m
}
