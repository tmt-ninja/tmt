package door

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Target admits an origin-form target: transport handoff, the discarded
// legacy /pair query, or opaque app and short-link query values. Paths have
// no fragments, escapes, dot segments or empty inner segments; only the last
// segment may be empty (a directory such as <prefix>/x/colab/). Isolation
// between the operation routes and the mount space relies on it.
func Target(path string) bool { return targetWithApp(path, false) }

func targetWithApp(path string, extraApp bool) bool {
	// Only this fixed legacy redirect discards a query.
	if query, ok := strings.CutPrefix(path, "/pair?"); ok {
		for _, c := range []byte(query) {
			if c <= ' ' || c >= 0x7f || c == '#' {
				return false
			}
		}
		return true
	}
	// Route only on the path; values stay opaque for the app or the 308.
	if route, query, ok := strings.Cut(path, "?"); ok && (strings.HasPrefix(route, "/p/") || AppRoute(route) || extraApp) {
		if !appQuery(query) {
			return false
		}
		path = route
	}
	if route, id, ok := strings.Cut(path, "?tmt-session="); ok {
		if !SessionID(id) {
			return false
		}
		path = route
	}
	rest, ok := strings.CutPrefix(path, "/")
	if !ok || strings.ContainsAny(path, "?#%\\") {
		return false
	}
	segments := strings.Split(rest, "/")
	for i, s := range segments {
		if s == "" && i+1 != len(segments) || s == "." || s == ".." {
			return false
		}
	}
	return true
}

// SessionID is a version 4, RFC 4122 variant Core ID.
func SessionID(id string) bool {
	return remoteprotocol.CoreID(id) && id[14] == '4' && strings.IndexByte("89ab", id[19]) >= 0
}

// appQuery keeps pair separators and keys literal; percent escapes are
// admitted only as value bytes.
func appQuery(query string) bool {
	unreserved := func(c byte) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~", c) >= 0
	}
	if query == "" {
		return false
	}
	for pair := range strings.SplitSeq(query, "&") {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || key == "" || key == "tmt-session" {
			return false
		}
		for _, c := range []byte(key) {
			if !unreserved(c) {
				return false
			}
		}
		for i := 0; i < len(value); i++ {
			switch c := value[i]; {
			case c == '%':
				if i+2 >= len(value) || !hex(value[i+1]) || !hex(value[i+2]) {
					return false
				}
				i += 2
			case !unreserved(c) && c != '+' && c != '*':
				return false
			}
		}
	}
	return true
}

func hex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// AppRoute is one of the TMT web app's routes: an explicit list, never a
// catch-all. /sdk, /x, /read and /pair keep their own handling.
func AppRoute(path string) bool {
	switch path {
	case "/", "/settings", "/settings/", "/remote", "/remote/", "/remote/overview", "/remote/members",
		"/remote/my-devices", "/remote/settings", "/digest", "/digest/":
		return true
	}
	return AppExtension(path) != ""
}

// AppExtension is the mounted extension an app route belongs to; the
// primary app keeps its existing mount.
func AppExtension(path string) string {
	if mount.AppFamily(path, "/colab") {
		return "colab"
	}
	return ""
}

// RootAppFamily is one bounded, non-reserved root segment; declarations
// cannot shadow door routes.
func RootAppFamily(family string) bool {
	name, ok := strings.CutPrefix(family, "/")
	if !ok || len(name) < 1 || len(name) > describeID {
		return false
	}
	for _, c := range []byte(name) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	switch name {
	case "colab", "remote", "digest", "settings", "sdk", "x", "r", "read", "pair", "p", "join":
		return false
	}
	return true
}

// ExtraAppPath is syntactic app framing only; admission still needs a live
// declaration.
func ExtraAppPath(path string) bool {
	family, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	family = "/" + family
	return RootAppFamily(family) && mount.AppFamily(path, family)
}

// ShortPage is the page selector of an owner short page link, /p/<id>: an ID
// prefix or a work number such as W-7. It is only syntax: the door never looks
// a selector up, so an unauthenticated request learns nothing about pages; the
// signed-in app resolves it against the owner's own catalog.
func ShortPage(path string) (string, bool) {
	id, ok := strings.CutPrefix(path, "/p/")
	if !ok || len(id) < 4 && !shortWorkNumber(id) || len(id) > 64 {
		return "", false
	}
	for _, c := range []byte(id) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return "", false
		}
	}
	return id, true
}

// shortWorkNumber is a work number too short for the ID prefix bound: one
// project letter and one digit, W-1 to Z-9, in either case.
func shortWorkNumber(id string) bool {
	return len(id) == 3 && (id[0]|0x20 >= 'a' && id[0]|0x20 <= 'z') && id[1] == '-' && id[2] >= '1' && id[2] <= '9'
}

// ShortRoute is any path in the public reader entry space, valid or not.
func ShortRoute(path string) bool {
	path, _, _ = strings.Cut(path, "?")
	return path == "/read" || strings.HasPrefix(path, "/read/")
}

// validShortRoute is an exact public reader entry.
func validShortRoute(path string) bool { return mount.PublicEntry(path) }

// ValidOpen is shared by the local CLI and the owner socket.
func ValidOpen(target string) bool {
	_, short := ShortPage(target)
	return short || AppRoute(target) || validShortRoute(target)
}
