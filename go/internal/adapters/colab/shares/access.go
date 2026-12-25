package shares

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/coder/websocket"
)

// Access is what a hosted service is closed with: Cloudflare Access stands before
// it and lets in one person and two service tokens. Client and Secret are this
// computer's token, which opens the owner's part alone.
type Access struct {
	Team     string `json:"team"`
	Audience string `json:"audience"`
	Client   string `json:"client"`
	Secret   string `json:"secret"`
	// Proven tells that Access stood before the empty Worker, and let this
	// computer through with a live connection.
	Proven bool `json:"proven,omitempty"`
}

var (
	// ErrAccess reports that Cloudflare Access did not let this computer in.
	ErrAccess = errors.New("Cloudflare Access did not let this computer in")
	// ErrOpen reports a service that a stranger reaches.
	ErrOpen = errors.New("a request without a sign-in reached the Worker")
	// ErrNoSocket reports an Access that lets requests in, but no live connection.
	ErrNoSocket = errors.New("Cloudflare Access let no live connection through")
)

// agent names the program: Cloudflare refuses the usual name of a library.
const agent = "tmt-colab"

func (a *Access) sign(h http.Header) {
	h.Set("User-Agent", agent)
	if a != nil {
		h.Set("CF-Access-Client-Id", a.Client)
		h.Set("CF-Access-Client-Secret", a.Secret)
	}
}

// answered reports a refusal by Access itself: a way to its sign-in, or a plain no.
func (a *Access) answered(reply *http.Response) bool {
	if a == nil {
		return false
	}
	switch reply.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return true
	case http.StatusFound:
		to, err := url.Parse(reply.Header.Get("Location"))
		return err == nil && to.Scheme == "https" && to.Host == a.Team
	}
	return false
}

// knock asks for the service's front page, and returns the code of our Worker, or
// ErrAccess when Access answered in its place.
func (w Workspace) knock(ctx context.Context, header func(http.Header)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, w.Address+"/", nil)
	if err != nil {
		return "", err
	}
	header(r.Header)
	reply, err := client.Do(r)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer reply.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(reply.Body, 64<<10))
	var told struct{ Code string }
	if err == nil && json.Unmarshal(raw, &told) == nil && told.Code != "" {
		return told.Code, nil
	}
	if w.Access.answered(reply) {
		return "", ErrAccess
	}
	return "", fmt.Errorf("%w: status %d", ErrUnreachable, reply.StatusCode)
}

// Fenced reports whether Access turns strangers away before our Worker: one with
// nothing, one with a wrong secret, and one who asks for a live connection.
func (w Workspace) Fenced(ctx context.Context) error {
	wrong := *w.Access
	wrong.Secret = NewKey()
	for _, header := range []func(http.Header){
		(*Access)(nil).sign,
		wrong.sign,
		func(h http.Header) {
			(*Access)(nil).sign(h)
			h.Set("Connection", "Upgrade")
			h.Set("Upgrade", "websocket")
			h.Set("Sec-WebSocket-Version", "13")
			h.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		},
	} {
		code, err := w.knock(ctx, header)
		if err == nil {
			return fmt.Errorf("%w: %s", ErrOpen, code)
		}
		if !errors.Is(err, ErrAccess) {
			return err
		}
	}
	return nil
}

// Enters reports whether this computer gets through to the empty Worker, which
// says whom it sees, also over a live connection. A page cannot do without one.
func (w Workspace) Enters(ctx context.Context) error {
	code, err := w.knock(ctx, w.Access.sign)
	if err != nil {
		return err
	}
	if code != "SHARE_DOOR" {
		return fmt.Errorf("%w: the Worker said %s", ErrAccess, code)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	header := http.Header{}
	w.Access.sign(header)
	socket, _, err := websocket.Dial(ctx, w.Address+"/", &websocket.DialOptions{HTTPClient: client, HTTPHeader: header})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoSocket, err)
	}
	defer socket.CloseNow()
	_, said, err := socket.Read(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoSocket, err)
	}
	if string(said) != "owner" {
		return fmt.Errorf("%w: the Worker took it for %q", ErrAccess, said)
	}
	return nil
}
