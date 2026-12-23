package mount

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// On a hub the people that the owner invited get through the one check, and
// only while Colab says that it is a hub.
func TestAHubLetsInvitedPeopleThrough(t *testing.T) {
	guest := pairedOwner()
	c := &guest.ctx
	c.Origin, c.MemberID, c.MemberRole, c.MemberKind = publicOrigin, remoteprotocol.NewID(), "user", "person"
	ask := func(path, cookie string) *http.Request {
		r := request("GET", path, publicOrigin)
		r.Host = strings.TrimPrefix(publicOrigin, "https://")
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		return r
	}
	paths := []string{base, base + "assets/guest.js", base + "api/pages", base + "objects/read/token"}
	hub := true
	config := func(s owner) Config {
		return Config{Origin: publicOrigin, OwnerOnly: true, Sessions: s, SignIn: prefix + "/join",
			Guests: func(context.Context) bool { return hub },
			ObjectRead: func(w http.ResponseWriter, _ *http.Request, _, _ string) error {
				w.WriteHeader(200)
				return nil
			}}
	}
	f := setup(t, config(guest))
	for _, path := range paths {
		if got := f.call(ask(path, "tmt_door=owner")); got.Code != 200 {
			t.Fatal(path, got.Code)
		}
	}
	if seen := f.seen().Header.Get("Tmt-Device-Context"); !strings.Contains(seen, `"memberRole":"user"`) || strings.Contains(seen, "manages") {
		t.Fatal(seen)
	}
	before := len(f.requests)
	hub = false
	for _, path := range paths {
		f.deny(ask(path, "tmt_door=owner"), 404)
	}
	hub = true

	// A page load without a session goes where a known browser signs in again.
	// Nothing else does.
	load := ask(base, "")
	load.Header.Set("Sec-Fetch-Mode", "navigate")
	if got := f.call(load); got.Code != 303 || got.Header().Get("Location") != prefix+"/join" {
		t.Fatal(got.Code, got.Header())
	}
	inner := ask(base+"api/pages", "")
	inner.Header.Set("Sec-Fetch-Mode", "navigate")
	f.deny(inner, 404)
	f.deny(ask(base, ""), 404)
	if len(f.requests) != before {
		t.Fatal("the extension heard of a refused request")
	}

	for name, change := range map[string]func(*session.DeviceContext){
		"an agent":                    func(c *session.DeviceContext) { c.MemberKind, c.Kind = "agent", "cli" },
		"a person's command line":     func(c *session.DeviceContext) { c.Kind = "cli" },
		"an unconfirmed owner device": func(c *session.DeviceContext) { c.MemberRole = "owner" },
		"no member":                   func(c *session.DeviceContext) { c.MemberID = "" },
		"a loopback session":          func(c *session.DeviceContext) { c.Origin = origin },
	} {
		t.Run(name, func(t *testing.T) {
			other := guest
			change(&other.ctx)
			f := setup(t, config(other))
			for _, path := range paths {
				f.deny(ask(path, "tmt_door=owner"), 404)
			}
			if len(f.requests) != 0 {
				t.Fatal("the extension heard of a refused request")
			}
		})
	}
}
