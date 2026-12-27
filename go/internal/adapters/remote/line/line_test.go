package line

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const (
	hello   = `{"channel":0,"type":"hello","version":1}`
	welcome = `{"channel":0,"type":"welcome","version":1}`
	nonce   = "AAECAwQFBgcICQoLDA0ODw"
	ask     = `{"channel":0,"type":"ask","nonce":"` + nonce + `"}`
	answer  = `{"channel":0,"type":"answer","nonce":"` + nonce + `"}`
)

// opened is one connection as the service has it.
type opened struct {
	*websocket.Conn
	header http.Header
}

func (o opened) next(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	kind, raw, err := o.Read(ctx)
	if err != nil || kind != websocket.MessageText {
		t.Fatalf("the service read %v %q: %v", kind, raw, err)
	}
	return string(raw)
}

func (o opened) say(t *testing.T, kind websocket.MessageType, text string) {
	t.Helper()
	if err := o.Write(t.Context(), kind, []byte(text)); err != nil {
		t.Fatal(err)
	}
}

// ended returns the code that the Mac closed with.
func (o opened) ended(t *testing.T) websocket.StatusCode {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := o.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("the line did not end")
			}
			return websocket.CloseStatus(err)
		}
	}
}

type service struct {
	*httptest.Server
	lines  chan opened
	asked  atomic.Int32
	refuse atomic.Int32 // the status in place of a connection
	pings  atomic.Int32
}

func newService(t *testing.T) *service {
	s := &service{lines: make(chan opened, 16)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.asked.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/owner/line" || r.URL.RawQuery != "" {
			t.Errorf("asked for %s %s", r.Method, r.URL)
		}
		if status := s.refuse.Load(); status != 0 {
			w.WriteHeader(int(status))
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:   []string{"colab-line-v1"},
			OnPingReceived: func(context.Context, []byte) bool { s.pings.Add(1); return true },
		})
		if err != nil {
			t.Error(err)
			return
		}
		s.lines <- opened{c, r.Header.Clone()}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *service) line(t *testing.T) opened {
	t.Helper()
	select {
	case o := <-s.lines:
		t.Cleanup(func() { o.CloseNow() })
		return o
	case <-time.After(5 * time.Second):
		t.Fatal("no line came")
		return opened{}
	}
}

func (s *service) none(t *testing.T, during time.Duration) {
	t.Helper()
	select {
	case <-s.lines:
		t.Fatal("a line came that should not")
	case <-time.After(during):
	}
}

func (s *service) target() Target {
	return Target{Address: s.URL, Owner: "owner-key", Registration: 7, Client: "client-id", Secret: "client-secret"}
}

// start runs a line with short times until the test ends.
func start(t *testing.T, target func() (Target, error), change func(*Line)) *Line {
	t.Helper()
	l := New(target)
	l.Look, l.First, l.Longest = 10*time.Millisecond, 5*time.Millisecond, 20*time.Millisecond
	if change != nil {
		change(l)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the line outlived its context")
		}
	})
	return l
}

func fixed(target Target) func() (Target, error) {
	return func() (Target, error) { return target, nil }
}

func eventually(t *testing.T, l *Line, want State) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); l.State() != want; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("state %q, want %q", l.State(), want)
		}
	}
}

func TestALineSaysWhoItIsAndAnswersEachQuestion(t *testing.T) {
	s := newService(t)
	l := start(t, fixed(s.target()), nil)
	o := s.line(t)
	for name, want := range map[string]string{
		"Authorization":           "Bearer owner-key",
		"X-Colab-Registration":    "7",
		"CF-Access-Client-Id":     "client-id",
		"CF-Access-Client-Secret": "client-secret",
		"Origin":                  "",
		"Cookie":                  "",
	} {
		if got := o.header.Get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if got := o.next(t); got != hello {
		t.Fatalf("first message %s", got)
	}
	if l.State() == Connected {
		t.Error("connected before the service took the line")
	}
	o.say(t, websocket.MessageText, welcome)
	eventually(t, l, Connected)
	for range 3 {
		o.say(t, websocket.MessageText, ask)
		if got := o.next(t); got != answer {
			t.Fatalf("answer %s", got)
		}
	}
	s.none(t, 50*time.Millisecond)
}

func TestALineEndsOnAnythingThatVersion1DoesNotKnow(t *testing.T) {
	for name, message := range map[string]struct {
		kind websocket.MessageType
		text string
	}{
		"another channel":  {websocket.MessageText, `{"channel":1,"type":"ask","nonce":"` + nonce + `"}`},
		"no channel":       {websocket.MessageText, `{"type":"ask","nonce":"` + nonce + `"}`},
		"another type":     {websocket.MessageText, `{"channel":0,"type":"carry","nonce":"` + nonce + `"}`},
		"an added member":  {websocket.MessageText, `{"channel":0,"type":"ask","nonce":"` + nonce + `","text":"hi"}`},
		"a doubled member": {websocket.MessageText, `{"channel":0,"type":"ask","type":"ask","nonce":"` + nonce + `"}`},
		"no nonce":         {websocket.MessageText, `{"channel":0,"type":"ask"}`},
		"a short nonce":    {websocket.MessageText, `{"channel":0,"type":"ask","nonce":"AAEC"}`},
		"a second welcome": {websocket.MessageText, welcome},
		"no JSON":          {websocket.MessageText, `ask`},
		"two values":       {websocket.MessageText, ask + ask},
		"binary":           {websocket.MessageBinary, ask},
	} {
		t.Run(name, func(t *testing.T) {
			s := newService(t)
			start(t, fixed(s.target()), nil)
			o := s.line(t)
			o.next(t)
			o.say(t, websocket.MessageText, welcome)
			o.say(t, message.kind, message.text)
			if code := o.ended(t); code != websocket.StatusPolicyViolation {
				t.Errorf("closed with %d", code)
			}
		})
	}
	t.Run("too long", func(t *testing.T) {
		s := newService(t)
		start(t, fixed(s.target()), nil)
		o := s.line(t)
		o.next(t)
		o.say(t, websocket.MessageText, welcome)
		o.say(t, websocket.MessageText, ask+strings.Repeat(" ", 1024))
		if code := o.ended(t); code != websocket.StatusMessageTooBig && code != websocket.StatusPolicyViolation {
			t.Errorf("closed with %d", code)
		}
	})
	t.Run("a question before the welcome", func(t *testing.T) {
		s := newService(t)
		start(t, fixed(s.target()), nil)
		o := s.line(t)
		o.next(t)
		o.say(t, websocket.MessageText, ask)
		if code := o.ended(t); code != websocket.StatusPolicyViolation {
			t.Errorf("closed with %d", code)
		}
	})
}

func TestALostLineComesBack(t *testing.T) {
	s := newService(t)
	l := start(t, fixed(s.target()), nil)
	for range 3 {
		o := s.line(t)
		o.next(t)
		o.say(t, websocket.MessageText, welcome)
		eventually(t, l, Connected)
		o.CloseNow()
	}
	s.line(t)
}

// The service lets a line in for 15 minutes, whatever goes over it. A page that
// asks meanwhile must find one.
func TestAnOldLineAnswersUntilTheNextOneStands(t *testing.T) {
	if l := New(nil); l.Renew >= 15*time.Minute || l.Renew < 10*time.Minute {
		t.Errorf("a new line after %v", l.Renew)
	}
	for name, serviceEnds := range map[string]bool{"the Mac ends the old one": false, "the service ends it first": true} {
		t.Run(name, func(t *testing.T) {
			s := newService(t)
			l := start(t, fixed(s.target()), func(l *Line) {
				l.Renew, l.Ping, l.PingWait, l.Longest = 300*time.Millisecond, 10*time.Millisecond, time.Second, time.Hour
			})
			o := s.line(t)
			o.next(t)
			o.say(t, websocket.MessageText, welcome)
			for range 3 {
				next := s.line(t)
				if got := next.next(t); got != hello {
					t.Fatalf("first message %s", got)
				}
				o.say(t, websocket.MessageText, ask)
				if got := o.next(t); got != answer {
					t.Fatalf("the old line said %s", got)
				}
				if serviceEnds {
					o.Close(4001, "")
				}
				next.say(t, websocket.MessageText, welcome)
				if !serviceEnds {
					if code := o.ended(t); code != websocket.StatusNormalClosure {
						t.Errorf("closed with %d", code)
					}
				}
				next.say(t, websocket.MessageText, ask)
				if got := next.next(t); got != answer {
					t.Fatalf("the new line said %s", got)
				}
				eventually(t, l, Connected)
				o = next
			}
		})
	}
}

func TestAnOldLineStaysWhileNoNextOneComes(t *testing.T) {
	s := newService(t)
	start(t, fixed(s.target()), func(l *Line) { l.Renew = 100 * time.Millisecond })
	o := s.line(t)
	o.next(t)
	o.say(t, websocket.MessageText, welcome)
	s.refuse.Store(503)
	for end := time.Now().Add(5 * time.Second); s.asked.Load() < 4; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it did not try again")
		}
	}
	o.say(t, websocket.MessageText, ask)
	if got := o.next(t); got != answer {
		t.Fatalf("answer %s", got)
	}
	s.refuse.Store(0)
	next := s.line(t)
	next.next(t)
	next.say(t, websocket.MessageText, welcome)
	if code := o.ended(t); code != websocket.StatusNormalClosure {
		t.Errorf("closed with %d", code)
	}
}

// A line that is dead without a close, as after a sleep, is found by its ping.
func TestALineWhosePingIsNotAnsweredIsOpenedAgain(t *testing.T) {
	s := newService(t)
	start(t, fixed(s.target()), func(l *Line) { l.Ping, l.PingWait = 20*time.Millisecond, 100*time.Millisecond })
	first := s.line(t)
	first.next(t)
	first.say(t, websocket.MessageText, welcome)
	// Nobody reads the first line now, so no pong leaves it.
	second := s.line(t)
	second.next(t)
}

func TestAPingKeepsAQuietLine(t *testing.T) {
	s := newService(t)
	start(t, fixed(s.target()), func(l *Line) { l.Ping, l.PingWait = 10*time.Millisecond, time.Second })
	o := s.line(t)
	o.next(t)
	o.say(t, websocket.MessageText, welcome)
	// The read has no time limit of its own: the library ends one by closing the
	// connection, and in the middle of a ping it then reports that, not the limit (#9649).
	ended := make(chan string, 1)
	go func() {
		_, raw, err := o.Read(t.Context())
		ended <- fmt.Sprintf("%q: %v", raw, err)
	}()
	select {
	case got := <-ended:
		t.Fatalf("the Mac sent %s in a quiet line", got)
	case <-time.After(300 * time.Millisecond):
	}
	if n := s.pings.Load(); n < 3 {
		t.Errorf("%d pings", n)
	}
}

func TestAReplacedLineWaitsLongAndANewTargetEndsTheWait(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *service){
		"replaced": func(t *testing.T, s *service) { s.line(t).Close(4001, "") },
		"version":  func(t *testing.T, s *service) { s.line(t).Close(4002, "") },
		"401":      func(t *testing.T, s *service) { s.refuse.Store(401) },
		"403":      func(t *testing.T, s *service) { s.refuse.Store(403) },
		"409":      func(t *testing.T, s *service) { s.refuse.Store(409) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newService(t)
			var target atomic.Pointer[Target]
			now := s.target()
			target.Store(&now)
			if name[0] == '4' {
				end(t, s)
			}
			l := start(t, func() (Target, error) { return *target.Load(), nil }, func(l *Line) { l.Longest = time.Hour })
			if name[0] != '4' {
				end(t, s)
			}
			eventually(t, l, Refused)
			asked := s.asked.Load()
			time.Sleep(100 * time.Millisecond)
			if s.asked.Load() != asked {
				t.Error("it asked again at once")
			}
			s.refuse.Store(0)
			next := now
			next.Owner, next.Registration = "new-key", 8
			target.Store(&next)
			if got := s.line(t).header.Get("X-Colab-Registration"); got != "8" {
				t.Errorf("registration %q", got)
			}
		})
	}
}

func TestNoServiceNoRequest(t *testing.T) {
	s := newService(t)
	var have atomic.Bool
	l := start(t, func() (Target, error) {
		if have.Load() {
			return s.target(), nil
		}
		return Target{}, ErrNone
	}, nil)
	time.Sleep(100 * time.Millisecond)
	if n := s.asked.Load(); n != 0 || l.State() != None {
		t.Fatalf("%d requests, state %q", n, l.State())
	}
	have.Store(true) // Set up while Remote runs.
	o := s.line(t)
	o.next(t)
	o.say(t, websocket.MessageText, welcome)
	eventually(t, l, Connected)
	have.Store(false) // Closed or removed while Remote runs.
	if code := o.ended(t); code != websocket.StatusNormalClosure {
		t.Errorf("closed with %d", code)
	}
	eventually(t, l, None)
	s.none(t, 50*time.Millisecond)
}

// A list that cannot be read is no reason to end a line that stands.
func TestAnUnreadableListChangesNothing(t *testing.T) {
	s := newService(t)
	var broken atomic.Bool
	l := start(t, func() (Target, error) {
		if broken.Load() {
			return Target{}, errors.New("broken")
		}
		return s.target(), nil
	}, nil)
	o := s.line(t)
	o.next(t)
	o.say(t, websocket.MessageText, welcome)
	eventually(t, l, Connected)
	broken.Store(true)
	time.Sleep(50 * time.Millisecond)
	o.say(t, websocket.MessageText, ask)
	if got := o.next(t); got != answer {
		t.Fatalf("answer %s", got)
	}
}

func TestTheEndOfRemoteEndsTheLineAtOnce(t *testing.T) {
	s := newService(t)
	l := New(fixed(s.target()))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	o := s.line(t)
	o.next(t)
	o.say(t, websocket.MessageText, welcome)
	eventually(t, l, Connected)
	began := time.Now()
	cancel()
	if code := o.ended(t); code != websocket.StatusNormalClosure && code != websocket.StatusGoingAway {
		t.Errorf("closed with %d", code)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("it did not end")
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("it took %v", took)
	}
	s.none(t, 50*time.Millisecond)
}

// A peer that neither reads nor closes cannot hold Remote up, wherever the line is.
func TestRunEndsWhenThePeerStopsAnswering(t *testing.T) {
	for _, when := range []string{"before the upgrade", "before the welcome", "while it stands", "during a ping"} {
		t.Run(when, func(t *testing.T) {
			gone := make(chan struct{})
			defer close(gone)
			reached := make(chan opened, 16)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if when == "before the upgrade" {
					reached <- opened{}
					select {
					case <-gone:
					case <-r.Context().Done():
					}
					return
				}
				c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"colab-line-v1"}})
				if err != nil {
					t.Error(err)
					return
				}
				reached <- opened{c, nil}
				<-gone
				c.CloseNow()
			}))
			defer s.CloseClientConnections()
			l := New(fixed(Target{Address: s.URL, Registration: 1}))
			if when == "during a ping" {
				l.Ping, l.PingWait = time.Millisecond, time.Hour
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			go func() { defer close(done); l.Run(ctx) }()
			o := <-reached
			if when == "while it stands" || when == "during a ping" {
				o.next(t)
				o.say(t, websocket.MessageText, welcome)
				eventually(t, l, Connected)
				time.Sleep(20 * time.Millisecond)
			}
			began := time.Now()
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Run did not end")
			}
			if took := time.Since(began); took > 2*time.Second {
				t.Errorf("it took %v", took)
			}
		})
	}
}

// A redirect would carry the secrets to another place.
func TestALineFollowsNoRedirect(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	asked := make(chan struct{}, 16)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
		select {
		case asked <- struct{}{}:
		default:
		}
	}))
	defer s.Close()
	start(t, fixed(Target{Address: s.URL, Owner: "owner-key", Registration: 1}), nil)
	<-asked
	<-asked
	if elsewhere.Load() != 0 {
		t.Error("it followed")
	}
}

func TestALineUsesNoProxy(t *testing.T) {
	if New(nil).client.Transport.(*http.Transport).Proxy != nil {
		t.Error("it takes a proxy from the environment")
	}
}

func TestPausesGrowToABound(t *testing.T) {
	for _, c := range []struct {
		attempt  int
		random   float64
		min, max time.Duration
	}{
		{0, 0, 500 * time.Millisecond, time.Second},
		{0, 0.999, 500 * time.Millisecond, time.Second},
		{3, 0.5, 4 * time.Second, 8 * time.Second},
		{8, 0.5, 128 * time.Second, 256 * time.Second},
		{9, 0, 150 * time.Second, 300 * time.Second},
		{1000, 0.999, 150 * time.Second, 300 * time.Second},
	} {
		if got := pause(time.Second, 5*time.Minute, c.attempt, c.random); got < c.min || got > c.max {
			t.Errorf("pause %d: %v, want %v to %v", c.attempt, got, c.min, c.max)
		}
	}
}

func TestATargetNeverPrintsItsSecrets(t *testing.T) {
	target := Target{Address: "https://share.example.com", Owner: "owner-key", Registration: 7, Client: "client-id", Secret: "client-secret"}
	for _, text := range []string{target.String(), target.GoString()} {
		if strings.Contains(text, "owner-key") || strings.Contains(text, "client-secret") {
			t.Errorf("printed %s", text)
		}
	}
}
