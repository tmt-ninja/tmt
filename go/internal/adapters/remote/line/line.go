// Package line holds this computer's one connection to the hosted sharing
// service, over which a page can ask whether the computer answers. It carries
// nothing else and reaches nothing here: contracts/share-service-v1.md in the
// Colab extension has its messages.
package line

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// ErrNone reports that no hosted service is set up here, or none in use.
var ErrNone = errors.New("no hosted service")

// State is what a person may know of the line. It names no address or secret.
type State string

const (
	None      State = "none"
	Trying    State = "trying"
	Connected State = "connected"
	// Refused is a service that another computer or an older program explains. It
	// is asked seldom until the target changes.
	Refused State = "refused"
)

const (
	protocol                         = "colab-line-v1"
	messageBytes                     = 1024
	replaced, version                = websocket.StatusCode(4001), websocket.StatusCode(4002)
	dialWait, welcomeWait, closeWait = 20 * time.Second, 10 * time.Second, 500 * time.Millisecond
)

// Target is the service, with what lets this computer in.
type Target struct {
	Address        string // https://name, without a path
	Owner          string // the owner's key
	Registration   uint64 // of this computer, raised with each new key
	Client, Secret string // the service token of Cloudflare Access
}

func (t Target) String() string { return t.Address }

// GoString keeps the secrets out of %#v too.
func (t Target) GoString() string { return strconv.Quote(t.Address) }

func (t Target) header() http.Header {
	h := http.Header{}
	h.Set("User-Agent", "tmt-remote") // Cloudflare refuses the name of a library.
	h.Set("Authorization", "Bearer "+t.Owner)
	h.Set("X-Colab-Registration", strconv.FormatUint(t.Registration, 10))
	h.Set("CF-Access-Client-Id", t.Client)
	h.Set("CF-Access-Client-Secret", t.Secret)
	return h
}

// Line keeps one connection while Run runs, and two while one takes over.
type Line struct {
	Look           time.Duration // how often the target is read again
	First, Longest time.Duration // the pauses between two tries
	Settled        time.Duration // a line this old makes the next pause short again
	Ping, PingWait time.Duration
	Renew          time.Duration // the service ends a line 15 minutes after it let it in

	target func() (Target, error)
	state  atomic.Value
	client *http.Client
}

// New returns a line to what target returns, now and later. An error other than
// ErrNone changes nothing.
func New(target func() (Target, error)) *Line {
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy = nil
	l := &Line{
		Look: 30 * time.Second, First: time.Second, Longest: 5 * time.Minute, Settled: time.Minute,
		Ping: 45 * time.Second, PingWait: 10 * time.Second, Renew: 14 * time.Minute, target: target,
		// A redirect or a proxy would carry the secrets to another place.
		client: &http.Client{Transport: direct, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	l.state.Store(None)
	return l
}

// State returns what the line does now.
func (l *Line) State() State { return l.state.Load().(State) }

// Run returns once ctx has ended and the connection is closed.
func (l *Line) Run(ctx context.Context) {
	defer l.state.Store(None)
	for attempt := 0; ctx.Err() == nil; {
		target, err := l.target()
		if err != nil {
			if errors.Is(err, ErrNone) {
				l.state.Store(None)
			}
			sleep(ctx, l.Look)
			continue
		}
		l.state.Store(Trying)
		began := time.Now()
		again, end := l.follow(ctx, target)
		refused := l.keep(again, target)
		changed := again.Err() != nil
		if !changed {
			wait := l.Longest
			if refused {
				l.state.Store(Refused)
			} else {
				l.state.Store(Trying)
				if time.Since(began) >= l.Settled {
					attempt = 0
				}
				wait = pause(l.First, l.Longest, attempt, rand.Float64())
				attempt++
			}
			sleep(again, wait)
			changed = again.Err() != nil
		}
		if changed {
			attempt = 0
		}
		end()
	}
}

// follow returns a context that ends when the target is no longer this one.
func (l *Line) follow(ctx context.Context, target Target) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for sleep(ctx, l.Look) {
			now, err := l.target()
			if errors.Is(err, ErrNone) || err == nil && now != target {
				cancel()
			}
		}
	}()
	return ctx, func() { cancel(); <-done }
}

// connection is one that is opened, stands or has ended.
type connection struct {
	up, done chan struct{}
	refused  bool // once done
	old      *time.Timer
	end      context.CancelFunc
}

// keep holds a connection until it is lost. One that gets old stays until the
// next one stands, so a question always finds one.
func (l *Line) keep(ctx context.Context, target Target) (refused bool) {
	var all sync.WaitGroup
	defer all.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	open := func() *connection {
		c := &connection{up: make(chan struct{}), done: make(chan struct{}), old: time.NewTimer(l.Renew)}
		var stands context.Context
		stands, c.end = context.WithCancel(ctx)
		all.Go(func() {
			defer close(c.done)
			defer c.end()
			c.refused = l.hold(stands, target, func() { close(c.up) })
		})
		return c
	}
	now := open()
	for {
		select {
		case <-now.done:
			return now.refused
		case <-now.old.C:
		}
		for attempt, renewed := 0, false; !renewed; attempt++ {
			next := open()
			select {
			case <-next.up:
				now.end()
				now, renewed = next, true
				continue
			case <-now.done:
				// The service ends the old one just before it welcomes the next.
				now, renewed = next, true
				continue
			case <-next.done:
			}
			if next.refused {
				return true
			}
			select {
			case <-now.done:
				return false
			case <-time.After(pause(l.First, l.Longest, attempt, rand.Float64())):
			}
		}
	}
}

// hold opens a connection and answers over it until either side ends it. It
// calls up once the service took it, and reports whether trying again soon makes
// no sense.
func (l *Line) hold(ctx context.Context, target Target, up func()) (refused bool) {
	dial, cancel := context.WithTimeout(ctx, dialWait)
	defer cancel()
	var wire io.Closer
	client := *l.client
	client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		reply, err := l.client.Transport.RoundTrip(r)
		if err == nil {
			wire = reply.Body
		}
		return reply, err
	})
	c, reply, err := websocket.Dial(dial, target.Address+"/owner/line", &websocket.DialOptions{
		HTTPClient: &client, HTTPHeader: target.header(), Subprotocols: []string{protocol},
	})
	if err != nil {
		if reply != nil {
			switch reply.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict:
				return true
			}
		}
		return false
	}
	defer c.CloseNow()
	if c.Subprotocol() != protocol {
		return false
	}
	c.SetReadLimit(messageBytes)

	// The library's Close waits long for the peer, and its CloseNow then waits for
	// that. Only the end of the connection below them cuts both short.
	cut := func() { _ = wire.Close() }
	stands, end := context.WithCancelCause(ctx)
	var beside sync.WaitGroup
	defer beside.Wait()
	defer cut()
	defer end(errOver)
	beside.Go(func() {
		<-stands.Done()
		code := websocket.StatusNormalClosure
		switch context.Cause(stands) {
		case errOver:
			return
		case errUnknown:
			code = websocket.StatusPolicyViolation
		}
		late := time.AfterFunc(closeWait, cut)
		defer late.Stop()
		_ = c.Close(code, "")
	})
	if !write(c, message{Type: "hello", Version: 1}) {
		return false
	}
	silent := time.AfterFunc(welcomeWait, cut)
	defer silent.Stop()
	for welcomed := false; ; {
		kind, raw, err := c.Read(context.Background())
		if err != nil {
			code := websocket.CloseStatus(err)
			return code == replaced || code == version
		}
		if stands.Err() != nil {
			continue
		}
		said, ok := parse(kind, raw)
		switch {
		case ok && !welcomed && said.Type == "welcome":
			welcomed = true
			silent.Stop()
			l.state.Store(Connected)
			up()
			beside.Go(func() { l.ping(stands, c, cut) })
		case ok && welcomed && said.Type == "ask":
			if !write(c, message{Type: "answer", Nonce: said.Nonce}) {
				return false
			}
		default:
			end(errUnknown)
		}
	}
}

// Why a line ends, when it is not this computer that stops.
var errOver, errUnknown = errors.New("over"), errors.New("not in version 1")

// ping keeps the connection open on its way, and finds one that is dead without
// a close, as after a sleep. The service sleeps on while it is answered.
func (l *Line) ping(ctx context.Context, c *websocket.Conn, cut func()) {
	for sleep(ctx, l.Ping) {
		// Ending ctx during its write would cut the connection without a word.
		wait, cancel := context.WithTimeout(context.Background(), l.PingWait)
		err := c.Ping(wait)
		cancel()
		if err != nil && ctx.Err() == nil {
			cut()
			return
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

type message struct {
	Channel int    `json:"channel"`
	Type    string `json:"type"`
	Version int    `json:"version,omitzero"`
	Nonce   string `json:"nonce,omitzero"`
}

var nonces = regexp.MustCompile(`^[\w-]{22}$`)

// parse takes only what version 1 knows, with exactly its members.
func parse(kind websocket.MessageType, raw []byte) (message, bool) {
	var said struct {
		Channel *int    `json:"channel"`
		Type    string  `json:"type"`
		Version *int    `json:"version"`
		Nonce   *string `json:"nonce"`
	}
	if kind != websocket.MessageText || json.Unmarshal(raw, &said, json.RejectUnknownMembers(true)) != nil ||
		said.Channel == nil || *said.Channel != 0 {
		return message{}, false
	}
	switch said.Type {
	case "welcome":
		return message{Type: said.Type}, said.Version != nil && *said.Version == 1 && said.Nonce == nil
	case "ask":
		if said.Version != nil || said.Nonce == nil || !nonces.MatchString(*said.Nonce) {
			return message{}, false
		}
		return message{Type: said.Type, Nonce: *said.Nonce}, true
	}
	return message{}, false
}

func write(c *websocket.Conn, m message) bool {
	raw, err := json.Marshal(m)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), dialWait)
	defer cancel()
	return c.Write(ctx, websocket.MessageText, raw) == nil
}

// pause doubles from first to longest, less up to a half by chance, so that
// computers that lost the service together do not come back together.
func pause(first, longest time.Duration, attempt int, random float64) time.Duration {
	d := longest
	if attempt < 32 && first<<attempt < longest {
		d = first << attempt
	}
	return d - time.Duration(random*float64(d)/2)
}

// sleep reports whether ctx still stands after d.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
