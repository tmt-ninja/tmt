package page

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

type occurrence struct {
	Chat      bool   `json:"chat"`
	RecordKey string `json:"recordKey"`
	Author    string `json:"author"`
	At        uint64 `json:"at"`
}

func compareOccurrence(a, b occurrence) int {
	return cmp.Or(cmp.Compare(a.At, b.At), strings.Compare(a.RecordKey, b.RecordKey))
}

type Resource struct {
	Key      string     `json:"key"`
	Title    string     `json:"title"`
	Group    string     `json:"group"`
	Target   Object     `json:"target"`
	First    occurrence `json:"first"`
	Latest   occurrence `json:"latest"`
	Metadata Object     `json:"metadata,omitempty"`
}

// Resources indexes only the live conversation projection, never page HTML.
func (v *View) Resources(base string) []Resource {
	return v.Conversations().resources(base, object(object(object(v.Content["meta"])["resources"])["entries"]))
}

func (c Conversations) resources(base string, overrides Object) []Resource {
	rows := map[string]*Resource{}
	add := func(r Resource, at occurrence) {
		meta := object(overrides[r.Key])
		if r.Key == "" || meta["removed"] == true {
			return
		}
		r.First, r.Latest = at, at
		if prev := rows[r.Key]; prev != nil {
			if compareOccurrence(at, prev.First) < 0 {
				prev.First = at
			}
			if compareOccurrence(at, prev.Latest) <= 0 {
				return
			}
			r.First = prev.First
		}
		r.Metadata = meta
		if meta["pinned"] == true {
			r.Group = "pinned"
		}
		r.Title = cmp.Or(str(meta["title"]), str(object(meta["agentTitle"])["value"]), r.Title)
		rows[r.Key] = &r
	}
	links := func(body string, at occurrence) {
		colabschema.ResourceLinks(body, func(raw string) bool {
			return len(utf16.Encode([]rune(raw))) <= 2048 && !strings.HasPrefix(raw, "colab://") && c.destination(base, raw).Key != ""
		}, func(raw, label string) {
			r := c.destination(base, raw)
			if label != "" {
				r.Title = label
			}
			add(r, at)
		})
	}
	replies := map[string][]*Ask{}
	for i := range c.Asks {
		a := &c.Asks[i]
		if a.Thread != "" {
			if a.Reply != nil {
				replies[a.Thread] = append(replies[a.Thread], a)
			}
			continue
		}
		if a.intentOnly {
			continue
		}
		at := occurrence{true, "ask:" + a.Writer + ":" + a.OperationID, a.DeviceName, a.IssuedAt}
		links("[remote: "+a.DeviceName+"]\n"+a.Message, at)
		if a.Reply != nil {
			links(a.Reply.Body, occurrence{true, "reply:" + a.Writer + ":" + a.OperationID, a.AgentName, a.IssuedAt})
		}
	}
	for _, t := range c.Threads {
		if t.Deleted {
			continue
		}
		chat := t.Id == t.Writer && t.Anchor == nil
		live := map[string]bool{}
		for _, m := range t.Comments {
			if m.Deleted {
				continue
			}
			live[m.Id] = true
			at := occurrence{chat, "comment:" + m.Writer + ":" + m.Id, author(m), integer(m.At)}
			links(m.Body, at)
			for _, a := range m.Attachments {
				add(Resource{Key: "attachment:" + sha([]byte(a.Id)), Title: a.Name, Group: "attachment", Target: Object{"kind": "attachment", "attachmentId": a.Id, "filename": a.Name, "message": Object{"writer": m.Writer, "id": m.Id}, "revision": m.Revision}}, at)
			}
		}
		for _, a := range replies[t.Id] {
			if slices.ContainsFunc(a.MessageIDs, func(id string) bool { return live[id] }) {
				links(a.Reply.Body, occurrence{chat, "reply:" + a.Writer + ":" + a.OperationID, a.AgentName, a.IssuedAt})
			}
		}
	}
	out := make([]Resource, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b Resource) int {
		return cmp.Or(compareOccurrence(b.Latest, a.Latest), strings.Compare(a.Key, b.Key))
	})
	return out
}

// pageResource names a page by a lower-case ID prefix or a work number in any
// letter case, keyed in its canonical form (#7677), as the browser's projection
// does: neither is looked up, so the key is the same on both sides.
func (c Conversations) pageResource(prefix, anchor string) Resource {
	if anchor != "" && !colabschema.ValidShellAnchor(anchor) {
		return Resource{}
	}
	if number := colabstore.WorkNumber(prefix); number != "" {
		prefix = number
	} else if !idPrefix(prefix) {
		return Resource{}
	}
	id := prefix
	if strings.HasPrefix(c.PageID, prefix) {
		id = c.PageID
	}
	key, _ := json.Marshal([]string{c.SpaceID, id, anchor})
	title := "/page/" + prefix
	if anchor != "" {
		title += "#" + anchor
	}
	return Resource{Key: "colab:" + sha(key), Group: "colab", Title: title, Target: Object{"kind": "colab", "page": id, "anchor": anchor}}
}

// idPrefix is a lower-case page ID prefix of at least eight characters.
func idPrefix(prefix string) bool {
	if len(prefix) < 8 || len(prefix) > 36 {
		return false
	}
	for i, b := range []byte(prefix) {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if b != '-' {
				return false
			}
		} else if !strings.ContainsRune("0123456789abcdef", rune(b)) {
			return false
		}
	}
	return true
}

var githubResource = regexp.MustCompile(`^/[^/]+/[^/]+/(issues|pull)/[0-9]+(/|$)`)
var dnsLabel = regexp.MustCompile(`^[a-z0-9-]+$`)
var numericHost = regexp.MustCompile(`^([0-9]+|0x[0-9a-f]*)$`)

// Only ordinary DNS names use normalized URL identity. Numeric hosts and
// internationalized spellings retain their authored bytes.
func ordinaryHost(host string) bool {
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	for _, part := range labels {
		if !dnsLabel.MatchString(part) || strings.HasPrefix(part, "xn--") {
			return false
		}
	}
	return !numericHost.MatchString(labels[len(labels)-1])
}

func resourcePath(raw string) string {
	parts := strings.Split(strings.TrimPrefix(raw, "/"), "/")
	out := parts[:0]
	for i, part := range parts {
		switch strings.ReplaceAll(strings.ToLower(part), "%2e", ".") {
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		case ".":
		default:
			out = append(out, part)
			continue
		}
		if i == len(parts)-1 {
			out = append(out, "")
		}
	}
	return "/" + strings.Join(out, "/")
}

func (c Conversations) destination(base, raw string) Resource {
	if len(raw) > 8192 || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '\ufeff' || r == '\\' }) {
		return Resource{}
	}
	if id, ok := strings.CutPrefix(raw, "colab://page/"); ok && colabmodel.ValidGeneratedID(id) {
		return c.pageResource(id, "")
	}
	if ref, ok := strings.CutPrefix(raw, "colab://block/"); ok {
		id, block, _ := strings.Cut(ref, "/")
		if colabmodel.ValidGeneratedID(id) && colabmodel.ValidGeneratedID(block) {
			return c.pageResource(id, "block-"+block)
		}
		return Resource{}
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" {
		return Resource{}
	}
	host := strings.ToLower(u.Hostname())
	relative := u.Scheme == "" && u.Host == ""
	if relative && !strings.HasPrefix(raw, "/page/") && !strings.HasPrefix(raw, "/p/") && !strings.HasPrefix(raw, "/colab/p/") {
		return Resource{}
	}
	if !relative {
		if strings.HasPrefix(u.Host, "[") {
			addr, e := netip.ParseAddr(host)
			if e != nil || !addr.Is6() || addr.Zone() != "" {
				return Resource{}
			}
			host = addr.String()
		} else if strings.ContainsFunc(host, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("._-", r)
		}) {
			return Resource{}
		}
		if host == "" || u.Scheme != "https" && (u.Scheme != "http" || host != "localhost" && host != "127.0.0.1" && host != "::1") {
			return Resource{}
		}
	}
	authority := u.Scheme + "://" + host
	if strings.Contains(host, ":") {
		authority = u.Scheme + "://[" + host + "]"
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return Resource{}
		}
		if !(u.Scheme == "https" && n == 443 || u.Scheme == "http" && n == 80) {
			authority += ":" + strconv.Itoa(int(n))
		}
	}
	withoutHash, hash, fragment := strings.Cut(raw, "#")
	withoutQuery, query, hasQuery := strings.Cut(withoutHash, "?")
	path := withoutQuery
	if !relative {
		_, tail, _ := strings.Cut(path, "://")
		_, path, _ = strings.Cut(tail, "/")
	}
	if !relative {
		path = resourcePath(path)
	}
	origin, _ := url.Parse(base)
	if relative || origin != nil && authority == origin.Scheme+"://"+strings.ToLower(origin.Host) {
		if query != "" {
			return Resource{}
		}
		for _, prefix := range []string{"/page/", "/p/", "/colab/p/"} {
			if id, ok := strings.CutPrefix(path, prefix); ok {
				anchor := strings.TrimPrefix(u.Fragment, "anchor=")
				if fragment && hash != "" && anchor == "" {
					return Resource{}
				}
				return c.pageResource(id, anchor)
			}
		}
		if relative {
			return Resource{}
		}
		if id, ok := strings.CutPrefix(path, "/colab/pages/"); ok && colabmodel.ValidGeneratedID(id) {
			return c.pageResource(id, u.Fragment)
		}
		if path == origin.Path {
			f, err := url.ParseQuery(hash)
			if err != nil || f.Get("space") != c.SpaceID || len(f) < 2 || len(f) > 3 {
				return Resource{}
			}
			for k, v := range f {
				if len(v) != 1 || k != "space" && k != "path" && k != "anchor" || v[0] == "" {
					return Resource{}
				}
			}
			if id, ok := strings.CutPrefix(f.Get("path"), "/short/"); ok {
				return c.pageResource(id, f.Get("anchor"))
			}
			if id, ok := strings.CutPrefix(f.Get("path"), "/pages/"); ok && colabmodel.ValidGeneratedID(id) {
				return c.pageResource(id, f.Get("anchor"))
			}
		}
		return Resource{}
	}
	identity := authority + path
	href := authority + encodePart(path, "\"<>`{}")
	if hasQuery {
		identity += "?" + query
		href += "?" + encodePart(query, "\"<>#'")
	}
	if fragment {
		identity += "#" + hash
		href += "#" + encodePart(hash, "\"<>`")
	}
	if !ordinaryHost(host) || strings.HasSuffix(u.Host, ":") {
		identity = raw
	}
	group := "other"
	if host == "github.com" && githubResource.MatchString(path) {
		group = "github"
	}
	return Resource{Key: "url:" + sha([]byte(identity)), Title: href, Group: group, Target: Object{"kind": "url", "href": href}}
}

// The key preserves the authored path bytes. The display URL escapes them.
func encodePart(raw, escaped string) string {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b >= 128 || strings.IndexByte(escaped, b) >= 0 {
			out.WriteByte('%')
			out.WriteByte(hex[b>>4])
			out.WriteByte(hex[b&15])
		} else {
			out.WriteByte(b)
		}
	}
	return out.String()
}

// author names a comment's writer, and says when it is not the owner.
func author(m Comment) string {
	if m.Guest {
		return m.DeviceName + " (guest)"
	}
	return m.DeviceName
}
