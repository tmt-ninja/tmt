// Package session owns door sessions: signed session.open, per-session
// sequence admission, signed responses and refusals, the door cookie and the
// device context mounted pages receive. Sessions live in serve's memory; they
// end on stop, authority loss, optional-limit eviction or idle expiry.
package session

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Clock is the monotonic time source shared by idle checks and activity
// touches. Tests advance it deterministically; wall-clock admission is separate.
type Clock func() time.Time

// State is what a session's tunnels share with it: ending the session closes
// them, and their traffic counts as use.
type State struct {
	clock      Clock
	ended      atomic.Bool
	mu         sync.Mutex
	used       time.Time
	transports int
}

// NewState starts a session's activity at clock's current time.
func NewState(clock Clock) *State {
	return &State{clock: clock, used: clock()}
}

// HasTransport reports whether any mounted transport is attached.
func (s *State) HasTransport() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.transports > 0
}

// Attach counts one mounted transport and returns its release. It refuses an
// ended session. The last release restarts the reattach grace.
func (s *State) Attach() (release func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Ended() {
		return nil, false
	}
	s.transports++
	s.used = s.clock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.transports--
			if s.transports == 0 {
				s.used = s.clock()
			}
		})
	}, true
}

// EndIfDetached ends the session only when no transport is attached,
// linearized with Attach, so capacity eviction never ends an attached session.
func (s *State) EndIfDetached() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transports != 0 {
		return false
	}
	s.ended.Store(true)
	return true
}

func (s *State) End()        { s.ended.Store(true) }
func (s *State) Ended() bool { return s.ended.Load() }

// Touch records activity now.
func (s *State) Touch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used = s.clock()
}

// Idle is the time since the last activity, never negative.
func (s *State) Idle() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return max(s.clock().Sub(s.used), 0)
}

// DeviceContext is the authenticated owner-device context, as defined by the
// extension channel API.
type DeviceContext struct {
	MemberID, MemberRole, MemberKind string
	DeviceID                         string
	Kind                             string
	Origin                           string
	Name                             string
	PublicKey                        [32]byte
	GrantRevision                    uint64
	// Confirmed is a network device whose key the owner compared on this machine.
	Confirmed bool
	// Manages is a confirmed device that the owner lets manage the pages of a hub.
	Manages bool
}

// RemoteOwner is the owner's browser on another machine, whose key the owner
// confirmed here. Colab decides the same from the header that it gets.
func (c DeviceContext) RemoteOwner() bool {
	return remoteprotocol.NetworkOrigin(c.Origin) && c.MemberID != "" && c.MemberRole == "owner" && c.MemberKind == "person" && c.Kind == "browser" && c.Confirmed
}

// OtherPerson is the browser of a person whom the owner invited to the network.
func (c DeviceContext) OtherPerson() bool {
	return remoteprotocol.NetworkOrigin(c.Origin) && c.MemberID != "" && c.MemberRole == "user" && c.MemberKind == "person" && c.Kind == "browser"
}

// HeaderValue is compact JSON with every non-ASCII or control character
// escaped, so the value is header-safe without a second encoding.
func (c DeviceContext) HeaderValue() string {
	text, _ := json.Marshal(struct {
		DeviceID      string `json:"deviceId"`
		Kind          string `json:"kind"`
		Origin        string `json:"origin"`
		Name          string `json:"name"`
		PublicKey     string `json:"publicKey"`
		Owner         bool   `json:"owner"`
		GrantRevision uint64 `json:"grantRevision"`
		MemberID      string `json:"memberId,omitzero"`
		MemberRole    string `json:"memberRole,omitzero"`
		MemberKind    string `json:"memberKind,omitzero"`
		Confirmed     bool   `json:"confirmed,omitzero"`
		Manages       bool   `json:"manages,omitzero"`
	}{c.DeviceID, c.Kind, c.Origin, c.Name, remoteprotocol.EncodeBase64URL(c.PublicKey[:]), c.MemberID == "" || c.MemberRole == "owner", c.GrantRevision, c.MemberID, c.MemberRole, c.MemberKind, c.Confirmed, c.Manages})
	var out strings.Builder
	for _, char := range string(text) {
		if char < 0x80 && char >= 0x20 && char != 0x7f {
			out.WriteRune(char)
			continue
		}
		for _, unit := range utf16.Encode([]rune{char}) {
			fmt.Fprintf(&out, `\u%04x`, unit)
		}
	}
	return out.String()
}

// Admitted is an owner request admitted through a live door session.
type Admitted struct {
	Context DeviceContext
	Session *State
}

// OwnerBinding is the owner session an upgrade was admitted under, kept for
// the tunnel's life so the session can be checked again. It proves nothing
// by itself.
type OwnerBinding struct {
	Session       *State
	DeviceID      string
	GrantRevision uint64
}
