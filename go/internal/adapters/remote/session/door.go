package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/edsig"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const (
	// CookieName is the door cookie; its value is the base64url of a 256-bit
	// random token, of which serve keeps only the SHA-256.
	CookieName = "tmt_door"
	// ClockSkew is the accepted distance between a control's timestamp and
	// machine time.
	ClockSkew = 60 * time.Second
	// Idle ends a session unused for this long; the page reopens it silently.
	Idle = 12 * time.Hour
	// UnattachedIdle is the reattach grace of a session without a mounted
	// transport.
	UnattachedIdle = 60 * time.Second
	// MaintenanceInterval is the minimum interval between background session
	// authority and cleanup scans.
	MaintenanceInterval = time.Second
	// currentWait bounds how long a currentness check waits for the live
	// fence before it gives up without an answer.
	currentWait = 250 * time.Millisecond
	// nonceLimit bounds remembered session.open nonces; beyond it opens refuse.
	nonceLimit = 4096
	// openBodyBytes is the decoded payload bound of a session.open control.
	openBodyBytes = 16 * 1024
)

// endReason is the private end policy; each wire code has one owner.
type endReason string

const (
	endIdle         endReason = "REMOTE_SESSION_ENDED"
	endEvicted      endReason = "REMOTE_SESSION_EVICTED"
	endGrantChanged endReason = "REMOTE_GRANT_CHANGED"
	endServeStopped endReason = "REMOTE_SERVE_STOPPED"
	endClosed       endReason = "REMOTE_CLOSED"
)

// storedEnd maps a recorded code back to its reason; an unknown code reads
// as closed.
func storedEnd(code string) endReason {
	switch reason := endReason(code); reason {
	case endIdle, endEvicted, endGrantChanged, endServeStopped, endClosed:
		return reason
	}
	return endClosed
}

// authorityEnd is why a session under revision can no longer act, or "".
func authorityEnd(grant remoteprotocol.Grant, exists bool, revision, now uint64) endReason {
	switch {
	case exists && grant.LiveAt(now) && grant.Revision == revision:
		return ""
	case exists && grant.LiveAt(now):
		return endGrantChanged
	default:
		return endClosed
	}
}

// Signer is the machine's long-term Ed25519 key.
type Signer interface {
	Public() [32]byte
	Sign(message []byte) [64]byte
}

// Config is what a door's session owner is built from.
type Config struct {
	MachineID  string
	WindowID   string
	DoorOrigin string
	// CookiePath is "<prefix>/x/": the cookie reaches mounted pages only.
	CookiePath string
	Key        Signer
	Store      *remotestore.Store
	Idle       time.Duration
	// Clock is the monotonic idle clock; nil uses time.Now.
	Clock Clock
	// SessionLimit reads the current per-device session cap; nil means none.
	SessionLimit func() *int
}

// Sessions owns the live door sessions. Lock order is the live fence, then
// the store.
type Sessions struct {
	cfg Config

	mu      sync.Mutex
	live    live
	changed chan struct{}

	storeMu sync.Mutex
}

type live struct {
	generation      uint64
	stopped         bool
	lastMaintenance *time.Time
	bySession       map[string]*entry
	// byToken maps a cookie token's SHA-256 to its session ID.
	byToken map[[32]byte]string
	// latestToken is the one latest-issued browser cookie per device; it can
	// outlive the session that issued it.
	latestToken map[string][32]byte
	// nonces maps (clientId, clientNonce) to when it may be forgotten.
	nonces map[[2]string]uint64
}

type entry struct {
	id            string
	clientID      string
	busy          *atomic.Bool
	token         *[32]byte
	grantRevision uint64
	state         *State
}

// New returns a running session owner.
func New(cfg Config) *Sessions {
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	return &Sessions{cfg: cfg, changed: make(chan struct{}), live: live{
		bySession: map[string]*entry{}, byToken: map[[32]byte]string{},
		latestToken: map[string][32]byte{}, nonces: map[[2]string]uint64{},
	}}
}

func (l *live) issueCookie(client, id string, hash [32]byte) {
	if previous, ok := l.latestToken[client]; ok {
		// Keep live sessions' own tokens; a superseded alias is dead weight.
		owner, mapped := l.byToken[previous]
		session := l.bySession[owner]
		if !mapped || session == nil || session.token == nil || *session.token != previous {
			delete(l.byToken, previous)
		}
	}
	l.latestToken[client] = hash
	l.byToken[hash] = id
}

func (l *live) removeCookie(removed *entry, survivor string) {
	latest, hasLatest := l.latestToken[removed.clientID]
	carriedLatest := hasLatest && l.byToken[latest] == removed.id
	// Include aliases: the session's own token alone does not own every
	// mapping to this carrier.
	for hash, id := range l.byToken {
		if id == removed.id {
			delete(l.byToken, hash)
		}
	}
	if survivor != "" {
		if carriedLatest {
			l.byToken[latest] = survivor
		}
		return
	}
	for hash, id := range l.byToken {
		if session := l.bySession[id]; session == nil || session.clientID == removed.clientID {
			delete(l.byToken, hash)
		}
	}
	delete(l.latestToken, removed.clientID)
}

func (s *Sessions) signal() {
	s.live.generation++
	close(s.changed)
	s.changed = make(chan struct{})
}

// Changed wakes journal waiters after a durable change.
func (s *Sessions) Changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.signal()
}

// DoorOrigin is the loopback origin this door serves.
func (s *Sessions) DoorOrigin() string { return s.cfg.DoorOrigin }

// Opened is a machine-signed session.open response and, for a browser
// device on this door, its Set-Cookie value.
type Opened struct {
	Response []byte
	Cookie   string
}

// Open admits one session.open control from /append. Unauthenticated
// failures are opaque; a verified fresh control can get a signed rejection.
func (s *Sessions) Open(ctx context.Context, requestOrigin *string, body []byte) (Opened, bool) {
	message, ok := remoteprotocol.DecodeSignedMessage(body, openBodyBytes)
	if !ok {
		return Opened{}, false
	}
	return s.OpenMessage(ctx, requestOrigin, message)
}

// OpenMessage is Open for a message already decoded within the open bound.
func (s *Sessions) OpenMessage(ctx context.Context, requestOrigin *string, message remoteprotocol.SignedMessage) (Opened, bool) {
	now, ok := wallNow()
	if !ok {
		return Opened{}, false
	}
	envelope := message.Envelope()
	if envelope.Kind != "control" || envelope.Operation != "session.open" {
		return Opened{}, false
	}
	if envelope.WindowID != s.cfg.WindowID && remoteprotocol.NetworkOrigin(s.cfg.DoorOrigin) {
		// An authenticated device can learn the new window after restart. A stale
		// open never establishes a session or advances a sequence.
		if _, valid := clientNonce(message.Input); !valid {
			return Opened{}, false
		}
		grant, valid := s.verifyDevice(ctx, requestOrigin, message, now)
		if !valid || !grant.LiveAt(now) {
			return Opened{}, false
		}
		reply, err := s.rejectedOpen(ctx, message, map[string]any{"error": map[string]string{"code": "REMOTE_WINDOW_CHANGED", "windowId": s.cfg.WindowID}}, now)
		return reply, err == nil
	}
	grant, ok := s.authenticateKey(ctx, requestOrigin, message, now)
	if !ok {
		return Opened{}, false
	}
	nonce, ok := clientNonce(message.Input)
	if !ok {
		return Opened{}, false
	}
	var limit *int
	if s.cfg.SessionLimit != nil {
		limit = s.cfg.SessionLimit()
	}
	if s.Maintain(ctx) != nil {
		return Opened{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live.stopped {
		return Opened{}, false
	}
	validity := uint64(2 * ClockSkew.Milliseconds())
	for key, forget := range s.live.nonces {
		if forget <= now {
			delete(s.live.nonces, key)
		}
	}
	key := [2]string{grant.ClientID, nonce}
	if _, seen := s.live.nonces[key]; seen || len(s.live.nonces) >= nonceLimit {
		return Opened{}, false
	}
	rejected, current, ok := s.recheckOpen(ctx, message, grant, key, now+validity, now)
	if !ok {
		return Opened{}, false
	}
	if rejected != nil {
		return *rejected, true
	}
	grant = current
	// A configured limit is enforced at open, including a lowered limit.
	for limit != nil && s.deviceSessions(grant.ClientID) >= *limit {
		var oldest *entry
		for _, session := range s.live.bySession {
			if session.clientID == grant.ClientID && !session.state.HasTransport() &&
				(oldest == nil || session.state.Idle() > oldest.state.Idle()) {
				oldest = session
			}
		}
		if oldest == nil {
			refusal := sessionLimitRefusal{Error: sessionLimitError{Code: "REMOTE_SESSION_LIMIT",
				Message: "Device session limit reached; close another page or change the session limit.",
				Limit:   *limit, SettingsURL: s.cfg.DoorOrigin + "/remote/settings"}}
			opened, err := s.rejectedOpen(ctx, message, refusal, now)
			return opened, err == nil
		}
		// Attach uses the same transport lock: either it wins and survives,
		// or the detached end wins and that late attach is refused.
		if !oldest.state.EndIfDetached() {
			continue
		}
		if s.remove(ctx, oldest.id, endEvicted, limit) != nil {
			return Opened{}, false
		}
	}
	var token *[32]byte
	if grant.Kind == "browser" || remoteprotocol.NetworkOrigin(grant.Origin) {
		var value [32]byte
		if _, err := rand.Read(value[:]); err != nil {
			return Opened{}, false
		}
		token = &value
	}
	sessionID := remoteprotocol.NewID()
	payload := openPayload{SessionID: sessionID, ServerTimeMs: now, GrantRevision: grant.Revision, ExpiresAtMs: grant.ExpiresAtMs}
	response, err := s.signedResponse(envelope, sessionID, 1, payload, now)
	if err != nil {
		return Opened{}, false
	}
	s.storeMu.Lock()
	err = s.cfg.Store.StartSession(ctx, grant, sessionID, s.cfg.WindowID, now)
	s.storeMu.Unlock()
	if err != nil {
		return Opened{}, false
	}
	var hash *[32]byte
	if token != nil {
		sum := sha256.Sum256(token[:])
		hash = &sum
		s.live.issueCookie(grant.ClientID, sessionID, sum)
	}
	s.live.bySession[sessionID] = &entry{id: sessionID, clientID: grant.ClientID, busy: new(atomic.Bool),
		token: hash, grantRevision: grant.Revision, state: NewState(s.cfg.Clock)}
	s.signal()
	opened := Opened{Response: response}
	if token != nil {
		opened.Cookie = CookieName + "=" + remoteprotocol.EncodeBase64URL(token[:]) + "; Path=" + s.cfg.CookiePath + "; HttpOnly; SameSite=Strict"
		if remoteprotocol.NetworkOrigin(grant.Origin) {
			opened.Cookie += "; Secure"
		}
	}
	return opened, true
}

type openPayload struct {
	SessionID     string  `json:"sessionId"`
	ServerTimeMs  uint64  `json:"serverTimeMs"`
	GrantRevision uint64  `json:"grantRevision"`
	ExpiresAtMs   *uint64 `json:"expiresAtMs"`
}

type sessionLimitError struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	Limit       int    `json:"limit"`
	SettingsURL string `json:"settingsUrl"`
}

type sessionLimitRefusal struct {
	Error sessionLimitError `json:"error"`
}

// recheckOpen rechecks the stored grant under the live -> store order before
// any disclosure, charges the call and consumes the nonce. A key, kind or
// origin replacement cannot inherit the verified signature. It returns a
// signed rejection for retained but ended authority.
func (s *Sessions) recheckOpen(ctx context.Context, message remoteprotocol.SignedMessage, verified remoteprotocol.Grant,
	nonce [2]string, forget, now uint64) (*Opened, remoteprotocol.Grant, bool) {
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	current, exists, err := s.cfg.Store.Grant(ctx, verified.ClientID)
	if err != nil || !exists || current.PublicKey != verified.PublicKey || current.Kind != verified.Kind ||
		current.Origin != verified.Origin || !validAuthority(current) {
		return nil, remoteprotocol.Grant{}, false
	}
	if s.cfg.Store.ChargeCall(ctx, current.ClientID, now) != nil {
		return nil, remoteprotocol.Grant{}, false
	}
	s.live.nonces[nonce] = forget
	code := ""
	switch {
	case current.Disabled:
		code = "REMOTE_DEVICE_REVOKED"
	case current.ExpiresAtMs != nil && now >= *current.ExpiresAtMs:
		code = "REMOTE_GRANT_EXPIRED"
	}
	if code == "" {
		return nil, current, true
	}
	opened, err := s.rejectedOpen(ctx, message, errorPayload{Error: wireError{Code: code, Message: "Device authority ended; pair again."}}, now)
	if err != nil {
		return nil, remoteprotocol.Grant{}, false
	}
	return &opened, remoteprotocol.Grant{}, true
}

func (s *Sessions) deviceSessions(client string) int {
	count := 0
	for _, session := range s.live.bySession {
		if session.clientID == client {
			count++
		}
	}
	return count
}

// rejectedOpen signs a refusal of a fresh open with no durable session or
// response counter. Call it only after verifying the nonce-bearing control
// under its stored device key.
func (s *Sessions) rejectedOpen(_ context.Context, request remoteprotocol.SignedMessage, payload any, now uint64) (Opened, error) {
	response, err := s.signedResponse(request.Envelope(), "new", 1, payload, now)
	return Opened{Response: response}, err
}

// DeviceActivity is one grant's live-session count and latest activity.
type DeviceActivity struct {
	Sessions int
	Latest   *uint64
}

// ManagementActivity is a disposable per-page snapshot: latest activity is
// machine wall time minus monotonic idle, or nil with no live current
// revision session.
func (s *Sessions) ManagementActivity(grants []remoteprotocol.Grant, now uint64) []DeviceActivity {
	s.mu.Lock()
	defer s.mu.Unlock()
	activity := make([]DeviceActivity, len(grants))
	for index, grant := range grants {
		if !grant.LiveAt(now) || s.live.stopped {
			continue
		}
		for _, session := range s.live.bySession {
			if session.clientID != grant.ClientID || session.grantRevision != grant.Revision || s.expired(session) {
				continue
			}
			activity[index].Sessions++
			idle := uint64(session.state.Idle().Milliseconds())
			at := uint64(0)
			if now > idle {
				at = now - idle
			}
			if activity[index].Latest == nil || at > *activity[index].Latest {
				activity[index].Latest = &at
			}
		}
	}
	return activity
}

// EndDevice ends every session of the device and closes its tunnels.
func (s *Sessions) EndDevice(ctx context.Context, client string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.storeMu.Lock()
	if now, ok := wallNow(); ok {
		_ = s.cfg.Store.CancelPendingHolds(ctx, &client, now)
	}
	s.storeMu.Unlock()
	for id, session := range s.live.bySession {
		if session.clientID != client {
			continue
		}
		reason := endClosed
		s.storeMu.Lock()
		grant, exists, err := s.cfg.Store.Grant(ctx, client)
		s.storeMu.Unlock()
		if now, ok := wallNow(); err == nil && ok {
			if current := authorityEnd(grant, exists, session.grantRevision, now); current != "" {
				reason = current
			}
		}
		_ = s.remove(ctx, id, reason, nil)
	}
	s.signal()
}

// authenticate verifies the message under a stored grant that is live now.
func (s *Sessions) authenticate(ctx context.Context, requestOrigin *string, message remoteprotocol.SignedMessage, now uint64) (remoteprotocol.Grant, bool) {
	grant, ok := s.authenticateKey(ctx, requestOrigin, message, now)
	return grant, ok && grant.LiveAt(now)
}

// authenticateKey proves only the stored key, even after revocation or
// expiry; it grants no operation authority by itself.
func (s *Sessions) authenticateKey(ctx context.Context, requestOrigin *string, message remoteprotocol.SignedMessage, now uint64) (remoteprotocol.Grant, bool) {
	if message.Envelope().WindowID != s.cfg.WindowID {
		return remoteprotocol.Grant{}, false
	}
	return s.verifyDevice(ctx, requestOrigin, message, now)
}

func (s *Sessions) verifyDevice(ctx context.Context, requestOrigin *string, message remoteprotocol.SignedMessage, now uint64) (remoteprotocol.Grant, bool) {
	envelope := message.Envelope()
	skew := uint64(ClockSkew.Milliseconds())
	if envelope.MachineID != s.cfg.MachineID || absDiff(now, envelope.TimestampMs) > skew {
		return remoteprotocol.Grant{}, false
	}
	s.storeMu.Lock()
	grant, exists, err := s.cfg.Store.Grant(ctx, envelope.ClientID)
	s.storeMu.Unlock()
	if err != nil || !exists || !validAuthority(grant) || envelope.Origin != grant.Origin {
		return remoteprotocol.Grant{}, false
	}
	matches := false
	if remoteprotocol.NetworkOrigin(s.cfg.DoorOrigin) {
		matches = grant.Origin == s.cfg.DoorOrigin && requestOrigin != nil && *requestOrigin == grant.Origin
	} else {
		switch grant.Kind {
		case "cli":
			matches = requestOrigin == nil && envelope.Origin == "cli"
		case "browser":
			matches = envelope.Origin == s.cfg.DoorOrigin && requestOrigin != nil && *requestOrigin == envelope.Origin
		case "addon":
			matches = requestOrigin != nil && *requestOrigin == envelope.Origin
		}
	}
	if !matches || !edsig.Verify(grant.PublicKey[:], message.SigningBytes(), message.Signature[:]) {
		return remoteprotocol.Grant{}, false
	}
	return grant, true
}

func absDiff(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return b - a
}

// wallNow is machine wall time in milliseconds.
func wallNow() (uint64, bool) {
	now := time.Now().UnixMilli()
	return uint64(now), now >= 0
}

// Response signs a payload in reply to request under its session's next
// response sequence.
func (s *Sessions) Response(ctx context.Context, request remoteprotocol.SignedMessage, payload any) ([]byte, error) {
	envelope := request.Envelope()
	now, ok := wallNow()
	if !ok {
		return nil, remoteprotocol.StateUnavailable("clock before epoch")
	}
	s.storeMu.Lock()
	sequence, err := s.cfg.Store.ResponseSequence(ctx, envelope.ClientID, envelope.SessionID, s.cfg.WindowID)
	s.storeMu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.signedResponse(envelope, envelope.SessionID, sequence, payload, now)
}

type responseWire struct {
	Version       int    `json:"version"`
	Profile       string `json:"profile"`
	Kind          string `json:"kind"`
	ID            string `json:"id"`
	CorrelationID string `json:"correlationId"`
	MachineID     string `json:"machineId"`
	WindowID      string `json:"windowId"`
	ClientID      string `json:"clientId"`
	SessionID     string `json:"sessionId"`
	Sequence      string `json:"sequence"`
	TimestampMs   uint64 `json:"timestampMs"`
	Origin        string `json:"origin"`
	Operation     string `json:"operation"`
	Payload       string `json:"payload"`
	Signature     string `json:"signature"`
}

func (s *Sessions) signedResponse(input remoteprotocol.Envelope, sessionID string, sequence uint64, payload any, now uint64) ([]byte, error) {
	encoded, err := encodePayload(payload)
	if err != nil {
		return nil, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid response envelope.")
	}
	id := remoteprotocol.NewID()
	correlation := input.ID
	envelope := remoteprotocol.Envelope{Kind: "response", ID: id, CorrelationID: &correlation, MachineID: s.cfg.MachineID,
		WindowID: input.WindowID, ClientID: input.ClientID, SessionID: sessionID, Sequence: strconv.FormatUint(sequence, 10),
		TimestampMs: now, Origin: input.Origin, Operation: input.Operation, Payload: encoded}
	signing, err := envelope.CanonicalBytes()
	if err != nil {
		return nil, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid response envelope.")
	}
	signature := s.cfg.Key.Sign(signing)
	return json.Marshal(responseWire{Version: 1, Profile: "local-v1", Kind: "response", ID: id, CorrelationID: input.ID,
		MachineID: s.cfg.MachineID, WindowID: input.WindowID, ClientID: input.ClientID, SessionID: sessionID,
		Sequence: envelope.Sequence, TimestampMs: now, Origin: input.Origin, Operation: input.Operation,
		Payload: remoteprotocol.EncodeBase64URL(encoded), Signature: remoteprotocol.EncodeBase64URL(signature[:])})
}

// encodePayload is compact JSON; a raw value is compacted, never re-ordered.
func encodePayload(payload any) ([]byte, error) {
	if raw, ok := payload.(jsontext.Value); ok {
		value := raw.Clone()
		return value, value.Compact()
	}
	return json.Marshal(payload)
}

func (s *Sessions) expired(session *entry) bool {
	// Read the transport count before idle: the last close touches while
	// holding that count's lock, so a detached snapshot cannot use
	// pre-close activity.
	limit := s.cfg.Idle
	if !session.state.HasTransport() {
		limit = min(limit, UnattachedIdle)
	}
	return session.state.Ended() || session.state.Idle() >= limit
}

// remove ends and forgets one live session. Call it holding the live fence.
func (s *Sessions) remove(ctx context.Context, id string, reason endReason, limit *int) error {
	session := s.live.bySession[id]
	if session == nil {
		return nil
	}
	// Close authority and tunnels even if the end notice must be retried.
	session.state.End()
	now, ok := wallNow()
	if !ok {
		return remoteprotocol.StateUnavailable("clock before epoch")
	}
	s.storeMu.Lock()
	err := s.cfg.Store.EndSession(ctx, session.clientID, id, string(reason), limit, now)
	s.storeMu.Unlock()
	if err != nil {
		return err
	}
	delete(s.live.bySession, id)
	// A failed authority read deletes the carrier rather than keep an
	// unchecked alias.
	survivor := ""
	if !s.live.stopped && (reason == endIdle || reason == endEvicted) {
		s.storeMu.Lock()
		grant, exists, err := s.cfg.Store.Grant(ctx, session.clientID)
		s.storeMu.Unlock()
		if now, ok := wallNow(); err == nil && exists && ok && grant.LiveAt(now) && grant.Revision == session.grantRevision {
			survivor = s.survivor(session)
		}
	}
	s.live.removeCookie(session, survivor)
	s.signal()
	return nil
}

// survivor is the device's best remaining carrier for a removed session's
// latest cookie: attached first, then least idle, then by ID.
func (s *Sessions) survivor(removed *entry) string {
	var best *entry
	for _, candidate := range s.live.bySession {
		if candidate.clientID != removed.clientID || candidate.grantRevision != removed.grantRevision || s.expired(candidate) {
			continue
		}
		if best == nil || carrierBefore(candidate, best) {
			best = candidate
		}
	}
	if best == nil {
		return ""
	}
	return best.id
}

func carrierBefore(a, b *entry) bool {
	if attachedA, attachedB := a.state.HasTransport(), b.state.HasTransport(); attachedA != attachedB {
		return attachedA
	}
	if idleA, idleB := a.state.Idle(), b.state.Idle(); idleA != idleB {
		return idleA < idleB
	}
	return a.id < b.id
}

// Maintain runs at most once per MaintenanceInterval from the door's
// bounded event loop, even with no request. A Core effect may hold the live
// fence through its bounded call; then this pass is skipped, not waited for.
func (s *Sessions) Maintain(ctx context.Context) error {
	if !s.mu.TryLock() {
		return nil
	}
	defer s.mu.Unlock()
	tick := s.cfg.Clock()
	if last := s.live.lastMaintenance; last != nil && tick.Sub(*last) < MaintenanceInterval {
		return nil
	}
	s.live.lastMaintenance = &tick
	now, ok := wallNow()
	if !ok {
		return remoteprotocol.StateUnavailable("clock before epoch")
	}
	type ended struct {
		id     string
		reason endReason
	}
	var ends []ended
	type read struct {
		grant  remoteprotocol.Grant
		exists bool
	}
	// One grant read per device in a pass; each session keeps its own reason.
	grants := map[string]read{}
	s.storeMu.Lock()
	for id, session := range s.live.bySession {
		value, seen := grants[session.clientID]
		if !seen {
			grant, exists, err := s.cfg.Store.Grant(ctx, session.clientID)
			if err != nil {
				s.storeMu.Unlock()
				return err
			}
			value = read{grant, exists}
			grants[session.clientID] = value
		}
		reason := authorityEnd(value.grant, value.exists, session.grantRevision, now)
		if reason == "" && s.expired(session) {
			reason = endIdle
		}
		if reason != "" {
			ends = append(ends, ended{id, reason})
		}
	}
	s.storeMu.Unlock()
	for _, end := range ends {
		if err := s.remove(ctx, end.id, end.reason, nil); err != nil {
			return err
		}
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	if err := s.cfg.Store.CancelInvalidHolds(ctx, now); err != nil {
		return err
	}
	return s.cfg.Store.PruneSessions(ctx, s.cfg.WindowID, now)
}

// Shutdown ends every session with the stop reason and refuses later opens.
func (s *Sessions) Shutdown(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live.stopped = true
	// End every transport before waiting for storage. A slow durable stop
	// must not leave later sessions live or pay one commit per session.
	for _, session := range s.live.bySession {
		session.state.End()
	}
	clear(s.live.bySession)
	s.storeMu.Lock()
	if now, ok := wallNow(); ok {
		_ = s.cfg.Store.CancelPendingHolds(ctx, nil, now)
		_ = s.cfg.Store.EndWindow(ctx, s.cfg.WindowID, string(endServeStopped), now)
	}
	s.storeMu.Unlock()
	clear(s.live.byToken)
	clear(s.live.latestToken)
	s.signal()
}

// Wait blocks until the live generation moves past generation, the door
// stops, or deadline.
func (s *Sessions) Wait(generation uint64, deadline time.Time) error {
	s.mu.Lock()
	stopped, current, changed := s.live.stopped, s.live.generation, s.changed
	s.mu.Unlock()
	if !stopped && current == generation {
		timer := time.NewTimer(time.Until(deadline))
		select {
		case <-changed:
		case <-timer.C:
		}
		timer.Stop()
		s.mu.Lock()
		stopped = s.live.stopped
		s.mu.Unlock()
	}
	if stopped {
		return remoteprotocol.NewError(string(endServeStopped), "Door stopped.")
	}
	return nil
}

// WhileIdle runs action only when, within deadline, no session has a
// message in flight and no send is held. Lock contention is not activity.
func (s *Sessions) WhileIdle(ctx context.Context, deadline time.Time, action func() (bool, error)) (bool, error) {
	if !lockBy(&s.mu, deadline) {
		return false, nil
	}
	defer s.mu.Unlock()
	if s.live.stopped {
		return false, nil
	}
	for _, session := range s.live.bySession {
		if session.busy.Load() {
			return false, nil
		}
	}
	if !lockBy(&s.storeMu, deadline) {
		return false, nil
	}
	defer s.storeMu.Unlock()
	held, err := s.cfg.Store.HasHeldOperation(ctx)
	if err != nil || held {
		return false, err
	}
	return action()
}

// lockBy acquires mu unless deadline passes first.
func lockBy(mu *sync.Mutex, deadline time.Time) bool {
	for time.Now().Before(deadline) {
		if mu.TryLock() {
			return true
		}
		runtime.Gosched()
	}
	return false
}

// errUncertain is a currentness check that could not finish in time.
var errUncertain = errors.New("the session could not be checked in time")

// Current reports whether binding's session is still the live one with the
// same device and revision, not ended, expired or revoked. It waits for the
// live fence only briefly. An error means it cannot tell: the caller must not
// go on, and must not call the session ended either.
func (s *Sessions) Current(ctx context.Context, binding OwnerBinding) (bool, error) {
	if !lockBy(&s.mu, time.Now().Add(currentWait)) {
		return false, errUncertain
	}
	defer s.mu.Unlock()
	if s.live.stopped {
		return false, nil
	}
	var session *entry
	for _, candidate := range s.live.bySession {
		if candidate.state == binding.Session {
			session = candidate
			break
		}
	}
	if session == nil || session.grantRevision != binding.GrantRevision || session.clientID != binding.DeviceID || s.expired(session) {
		return false, nil
	}
	now, ok := wallNow()
	if !ok {
		return false, errUncertain
	}
	s.storeMu.Lock()
	grant, exists, err := s.cfg.Store.Grant(ctx, session.clientID)
	s.storeMu.Unlock()
	if err != nil {
		return false, err
	}
	return exists && grant.LiveAt(now) && grant.Revision == binding.GrantRevision, nil
}

// Context resolves a raw Cookie header to its live session's device.
func (s *Sessions) Context(ctx context.Context, cookie *string) (Admitted, bool) {
	return s.mountedContext(ctx, cookie, nil, true)
}

// ContextFor resolves the cookie, then a requested session of the same
// device and revision.
func (s *Sessions) ContextFor(ctx context.Context, cookie, requested *string) (Admitted, bool) {
	return s.mountedContext(ctx, cookie, requested, true)
}

// ObservationContext authenticates a diagnostic observation without
// extending the session's idle lifetime.
func (s *Sessions) ObservationContext(ctx context.Context, cookie *string) (Admitted, bool) {
	return s.mountedContext(ctx, cookie, nil, false)
}

func (s *Sessions) mountedContext(ctx context.Context, cookie, requested *string, touch bool) (Admitted, bool) {
	if cookie == nil {
		return Admitted{}, false
	}
	token, ok := cookieToken(*cookie)
	if !ok || s.Maintain(ctx) != nil {
		return Admitted{}, false
	}
	hash := sha256.Sum256(token)
	s.mu.Lock()
	clientID, revision, state, ok := s.cookieSession(hash, requested)
	s.mu.Unlock()
	if !ok {
		return Admitted{}, false
	}
	now, ok := wallNow()
	s.storeMu.Lock()
	grant, exists, err := s.cfg.Store.Grant(ctx, clientID)
	s.storeMu.Unlock()
	if !ok || err != nil || !exists || !grant.LiveAt(now) || grant.Revision != revision {
		s.EndDevice(ctx, clientID)
		return Admitted{}, false
	}
	if touch {
		state.Touch()
	}
	admitted := Admitted{Context: DeviceContext{DeviceID: grant.ClientID, Kind: grant.Kind, Origin: grant.Origin, Name: grant.Name,
		PublicKey: grant.PublicKey, GrantRevision: grant.Revision}, Session: state}
	if remoteprotocol.NetworkOrigin(grant.Origin) {
		d := &admitted.Context
		d.MemberID, d.MemberRole, d.MemberKind, err = s.cfg.Store.Principal(ctx, grant)
		if err != nil {
			return Admitted{}, false
		}
	}
	return admitted, true
}

func (s *Sessions) cookieSession(hash [32]byte, requested *string) (string, uint64, *State, bool) {
	if s.live.stopped {
		return "", 0, nil, false
	}
	cookieID, ok := s.live.byToken[hash]
	cookieSession := s.live.bySession[cookieID]
	if !ok || cookieSession == nil {
		return "", 0, nil, false
	}
	id := cookieID
	if requested != nil {
		id = *requested
	}
	session := s.live.bySession[id]
	if session == nil || session.clientID != cookieSession.clientID || session.grantRevision != cookieSession.grantRevision ||
		s.expired(session) || s.expired(cookieSession) {
		return "", 0, nil, false
	}
	return session.clientID, session.grantRevision, session.state, true
}

// clientNonce admits exactly {"clientNonce":"<32 lowercase hex>"}.
func clientNonce(input jsontext.Value) (string, bool) {
	var members map[string]jsontext.Value
	if json.Unmarshal(input, &members) != nil || len(members) != 1 {
		return "", false
	}
	var nonce string
	raw, ok := members["clientNonce"]
	if !ok || json.Unmarshal(raw, &nonce) != nil || len(nonce) != 32 {
		return "", false
	}
	for index := range len(nonce) {
		if char := nonce[index]; (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return "", false
		}
	}
	return nonce, true
}

// cookieToken is the single tmt_door value in a Cookie header; duplicates
// resolve to none.
func cookieToken(header string) ([]byte, bool) {
	var values []string
	for pair := range strings.SplitSeq(header, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && name == CookieName {
			values = append(values, value)
		}
	}
	if len(values) != 1 {
		return nil, false
	}
	token, err := remoteprotocol.DecodeBinary(values[0], 32)
	return token, err == nil
}

func validAuthority(grant remoteprotocol.Grant) bool {
	_, err := grant.Authority()
	return err == nil
}

func permitsScope(grant remoteprotocol.Grant, scope string) bool {
	_, found := slices.BinarySearch(grant.Scopes, scope)
	return found
}

func (s *Sessions) BrowserRole(ctx context.Context, device DeviceContext) string {
	if device.MemberID != "" {
		return device.MemberRole
	}
	if device.Kind != "browser" {
		return ""
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	return s.cfg.Store.BrowserRole(ctx, device.DeviceID)
}
