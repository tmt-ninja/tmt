// Package pairing owns the Remote door's single active enrollment offer.
package pairing

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/lockwait"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const (
	manualLifetime    = 10 * time.Minute
	automaticLifetime = time.Minute
	submitWait        = 20 * time.Second
	maxFailures       = 3
)

var ErrManualOpen = errors.New("No link was made, because tmt remote pair is waiting in a terminal. Finish it there, or press Ctrl-C in it.")
var errClock = errors.New("System clock is before 1970.")
var errReceipt = errors.New("Could not encode the receipt.")

// Store is the durable authority. CommitGrant atomically checks expiry and
// key uniqueness and appends the pairing audit with the exact receipt digest.
// Its error must leave no admitted grant and contain an owner-safe message.
type Store interface {
	CommitGrant(context.Context, remoteprotocol.Grant, string, [sha256.Size]byte) (memberID string, err error)
	HasLiveBrowserGrant(context.Context, [32]byte, string, uint64) (bool, error)
}

type Service struct {
	machineID, windowID, origin string
	machineKey                  [32]byte
	store                       Store
	now                         func() time.Time
	wait                        time.Duration
	notice                      io.Writer

	mu      sync.Mutex
	offer   *offer
	changed chan struct{}
}

func New(machineID, windowID string, machineKey [32]byte, origin string, store Store) *Service {
	return &Service{machineID: machineID, windowID: windowID, origin: origin, machineKey: machineKey,
		store: store, now: time.Now, wait: submitWait, changed: make(chan struct{})}
}

// WithAutoPairNotice sets the owner diagnostic stream before serving requests.
func (s *Service) WithAutoPairNotice(w io.Writer) *Service {
	s.notice = w
	return s
}

// OwnerOffer contains the private one-use code. It must never go to the public
// descriptor or diagnostic logs.
type OwnerOffer struct {
	ID          string
	Challenge   [16]byte
	Code        [16]byte
	ExpiresAtMs uint64
	Events      <-chan Event
}

type Event struct {
	Kind       string
	Origin     string
	Name       string
	Words      [4]string
	End        string
	IssuedAtMs uint64
	ClientID   string
	MemberID   string
	Message    string
}

type offer struct {
	active    remoteprotocol.ActiveOffer
	code      [16]byte
	deadline  time.Time
	automatic *string
	failures  int
	candidate *remoteprotocol.Candidate
	receipt   *Result
	events    chan Event
}

type Descriptor struct {
	Profile         string  `json:"profile"`
	Binding         string  `json:"binding"`
	MachineID       string  `json:"machineId"`
	WindowID        string  `json:"windowId"`
	OfferID         string  `json:"offerId"`
	Address         string  `json:"address"`
	ServerChallenge string  `json:"serverChallenge"`
	Automatic       bool    `json:"automatic,omitzero"`
	Target          *string `json:"target,omitempty"`
}

type Outcome string

const (
	Refused   Outcome = "refused"
	Pending   Outcome = "pending"
	Receipt   Outcome = "receipt"
	Cancelled Outcome = "cancelled"
)

type Result struct {
	Outcome Outcome
	Receipt []byte
	Proof   [sha256.Size]byte
}

func (service *Service) Descriptor(address string) *Descriptor {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.expire()
	current := service.offer
	if current == nil || current.receipt != nil {
		return nil
	}
	var target *string
	if current.automatic != nil {
		value := *current.automatic
		target = &value
	}
	d := service.OfferedDescriptor(OwnerOffer{ID: current.active.OfferID, Challenge: current.active.Challenge}, address)
	d.Automatic, d.Target = target != nil, target
	return &d
}

// Open is for the owner control socket. A nonnil automatic target is reserved
// for the owner-only native browser opener.
func (service *Service) Open(automatic *string) (OwnerOffer, error) {
	now := service.now()
	if now.UnixMilli() < 0 {
		return OwnerOffer{}, errClock
	}
	lifetime := manualLifetime
	if automatic != nil {
		lifetime = automaticLifetime
		target := *automatic
		automatic = &target
	}
	var code, challenge [16]byte
	_, _ = rand.Read(code[:])
	defer clear(code[:])
	_, _ = rand.Read(challenge[:])
	id := newID()

	service.mu.Lock()
	defer service.mu.Unlock()
	service.expire()
	if current := service.offer; automatic != nil && current != nil && current.automatic == nil && current.receipt == nil {
		return OwnerOffer{}, ErrManualOpen
	}
	service.end(Event{End: "replaced"})
	events := make(chan Event, 2)
	active := remoteprotocol.ActiveOffer{MachineID: service.machineID, WindowID: service.windowID, OfferID: id,
		Challenge: challenge, DoorOrigin: service.origin}
	service.offer = &offer{active: active, code: code, deadline: service.now().Add(lifetime), automatic: automatic, events: events}
	service.signal()
	return OwnerOffer{id, challenge, code, uint64(now.UnixMilli()) + uint64(lifetime.Milliseconds()), events}, nil
}

func newID() string { return remoteprotocol.NewID() }

// Submit uses one admitted offer and waits only within the original offer
// lifetime and the bounded request budget. The owner may arrive after Pending.
func (service *Service) Submit(ctx context.Context, body []byte, origin *string, cancel bool) Result {
	// Write after releasing the offer lock. Only the public grant summary may
	// reach the owner stream, never the offer or launch URL.
	var notice string
	defer func() {
		if notice != "" {
			_, _ = io.WriteString(service.notice, notice)
		}
	}()
	service.mu.Lock()
	defer service.mu.Unlock()
	service.expire()
	current := service.offer
	if current == nil || ctx.Err() != nil {
		return Result{Outcome: Refused}
	}
	candidate, err := remoteprotocol.ParseCandidate(body, current.active, origin)
	if err != nil {
		return Result{Outcome: Refused}
	}
	if cancel {
		return service.cancelAutomatic(ctx, current, candidate)
	}
	if current.receipt != nil {
		if current.candidate.Equal(candidate) && candidate.ProvesPossession() {
			return copyResult(*current.receipt)
		}
		return Result{Outcome: Refused}
	}
	if current.candidate != nil && !current.candidate.Equal(candidate) {
		return Result{Outcome: Refused}
	}
	if !candidate.ProvesCode(current.code) {
		service.wrongCode(current)
		return Result{Outcome: Refused}
	}
	if !candidate.ProvesPossession() {
		return Result{Outcome: Refused}
	}
	enrolled := candidate.Enrollment()
	if current.automatic != nil {
		if enrolled.Kind != "browser" {
			return Result{Outcome: Refused}
		}
		event, result, err := service.issue(ctx, current, candidate, remoteprotocol.OwnerPolicy{})
		service.end(Event{End: "cancelled"})
		if err != nil {
			return Result{Outcome: Refused}
		}
		if service.notice != nil {
			notice = fmt.Sprintf("Remote auto-paired device %s; issuedAtMs %d; origin %s\n", event.ClientID, event.IssuedAtMs, enrolled.Origin)
		}
		return result
	}
	if current.candidate == nil {
		words, err := remoteprotocol.FingerprintWords(enrolled.PublicKey)
		if err != nil {
			return Result{Outcome: Refused}
		}
		current.candidate = &candidate
		current.events <- Event{Kind: enrolled.Kind, Origin: enrolled.Origin, Name: enrolled.Name, Words: words}
	}
	return service.waitReceipt(ctx, current)
}

func (service *Service) cancelAutomatic(ctx context.Context, current *offer, candidate remoteprotocol.Candidate) Result {
	enrolled := candidate.Enrollment()
	if current.automatic == nil || enrolled.Kind != "browser" {
		return Result{Outcome: Refused}
	}
	if !candidate.ProvesCode(current.code) {
		service.wrongCode(current)
		return Result{Outcome: Refused}
	}
	if !candidate.ProvesCancellation() {
		return Result{Outcome: Refused}
	}
	now := service.now().UnixMilli()
	if now < 0 {
		return Result{Outcome: Refused}
	}
	allowed, err := service.store.HasLiveBrowserGrant(ctx, enrolled.PublicKey, enrolled.Origin, uint64(now))
	if err != nil || !allowed {
		return Result{Outcome: Refused}
	}
	service.end(Event{End: "cancelled"})
	return Result{Outcome: Cancelled}
}

func (service *Service) waitReceipt(ctx context.Context, current *offer) Result {
	deadline := service.now().Add(service.wait)
	if current.deadline.Before(deadline) {
		deadline = current.deadline
	}
	for {
		service.expire()
		if service.offer != current || ctx.Err() != nil {
			return Result{Outcome: Refused}
		}
		if current.receipt != nil {
			return copyResult(*current.receipt)
		}
		remaining := deadline.Sub(service.now())
		if remaining <= 0 {
			return Result{Outcome: Pending}
		}
		changed := service.changed
		timer := time.NewTimer(remaining)
		service.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
		service.mu.Lock()
	}
}

func copyResult(result Result) Result {
	result.Receipt = bytes.Clone(result.Receipt)
	return result
}

func (service *Service) wrongCode(current *offer) {
	current.failures++
	if current.failures >= maxFailures {
		service.end(Event{End: "too-many-failures"})
	}
}

// Confirm is an owner action. It issues once, after exact candidate admission,
// and caches the exact receipt for a bounded manual retry.
func (service *Service) Confirm(ctx context.Context, id string, policy remoteprotocol.OwnerPolicy) {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.expire()
	current := service.offer
	if current == nil || current.automatic != nil || current.active.OfferID != id || current.candidate == nil || current.receipt != nil {
		return
	}
	event, receipt, err := service.issue(ctx, current, *current.candidate, policy)
	if err != nil {
		service.end(Event{End: "failed", Message: err.Error()})
		return
	}
	clear(current.code[:])
	current.receipt = &receipt
	current.events <- event
	close(current.events)
	service.signal()
}

func (service *Service) issue(ctx context.Context, current *offer, candidate remoteprotocol.Candidate, policy remoteprotocol.OwnerPolicy) (Event, Result, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, Result{}, err
	}
	now := service.now().UnixMilli()
	if now < 0 {
		return Event{}, Result{}, errClock
	}
	grant, err := policy.GrantFor(candidate.Enrollment(), newID(), uint64(now))
	if err != nil {
		return Event{}, Result{}, err
	}
	receipt, err := remoteprotocol.ReceiptBytes(grant, service.machineID, service.machineKey)
	if err != nil {
		return Event{}, Result{}, errReceipt
	}
	proof, err := candidate.ReceiptProof(current.code, receipt)
	if err != nil {
		return Event{}, Result{}, errReceipt
	}
	member, err := service.store.CommitGrant(ctx, grant, current.active.OfferID, sha256.Sum256(receipt))
	if err != nil {
		return Event{}, Result{}, err
	}
	return Event{End: "paired", IssuedAtMs: grant.IssuedAtMs, ClientID: grant.ClientID, MemberID: member}, Result{Receipt, receipt, proof}, nil
}

func (service *Service) Refuse(id string) { service.close(id, "refused") }

func (service *Service) Cancel(id string) { service.close(id, "cancelled") }

func (service *Service) close(id, reason string) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.offer != nil && service.offer.active.OfferID == id {
		service.end(Event{End: reason})
	}
}

func (service *Service) expire() {
	if current := service.offer; current != nil && !service.now().Before(current.deadline) {
		service.end(Event{End: "expired"})
	}
}

func (service *Service) end(event Event) {
	if current := service.offer; current != nil {
		clear(current.code[:])
		if current.receipt == nil {
			current.events <- event
			close(current.events)
		}
		service.offer = nil
		service.signal()
	}
}

func (service *Service) signal() {
	close(service.changed)
	service.changed = make(chan struct{})
}

func (s *Service) MachineID() string { return s.machineID }
func (s *Service) WindowID() string  { return s.windowID }

// OfferedDescriptor binds a manual link to its own challenge even when a
// second control client has already replaced that offer.
func (s *Service) OfferedDescriptor(o OwnerOffer, address string) Descriptor {
	return Descriptor{Profile: "local-v1", Binding: "loopback-http", MachineID: s.machineID, WindowID: s.windowID, OfferID: o.ID, Address: address, ServerChallenge: hex.EncodeToString(o.Challenge[:])}
}
func (s *Service) CancelAutomatic(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o := s.offer; o != nil && o.active.OfferID == id && o.automatic != nil {
		s.end(Event{End: "cancelled"})
	}
}
func (s *Service) Shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.end(Event{End: "cancelled"})
}
func (s *Service) Expire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
}

// WhileIdle holds the offer fence across the live session and store checks.
// A confirmed receipt remains retrievable but is no longer an open offer.
func (s *Service) WhileIdle(deadline time.Time, run func() (bool, error)) (bool, error) {
	if !lockwait.Until(&s.mu, deadline) {
		return false, nil
	}
	defer s.mu.Unlock()
	s.expire()
	if s.offer != nil && s.offer.receipt == nil {
		return false, nil
	}
	return run()
}
