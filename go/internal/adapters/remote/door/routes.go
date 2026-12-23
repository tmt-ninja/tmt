package door

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// AttemptsPerMinute bounds unauthenticated /r/ attempts.
const AttemptsPerMinute = 20

// Where each peer has an address of its own, these keep one of them from
// using up what all share.
const (
	SocketsPerPeer           = 8
	AttemptsPerPeerPerMinute = 5
)

// peerOf is one peer of a direct binding: an IPv4 address or an IPv6 /64.
func peerOf(address netip.Addr) netip.Addr {
	address = address.Unmap().WithZone("")
	if address.Is4() {
		return address
	}
	prefix, _ := address.Prefix(64)
	return prefix.Addr()
}

// Operations are the binding routes under the route prefix; declarations may
// not shadow them.
var Operations = [...]string{"/append", "/subscribe", "/ack", "/pair"}

// Routes is the Remote binding on the door: /pair enrollment, the
// session.open control on /append, and signed append, subscribe and ack.
// Application effects belong to the composed message service.
type Routes struct {
	prefix    string
	bodyLimit int
	pairing   pairing.Enroller
	invites   *pairing.Invites
	sessions  *session.Sessions
	messages  *session.MessageService
	now       func() time.Time

	mu       sync.Mutex
	attempts int
	// peers counts the attempts of each peer; nil when peers share an address.
	peers map[netip.Addr]int
	reset time.Time
}

// NewRoutes takes the Core-advertised decoded input bound and the machine's
// stable /r/<16 lowercase base32> route prefix.
func NewRoutes(inputLimit int, prefix string) (*Routes, error) {
	if inputLimit <= 0 || inputLimit > CoreInputBytes || !remotestore.ValidRoutePrefix(prefix) {
		return nil, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid remote input bound or route prefix.")
	}
	return &Routes{prefix: prefix, bodyLimit: 4*((inputLimit+2)/3) + remoteprotocol.MetadataBytes, now: time.Now}, nil
}

// WithPairing lets /pair submit to the open offer.
func (r *Routes) WithPairing(p *pairing.Service) *Routes { r.pairing = p; return r }

// WithSessions lets /append open door sessions.
func (r *Routes) WithSessions(s *session.Sessions) *Routes { r.sessions = s; return r }

// WithMessages lets signed messages reach the message service.
func (r *Routes) WithMessages(m *session.MessageService) *Routes { r.messages = m; return r }

// Prefix is the route prefix; it is not a credential.
func (r *Routes) Prefix() string { return r.prefix }

func (r *Routes) suffix(path string) string {
	suffix, ok := strings.CutPrefix(path, r.prefix)
	if !ok || !slices.Contains(Operations[:], suffix) {
		return ""
	}
	return suffix
}

func (r *Routes) attempt(req *http.Request) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if !now.Before(r.reset) {
		r.attempts, r.reset = 0, now.Add(time.Minute)
		clear(r.peers)
	}
	// Above the shared bound no peer is recorded, so the map stays small.
	if r.peers != nil && r.attempts < AttemptsPerMinute {
		address, err := netip.ParseAddrPort(req.RemoteAddr)
		if err != nil {
			return false
		}
		peer := peerOf(address.Addr())
		if r.peers[peer] >= AttemptsPerPeerPerMinute {
			return false
		}
		r.peers[peer]++
	}
	r.attempts++
	return r.attempts <= AttemptsPerMinute
}

// Admit refuses any route outside the binding, and any request a binding
// route never takes, before its body is read.
func (r *Routes) Admit(req *http.Request) (int, *Reply) {
	suffix := r.suffix(req.RequestURI)
	if r.invites != nil && suffix != "/pair" && suffix != "/append" {
		return 0, Empty(404)
	}
	if suffix == "" || req.Method != "POST" || Upgrade(req) {
		return 0, Empty(404)
	}
	// The door cookie is scoped to the mount space: a cookie here is never
	// a session, and a cookie alone never reaches an operation or pairing.
	if len(req.Header.Values("Cookie")) != 0 || req.Header.Get("Content-Type") != "application/json" || req.ContentLength < 0 || len(req.Header.Values("Content-Length")) == 0 {
		return 0, Empty(400)
	}
	if suffix == "/pair" {
		if !r.attempt(req) {
			return 0, Empty(429)
		}
		return remoteprotocol.PairBodyBytes, nil
	}
	return r.bodyLimit, nil
}

// Serve answers one admitted binding request.
func (r *Routes) Serve(ctx context.Context, req *http.Request, body []byte) *Reply {
	origin := Origin(req)
	var (
		answer []byte
		err    error
	)
	switch r.suffix(req.RequestURI) {
	case "/append":
		var cookie string
		answer, cookie, err = r.append(ctx, origin, body)
		if err == nil && cookie != "" {
			reply := Empty(200)
			reply.Body = answer
			reply.Header = append(reply.Header, [2]string{"set-cookie", cookie})
			return reply
		}
	case "/subscribe":
		if r.messages == nil {
			err = session.ErrClosed
		} else {
			answer, err = r.messages.Subscribe(ctx, origin, body)
		}
	case "/ack":
		if r.messages == nil {
			err = session.ErrClosed
		} else {
			answer, err = r.messages.Ack(ctx, origin, body)
		}
	case "/pair":
		return r.pair(ctx, origin, body)
	default:
		return Empty(404)
	}
	if err != nil {
		if r.attempt(req) {
			return Empty(404)
		}
		return Empty(429)
	}
	reply := Empty(200)
	reply.Body = answer
	return reply
}

// append decodes once for both readers of /append: the session.open control
// under the pair body bound and the message owner under its input limit,
// each admitting exactly what its own decode of these bytes would admit.
func (r *Routes) append(ctx context.Context, origin *string, body []byte) ([]byte, string, error) {
	limit := remoteprotocol.PairBodyBytes
	if r.messages != nil {
		limit = max(r.messages.InputLimit(), remoteprotocol.PairBodyBytes)
	}
	message, ok := remoteprotocol.DecodeSignedMessage(body, limit)
	if !ok {
		return nil, "", session.ErrClosed
	}
	if message.Within(len(body), remoteprotocol.PairBodyBytes) && r.sessions != nil {
		if opened, ok := r.sessions.OpenMessage(ctx, origin, message); ok {
			return opened.Response, opened.Cookie, nil
		}
	}
	if r.invites != nil {
		return r.networkRequest(ctx, origin, message)
	}
	if r.messages == nil || !message.Within(len(body), r.messages.InputLimit()) {
		return nil, "", session.ErrClosed
	}
	answer, err := r.messages.AppendMessage(ctx, origin, message)
	return answer, "", err
}

func (r *Routes) pair(ctx context.Context, origin *string, body []byte) *Reply {
	if r.pairing == nil {
		return Empty(404)
	}
	wire, cancel := pairingWire(body)
	result := r.pairing.Submit(ctx, wire, origin, cancel)
	switch result.Outcome {
	case pairing.DescriptorReady:
		reply := Empty(200)
		reply.Body = result.Receipt
		return reply
	case pairing.Receipt:
		reply := Empty(200)
		encoded, err := json.Marshal(map[string]string{
			"receipt":     base64.RawURLEncoding.EncodeToString(result.Receipt),
			"serverProof": base64.RawURLEncoding.EncodeToString(result.Proof[:]),
		}, json.Deterministic(true))
		if err != nil {
			return Empty(404)
		}
		reply.Body = encoded
		return reply
	case pairing.Pending:
		reply := Empty(202)
		reply.Body = []byte(`{"state":"pending"}`)
		return reply
	case pairing.Cancelled:
		return Empty(204)
	}
	// Pre-authentication refusals are generic and reveal nothing.
	return Empty(404)
}

// pairingWire splits a browser cancellation, an object whose "cancel" member
// is true, from the candidate it carries.
func pairingWire(body []byte) ([]byte, bool) {
	var members map[string]jsontext.Value
	if json.Unmarshal(body, &members) != nil || string(members["cancel"]) != "true" {
		return body, false
	}
	delete(members, "cancel")
	wire, err := json.Marshal(members, json.Deterministic(true))
	if err != nil {
		return body, false
	}
	return wire, true
}

// WithInvites selects network enrolment without opening a local offer.
func (r *Routes) WithInvites(n *pairing.Invites) *Routes { r.pairing, r.invites = n, n; return r }

// WithPeerLimit bounds each peer's attempts. Behind a proxy all peers have the
// proxy's address, so only the proxy can tell them apart.
func (r *Routes) WithPeerLimit() { r.peers = make(map[netip.Addr]int) }

func (r *Routes) networkRequest(ctx context.Context, origin *string, msg remoteprotocol.SignedMessage) ([]byte, string, error) {
	p, refusal := r.sessions.AdmitMessage(ctx, session.Append, origin, msg)
	if refusal != nil {
		if refusal.Signed != nil {
			return refusal.Signed, "", nil
		}
		return nil, "", session.ErrClosed
	}
	defer p.Release()
	var answer any
	var err error
	switch msg.Envelope().Operation {
	case "network.invite":
		var in remotestore.InviteRequest
		if json.Unmarshal(msg.Input, &in, json.RejectUnknownMembers(true)) != nil {
			return nil, "", session.ErrClosed
		}
		if r.invites.Hub {
			// On a hub nobody brings an agent or another device over the
			// network. A device may only replace its own key.
			if !in.Self || !in.Rotate {
				return nil, "", session.ErrClosed
			}
		}
		_, err = p.WithStore(ctx, func(_ *remotestore.Store) error {
			var issueErr error
			answer, issueErr = r.invites.Issue(ctx, &p.Grant, in)
			return issueErr
		})
	case "network.status":
		member, e := r.invites.Store.Principal(ctx, p.Grant)
		err = e
		answer = map[string]any{"memberId": member.ID, "memberRole": member.Role, "kind": member.Kind, "origins": []string{r.invites.Origin}}
	default:
		return nil, "", session.ErrClosed
	}
	var limit *remoteprotocol.Error
	if errors.As(err, &limit) && limit.Code == remotestore.MemberLimit {
		answer, err = map[string]any{"error": map[string]string{"code": limit.Code, "message": limit.Message}}, nil
	}
	if err != nil {
		return nil, "", err
	}
	raw, err := p.Response(ctx, answer)
	return raw, "", err
}
