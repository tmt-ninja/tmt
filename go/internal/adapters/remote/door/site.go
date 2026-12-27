package door

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
)

// Site composes disjoint binding, extension, owner and public page routes.
// Finish configuration before Run.
type Site struct {
	Routes      *Routes
	Pages       *Pages
	Mounts      *mount.Mounts
	Reads       *Reads
	Diagnostics *Diagnostics
	cfg         mount.Config
	shell       *shell
}

func NewSite(routes *Routes, cfg mount.Config, pages *Pages) *Site {
	s := &Site{Routes: routes, Pages: pages, cfg: cfg}
	cfg.PublicRefusal = func(w http.ResponseWriter, path string, status int) { respond(w, PageRefusal(path, status)) }
	cfg.Trace = func(auth, upgrade time.Duration) mount.Trace {
		if s.Diagnostics == nil {
			return nil
		}
		return s.Diagnostics.open(auth, upgrade)
	}
	s.Mounts = mount.New(cfg)
	s.shell = newShell(cfg.Origin, s.Mounts.Base(), s.Mounts)
	return s
}
func (s *Site) Maintain(ctx context.Context) error {
	if s.Routes.sessions != nil {
		return s.Routes.sessions.Maintain(ctx)
	}
	return nil
}
func (s *Site) Shutdown() {
	if s.Routes.sessions != nil {
		s.Routes.sessions.Shutdown(context.Background())
	}
	s.shell.stop()
	s.Mounts.Shutdown()
}
func (s *Site) extra(path string) string {
	path, _, _ = strings.Cut(path, "?")
	path, _, _ = strings.Cut(path, "#")
	if !ExtraAppPath(path) {
		return ""
	}
	for _, m := range s.shell.snapshot(context.Background()) {
		if m.Module != "" && m.RootAppFamily != "" && mount.AppFamily(path, m.RootAppFamily) {
			return m.Extension
		}
	}
	return ""
}
func (s *Site) ExtraAppRoute(path string) bool { return s.Routes.invites == nil && s.extra(path) != "" }
func (s *Site) extension(path string) (string, string, bool) {
	if s.Routes.invites != nil {
		// The network entry reaches Colab only through the owner's mount.
		if bare, _, _ := strings.Cut(path, "?"); s.cfg.OwnerOnly && (AppExtension(bare) != "" || strings.HasPrefix(bare, s.Mounts.Base())) {
			return s.Mounts.ExtensionOf(path)
		}
		return "", "", false
	}
	if name, base, ok := s.Mounts.ExtensionOf(path); ok {
		return name, base, true
	}
	if name := s.extra(path); name != "" {
		return name, s.Mounts.Base() + name + "/", true
	}
	return "", "", false
}

// networkApp reports the browser routes that a network entry has only while
// the owner's mount is on. The pages carry no authority; the mount asks for the
// owner's confirmed browser on every request.
func (s *Site) networkApp(path string) bool {
	if !s.cfg.OwnerOnly {
		return false
	}
	bare, _, _ := strings.Cut(path, "?")
	_, short := ShortPage(bare)
	return path == "/sdk/shell.js" || short || AppExtension(bare) != ""
}

// networkModules is what the shell shows to a network owner: Colab, for a
// browser that the mount admits, and nothing that manages this machine.
func (s *Site) networkModules(ctx context.Context, d session.DeviceContext) []module {
	list := []module{}
	if !s.cfg.OwnerOnly || !d.RemoteOwner() {
		return list
	}
	for _, m := range s.shell.snapshot(ctx) {
		if m.Extension == "colab" && m.Module == "" {
			list = append(list, m)
		}
	}
	return list
}
func (s *Site) Admit(r *http.Request) (int, *Reply) {
	p := r.RequestURI
	if n := s.Routes.invites; n != nil {
		switch p {
		case "/":
			if !s.cfg.OwnerOnly || r.Method != "GET" || Upgrade(r) {
				return s.Routes.Admit(r)
			}
			return 0, &Reply{Status: http.StatusFound, Header: [][2]string{{"location", s.shell.pageRoot(r.Context()) + "/"}}}
		case n.Prefix + "/join":
			if r.Method != "GET" || Upgrade(r) || foreign(r, n.Origin) {
				return 0, Empty(403)
			}
			return 0, nil
		case "/sdk/pair.js", "/sdk/remote-v1.js", "/sdk/pages.css", "/sdk/mount":
			return s.Pages.admit(r)
		case s.Mounts.Base() + "-/shell":
		default:
			if s.networkApp(p) {
				return s.Pages.admit(r)
			}
			if !s.cfg.OwnerOnly || !strings.HasPrefix(p, s.Mounts.Base()) || strings.HasPrefix(p, s.Mounts.Base()+"-/") {
				return s.Routes.Admit(r)
			}
		}
	}
	if key, ok := strings.CutPrefix(p, s.Mounts.Base()+"-/"); ok {
		if key == "diagnostics" {
			if s.Diagnostics == nil || r.Method != "POST" || Upgrade(r) {
				return 0, Empty(404)
			}
			if o := Origin(r); o == nil || *o != s.cfg.Origin {
				return 0, Empty(403)
			}
			return tabBytes, nil
		}
		if _, ok := parseRead(key); !ok && key != "shell" || r.Method != "GET" || Upgrade(r) || r.ContentLength > 0 {
			return 0, Empty(404)
		}
		if foreign(r, s.cfg.Origin) {
			return 0, Empty(403)
		}
		return 0, nil
	}
	if strings.HasPrefix(p, s.Mounts.Base()) {
		if Upgrade(r) && r.Header.Get("Upgrade") == "" {
			if r.Method != "GET" {
				return 0, Empty(404)
			}
			if o := Origin(r); o == nil || *o != s.cfg.Origin {
				return 0, Empty(403)
			}
			return 0, Empty(400)
		}
		limit, status := s.Mounts.Admit(r)
		if status != 0 {
			return 0, Empty(status)
		}
		return limit, nil
	}
	if PageServes(p) {
		if s.Pages == nil {
			return 0, Empty(404)
		}
		return s.Pages.admit(r)
	}
	if s.ExtraAppRoute(p) {
		if s.Pages == nil {
			return 0, Empty(404)
		}
		return s.Pages.admitExtra(r)
	}
	return s.Routes.Admit(r)
}

// hostLabel is the first label of an origin's host name, or a whole address.
func hostLabel(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return origin
	}
	if _, err := netip.ParseAddr(u.Hostname()); err == nil {
		return u.Hostname()
	}
	label, _, _ := strings.Cut(u.Hostname(), ".")
	return label
}
func respond(w http.ResponseWriter, reply *Reply) {
	for _, field := range reply.Header {
		w.Header().Add(field[0], field[1])
	}
	w.WriteHeader(reply.Status)
	w.Write(reply.Body)
}
func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.RequestURI
	if n := s.Routes.invites; n != nil && p == n.Prefix+"/join" {
		body := strings.Replace(pairDocument, `<script type="module" src="/sdk/shell.js"></script>`, "", 1)
		respond(w, page("text/html; charset=utf-8", body, pairPolicy))
		return
	}
	if key, ok := strings.CutPrefix(p, s.Mounts.Base()+"-/"); ok {
		if !mount.SameOriginFetch(r) {
			respond(w, Empty(403))
			return
		}
		if key == "diagnostics" {
			respond(w, s.observe(r))
			return
		}
		if key == "shell" {
			s.Mounts.ReadOwner(w, r, func(a session.Admitted) ([]byte, error) {
				ctx := r.Context()
				v := map[string]any{"version": 1}
				if n := s.Routes.invites; n != nil {
					if a.Context.MemberRole != "owner" {
						return nil, session.ErrClosed
					}
					v["origins"] = []string{n.Origin}
					v["modules"] = s.networkModules(ctx, a.Context)
				} else {
					v["modules"] = s.shell.snapshot(ctx)
				}
				if name, ok := remotestore.ReadSettingsOrDefault(s.cfg.Root).RemoteName(); ok {
					v["machineName"] = name
				} else if n := s.Routes.invites; n != nil {
					// On another device the page always says which machine it shows.
					v["machineName"] = hostLabel(n.Origin)
				}
				if sessions, ok := s.cfg.Sessions.(*session.Sessions); ok {
					if role := sessions.BrowserRole(ctx, a.Context); role != "" {
						v["role"] = role
					}
				}
				b, err := json.Marshal(v)
				if err != nil {
					return nil, err
				}
				raw := jsontext.Value(b)
				err = raw.Canonicalize()
				return raw, err
			})
			return
		}
		if target, ok := parseRead(key); ok && s.Reads != nil {
			s.Mounts.ReadOwner(w, r, func(a session.Admitted) ([]byte, error) {
				answer := s.Reads.body(r.Context(), target)
				if !target.config {
					return answer, nil
				}
				return withAccess(answer, func() (bool, error) {
					sessions, ok := s.cfg.Sessions.(*session.Sessions)
					if !ok {
						return false, nil
					}
					return sessions.ChosenBrowser(r.Context(), a.Context)
				})
			})
			return
		}
		respond(w, Empty(404))
		return
	}
	if strings.HasPrefix(p, s.Mounts.Base()) || ShortRoute(p) {
		s.Mounts.ServeHTTP(w, r)
		return
	}
	body, err := payload(r)
	if err != nil {
		respond(w, Empty(400))
		return
	}
	switch {
	case PageServes(p):
		respond(w, s.Pages.serve(r, body, s.extension, s.shell))
	case s.ExtraAppRoute(p):
		respond(w, page("text/html; charset=utf-8", shellPage, ShellPolicy))
	default:
		respond(w, s.Routes.Serve(r.Context(), r, body))
	}
}
func (s *Site) observe(r *http.Request) *Reply {
	obs, ok := s.cfg.Sessions.(interface {
		ObservationContext(context.Context, *string) (session.Admitted, bool)
	})
	c := r.Header.Values("Cookie")
	if !ok || len(c) != 1 {
		return Empty(404)
	}
	a, ok := obs.ObservationContext(r.Context(), &c[0])
	if !ok || a.Session.Ended() {
		return Empty(404)
	}
	if r.Header.Get("Content-Type") != "application/json" {
		return Empty(400)
	}
	body, err := payload(r)
	if err != nil || !s.Diagnostics.report(body, uint64(time.Now().UnixMilli())) {
		return Empty(400)
	}
	return &Reply{Status: 204}
}
