package serve

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// Page-scoped read capabilities. A reader session never signs or grants
// write authority; each frame rechecks the live owner log.
const (
	readerChallengePath = "/api/readers/challenge"
	readerSessionPath   = "/api/readers/session"
	readerProtocol      = "colab-reader-v1."
	readerChallengeMS   = 60_000
	readerSessionMS     = 600_000
	readerCap           = 64
)

type readerSession struct {
	scope   scope
	chain   *colabmodel.CertificateChain // nil for a public reader
	expires uint64
	input   []byte    // the challenge to sign, until exchanged
	ticket  *[32]byte // the session token's digest, until upgraded
	active  bool
}

type readerSessions struct {
	sync.Mutex
	m map[string]*readerSession
}

func readerNow() uint64 { return uint64(time.Now().UnixMilli()) }

func (s *Server) readerRequest(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != "POST" || r.Header.Get("Upgrade") != "" {
		respond(w, 400, object{"code": "INVALID"})
		return
	}
	if r.ContentLength > 64<<10 {
		deny(w, 413)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		deny(w, 400)
		return
	}
	var out object
	if name == readerChallengePath {
		out, err = s.readerChallenge(r, body)
	} else {
		out, err = s.readerExchange(r, body)
	}
	switch {
	case err == nil:
		respond(w, 200, out)
	case err == colabstore.ErrCapacity:
		respond(w, 503, object{"code": "CAPACITY"})
	case err == colabstore.ErrInvalid:
		respond(w, 400, object{"code": "INVALID"})
	default:
		respond(w, 403, object{"code": "DENIED"})
	}
}

func (s *Server) readerChallenge(r *http.Request, body []byte) (object, error) {
	var req struct {
		Kind  string `json:"kind"`
		Space string `json:"space"`
		Page  string `json:"page"`
		Chain string `json:"chain,omitempty"`
	}
	if strict(body, &req) != nil || req.Kind != "public" && req.Kind != "link" || req.Kind == "public" && req.Chain != "" || !colabmodel.ValidSpaceID(req.Space) || !colabmodel.ValidGeneratedID(req.Page) {
		return nil, colabstore.ErrInvalid
	}
	if req.Space != s.Space() {
		return nil, colabstore.ErrDenied
	}
	var chain *colabmodel.CertificateChain
	digest := [32]byte{}
	if req.Kind == "link" {
		raw, ok := colabmodel.Binary(req.Chain, 16<<10)
		if !ok {
			return nil, colabstore.ErrInvalid
		}
		c, err := colabmodel.ParseCertificateChain(raw)
		if err != nil {
			return nil, colabstore.ErrInvalid
		}
		if digest, err = c.Digest(); err != nil {
			return nil, colabstore.ErrInvalid
		}
		chain = c
	}
	now := readerNow()
	epoch, _, err := s.owner.Store.AdmitReader(r.Context(), s.owner.Key, req.Page, chain, now)
	if err != nil {
		return nil, err
	}
	id, err := s.readerID(r)
	if err != nil {
		return nil, err
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	expires := now + readerChallengeMS
	sc := scope{Space: req.Space, Page: req.Page, Epoch: number(epoch)}
	input, err := colabmodel.ReaderSessionInput(id, nonce, sc.Space, sc.Page, sc.Epoch, digest, expires)
	if err != nil {
		return nil, err
	}
	s.readers.Lock()
	defer s.readers.Unlock()
	for key, session := range s.readers.m {
		if !session.active && session.expires <= now {
			delete(s.readers.m, key)
		}
	}
	if len(s.readers.m) >= readerCap {
		return nil, colabstore.ErrCapacity
	}
	if s.readers.m == nil {
		s.readers.m = map[string]*readerSession{}
	}
	if s.readers.m[id] != nil {
		return nil, colabstore.ErrDenied
	}
	s.readers.m[id] = &readerSession{scope: sc, chain: chain, expires: expires, input: input}
	return object{"challengeId": id, "nonce": encode(nonce[:]), "space": sc.Space, "page": sc.Page, "epoch": sc.Epoch, "chainDigest": encode(digest[:]), "expiresAt": expires}, nil
}

// readerID is a fresh principal that cannot alias a registered device.
func (s *Server) readerID(r *http.Request) (string, error) {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	h := hex.EncodeToString(b[:])
	id := h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	known, err := s.owner.Store.KnownDevice(r.Context(), id)
	if err != nil || known {
		return "", colabstore.ErrDenied
	}
	return id, nil
}

func (s *Server) readerExchange(r *http.Request, body []byte) (object, error) {
	var req struct {
		Kind      string `json:"kind"`
		ID        string `json:"challengeId"`
		Signature string `json:"signature,omitempty"`
	}
	if strict(body, &req) != nil || req.Kind != "public" && req.Kind != "link" || !colabmodel.ValidGeneratedID(req.ID) {
		return nil, colabstore.ErrInvalid
	}
	s.readers.Lock()
	defer s.readers.Unlock()
	// A failed proof consumes its challenge: it never mints two tickets.
	session := s.readers.m[req.ID]
	if session == nil || session.input == nil {
		return nil, colabstore.ErrDenied
	}
	delete(s.readers.m, req.ID)
	now := readerNow()
	if now >= session.expires || (session.chain == nil) != (req.Kind == "public") {
		return nil, colabstore.ErrDenied
	}
	if _, _, err := s.owner.Store.AdmitReader(r.Context(), s.owner.Key, session.scope.Page, session.chain, now); err != nil {
		return nil, err
	}
	if session.chain != nil {
		signature, ok := colabmodel.Binary(req.Signature, 64)
		cert, err := session.chain.Certificate()
		if !ok || err != nil || !colabmodel.VerifySignature(cert.SigningKey[:], session.input, signature) {
			return nil, colabstore.ErrDenied
		}
	} else if req.Signature != "" {
		return nil, colabstore.ErrInvalid
	}
	var token [32]byte
	rand.Read(token[:])
	ticket := sha256.Sum256(token[:])
	session.input, session.ticket, session.expires = nil, &ticket, now+readerSessionMS
	s.readers.m[req.ID] = session
	owner := s.owner.Key.OwnerPublic()
	return object{"principal": req.ID, "token": encode(token[:]), "space": session.scope.Space, "page": session.scope.Page, "epoch": session.scope.Epoch, "ownerKey": encode(owner[:]), "expiresAt": session.expires}, nil
}

// readerToken is the one ticket a reader upgrade may offer as a subprotocol.
func readerToken(offered string) ([32]byte, bool, error) {
	var token [32]byte
	found := false
	for _, p := range strings.Split(offered, ",") {
		value, ok := strings.CutPrefix(strings.TrimSpace(p), readerProtocol)
		if !ok {
			continue
		}
		raw, valid := colabmodel.Binary(value, 32)
		if found || !valid || len(raw) != 32 {
			return token, false, colabstore.ErrInvalid
		}
		token, found = [32]byte(raw), true
	}
	return token, found, nil
}

// upgradeReader activates the session whose ticket the token opens.
func (s *Server) upgradeReader(token [32]byte) (string, error) {
	digest := sha256.Sum256(token[:])
	s.readers.Lock()
	defer s.readers.Unlock()
	for id, session := range s.readers.m {
		if session.ticket != nil && hmac.Equal(session.ticket[:], digest[:]) {
			if readerNow() >= session.expires {
				return "", colabstore.ErrDenied
			}
			session.ticket, session.active = nil, true
			return id, nil
		}
	}
	return "", colabstore.ErrDenied
}

// checkReader returns an active session after checking it against the live
// owner log and its scope.
func (s *Server) checkReader(ctx context.Context, id string, sc scope) (*readerSession, error) {
	s.readers.Lock()
	session := s.readers.m[id]
	s.readers.Unlock()
	now := readerNow()
	if session == nil || !session.active || session.scope != sc || now >= session.expires {
		return nil, colabstore.ErrDenied
	}
	epoch, _, err := s.owner.Store.AdmitReader(ctx, s.owner.Key, sc.Page, session.chain, now)
	if err != nil && !refused(err) {
		return nil, errors.Join(colabstore.ErrDenied, errUnchecked)
	}
	if err != nil || number(epoch) != sc.Epoch {
		return nil, colabstore.ErrDenied
	}
	return session, nil
}

func (s *Server) releaseReader(id string) {
	s.readers.Lock()
	delete(s.readers.m, id)
	s.readers.Unlock()
}
