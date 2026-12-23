package mount

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const publicOrigin = "https://desk.example"

func TestNetworkMountAdmitsOnlyTheOwnersConfirmedBrowser(t *testing.T) {
	confirmed := pairedOwner()
	c := &confirmed.ctx
	c.Origin, c.MemberID, c.MemberRole, c.MemberKind, c.Confirmed = publicOrigin, remoteprotocol.NewID(), "owner", "person", true
	ask := func(path, cookie string, upgraded bool) *http.Request {
		r := request("GET", path, publicOrigin)
		if upgraded {
			r = ws(path)
			r.Header.Set("Origin", publicOrigin)
		}
		r.Host = strings.TrimPrefix(publicOrigin, "https://")
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		return r
	}
	paths := []string{base, base + "assets/owner.js", base + "renderer.html", base + "api/pages", base + "objects/read/token"}
	for name, change := range map[string]func(*session.DeviceContext){
		"not confirmed":      func(c *session.DeviceContext) { c.Confirmed = false },
		"another person":     func(c *session.DeviceContext) { c.MemberRole = "user" },
		"an agent":           func(c *session.DeviceContext) { c.MemberKind, c.MemberRole, c.Kind = "agent", "user", "cli" },
		"a command line":     func(c *session.DeviceContext) { c.Kind = "cli" },
		"no member":          func(c *session.DeviceContext) { c.MemberID = "" },
		"a loopback session": func(c *session.DeviceContext) { c.Origin = origin },
	} {
		t.Run(name, func(t *testing.T) {
			other := confirmed
			change(&other.ctx)
			f := setup(t, Config{Origin: publicOrigin, OwnerOnly: true, Sessions: other, ObjectRead: func(http.ResponseWriter, *http.Request, string, string) error {
				t.Error("a file was read")
				return nil
			}})
			for _, path := range paths {
				f.deny(ask(path, "tmt_door=owner", false), 404)
			}
			f.deny(ask(base+"sync", "tmt_door=owner", true), 404)
			if len(f.requests) != 0 {
				t.Fatal("the extension heard of a refused request")
			}
		})
	}

	reads := 0
	f := setup(t, Config{Origin: publicOrigin, OwnerOnly: true, Sessions: confirmed, ObjectRead: func(w http.ResponseWriter, _ *http.Request, _, _ string) error {
		reads++
		w.WriteHeader(200)
		return nil
	}})
	for _, path := range paths {
		f.deny(ask(path, "", false), 404)
		f.deny(ask(path, "tmt_door=other", false), 404)
	}
	// A reader link has no entry on the network, whoever asks.
	f.deny(ask("/read/abcd", "tmt_door=owner", false), 404)
	// What a proxy says about the person counts for nothing.
	proxied := ask(base+"api/pages", "", false)
	forged(proxied)
	proxied.Header.Set("Tailscale-User-Login", "owner@example.com")
	f.deny(proxied, 404)
	if len(f.requests) != 0 || reads != 0 {
		t.Fatal("a refused request went on")
	}

	if got := f.call(ask(base+"api/pages", "tmt_door=owner", false)); got.Code != 200 {
		t.Fatal(got.Code)
	}
	seen := f.seen()
	if seen.Host != "desk.example" || !strings.Contains(seen.Header.Get("Tmt-Device-Context"), `"confirmed":true`) {
		t.Fatalf("forwarded %q %v", seen.Host, seen.Header)
	}
	if got := f.call(ask(base+"objects/read/token", "tmt_door=owner", false)); got.Code != 200 || reads != 1 {
		t.Fatal(got.Code, reads)
	}
	confirmed.state.End()
	f.deny(ask(base+"api/pages", "tmt_door=owner", false), 404)
}
