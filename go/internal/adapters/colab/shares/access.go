package shares

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Access is what a hosted service is closed with: Cloudflare Access stands before
// it and lets in one person and one service token. Client and Secret are that
// token, this computer's, which opens the owner's part alone.
type Access struct {
	Team     string `json:"team"`
	Audience string `json:"audience"`
	Client   string `json:"client"`
	Secret   string `json:"secret"`
	// Person is the hash that the service knows the person by, and Name what
	// stands beside their comments. A service from before both has neither.
	Person string `json:"person,omitempty"`
	Name   string `json:"name,omitempty"`
	// Proven tells that Access stood before the empty Worker, and let this
	// computer through with a live connection.
	Proven bool `json:"proven,omitempty"`
}

var (
	// ErrAccess reports that Cloudflare Access did not let this computer in.
	ErrAccess = errors.New("Cloudflare Access did not let this computer in")
	// errSentOn is the ErrAccess that only the team's own application gives.
	errSentOn = fmt.Errorf("%w: it asks for a sign-in", ErrAccess)
	// ErrOpen reports a service that a stranger reaches.
	ErrOpen = errors.New("a request without a sign-in reached the Worker")
	// ErrAnother reports a name that leads to another Worker, or to an older upload.
	ErrAnother = errors.New("the name does not lead to the Worker of this upload")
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

// answered returns the refusal by Access: a way to its sign-in, or a plain no,
// which something else before the Worker can give as well.
func (a *Access) answered(reply *http.Response) error {
	if a == nil {
		return nil
	}
	switch reply.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrAccess
	case http.StatusFound:
		to, err := url.Parse(reply.Header.Get("Location"))
		if err == nil && to.Scheme == "https" && to.Host == a.Team {
			return errSentOn
		}
	}
	return nil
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
	if err := w.Access.answered(reply); err != nil {
		return "", err
	}
	return "", fmt.Errorf("%w: status %d", ErrUnreachable, reply.StatusCode)
}

// Fenced reports whether Access turns strangers away before our Worker: one with
// nothing, one with a wrong secret, and one who asks for a live connection. The
// first has to be sent to the team's sign-in: a plain no is not proof of Access.
func (w Workspace) Fenced(ctx context.Context) error {
	wrong := *w.Access
	wrong.Secret = NewKey()
	for i, header := range []func(http.Header){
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
		if i == 0 && !errors.Is(err, errSentOn) {
			return fmt.Errorf("%w: a stranger is refused, but not sent to the sign-in of %s", ErrUnreachable, w.Access.Team)
		}
	}
	return nil
}

// Enters reports whether this computer gets through to the empty Worker, also over
// a live connection: a page cannot do without one. There the Worker says whom it
// sees and proof, the value of its last upload, so it is no other Worker.
func (w Workspace) Enters(ctx context.Context, proof string) error {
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
	who, value, _ := strings.Cut(string(said), " ")
	if value != proof || proof == "" {
		return ErrAnother
	}
	if who != "owner" {
		return fmt.Errorf("%w: the Worker took it for %q", ErrAccess, who)
	}
	return nil
}
