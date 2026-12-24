package objecthub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type machineKey struct{ ed25519.PrivateKey }

func (k machineKey) Public() [32]byte { return [32]byte(k.PrivateKey.Public().(ed25519.PublicKey)) }
func (k machineKey) Sign(message []byte) [64]byte {
	return [64]byte(ed25519.Sign(k.PrivateKey, message))
}

// browserSession opens one real browser session on the fixture's own store.
func (f *fixture) browserSession() (*session.Sessions, session.OwnerBinding) {
	t := f.t
	t.Helper()
	const origin = "http://" + host
	machine, err := f.store.Machine(t.Context())
	check(t, err)
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{47}, ed25519.SeedSize))
	now := uint64(time.Now().UnixMilli())
	grant := remoteprotocol.Grant{ClientID: remoteprotocol.NewID(), PublicKey: [32]byte(key.Public().(ed25519.PublicKey)),
		Kind: "browser", Origin: origin, Name: "Test device", Agents: "all", Scopes: []string{"status.read"}, Mode: "direct",
		IssuedAtMs: now, Revision: 1}
	_, err = f.store.CommitGrant(t.Context(), grant, remoteprotocol.NewID(), [32]byte{})
	check(t, err)
	window := remoteprotocol.NewID()
	sessions := session.New(session.Config{MachineID: machine.ID, WindowID: window, DoorOrigin: origin, CookiePath: "/base/x/",
		Key: machineKey{ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))}, Store: f.store, Idle: session.Idle})
	payload := []byte(`{"clientNonce":"` + strings.ReplaceAll(remoteprotocol.NewID(), "-", "") + `"}`)
	e := remoteprotocol.Envelope{Kind: "control", ID: remoteprotocol.NewID(), MachineID: machine.ID, WindowID: window,
		ClientID: grant.ClientID, SessionID: "new", Sequence: "0", TimestampMs: now, Origin: origin, Operation: "session.open", Payload: payload}
	signing, err := e.CanonicalBytes()
	check(t, err)
	body, err := json.Marshal(map[string]any{"version": 1, "profile": "local-v1", "kind": e.Kind, "id": e.ID, "correlationId": nil,
		"machineId": e.MachineID, "windowId": e.WindowID, "clientId": e.ClientID, "sessionId": e.SessionID, "sequence": e.Sequence,
		"timestampMs": now, "origin": origin, "operation": e.Operation, "payload": remoteprotocol.EncodeBase64URL(payload),
		"signature": remoteprotocol.EncodeBase64URL(ed25519.Sign(key, signing))})
	check(t, err)
	page := origin
	opened, ok := sessions.Open(t.Context(), &page, body)
	want(t, ok, true)
	cookie, _, _ := strings.Cut(opened.Cookie, ";")
	admitted, ok := sessions.Context(t.Context(), &cookie)
	want(t, ok, true)
	return sessions, session.OwnerBinding{Session: admitted.Session, DeviceID: grant.ClientID, GrantRevision: 1}
}

// #8415: another request held the session lock for longer than one check waits.
func TestAReadOutlastsAHeldSessionLock(t *testing.T) {
	p := running(t)
	sessions, binding := p.browserSession()
	device, err := wire.ParseUuid4(binding.DeviceID)
	check(t, err)
	var unsettled atomic.Int32
	checked := make(chan struct{}, 1)
	p.tab(&OwnerBinding{DeviceID: device, GrantRevision: 1, Current: func() (bool, error) {
		ok, err := sessions.Current(context.Background(), binding)
		if err != nil && unsettled.Add(1) == 1 {
			checked <- struct{}{}
		}
		return ok, err
	}})
	m, data := p.minted()
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := sessions.WhileIdle(context.Background(), time.Now().Add(time.Second), func() (bool, error) {
			close(held)
			<-release
			return true, nil
		})
		done <- err
	}()
	<-held
	go func() {
		// The lock is let go only after one whole check gave up on it.
		<-checked
		close(release)
	}()
	r, err := p.fetch(m, http.Header{"Tmt-Object-Proof": {m.Proof.String()}}, 1, false)
	check(t, err)
	check(t, <-done)
	want(t, unsettled.Load() > 0, true)
	want(t, r.Code, 200)
	want(t, bytes.Equal(r.Body.Bytes(), data), true)
}

// #7859: a reload opens a new session, and the write that records it can hold
// the session lock for longer than one check waits.
func TestAGrantOutlastsAHeldSessionLock(t *testing.T) {
	p := running(t)
	sessions, binding := p.browserSession()
	device, err := wire.ParseUuid4(binding.DeviceID)
	check(t, err)
	unsettled := make(chan struct{}, 1)
	p.tab(&OwnerBinding{DeviceID: device, GrantRevision: 1, Current: func() (bool, error) {
		ok, err := sessions.Current(context.Background(), binding)
		if err != nil {
			select {
			case unsettled <- struct{}{}:
			default:
			}
		}
		return ok, err
	}})
	b := begin(5, []byte("picture"))
	p.upload(b, []byte("picture"))
	held, done := make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := sessions.WhileIdle(context.Background(), time.Now().Add(time.Second), func() (bool, error) {
			close(held)
			// The lock is let go only after one whole check gave up on it.
			<-unsettled
			return true, nil
		})
		done <- err
	}()
	<-held
	p.ok(grantOf(b))
	check(t, <-done)
}

func grantOf(b wire.BeginInput) wire.MintReadInput {
	return wire.MintReadInput{Object: wire.Retained{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes, Policy: b.Policy}}
}

// Every check of a grant waits for an answer. Only a yes lets it go on.
func TestAnUnsettledGrantWaitsAndARefusalEndsIt(t *testing.T) {
	s := scriptedTab(t)
	data := []byte("picture")
	b := begin(5, data)
	s.script(func(int32) error { return nil })
	s.upload(b, data)
	s.script(func(int32) error { return nil })
	s.ok(grantOf(b))
	checks := s.checks.Load()
	want(t, checks > 1, true)
	for step := int32(1); step <= checks; step++ {
		s.script(func(n int32) error {
			if n == step || n == step+1 {
				return errBusy
			}
			return nil
		})
		s.ok(grantOf(b))
		want(t, s.checks.Load(), checks+2)

		s.script(func(n int32) error {
			if n == step {
				return errBusy
			}
			if n > step {
				return errRefused
			}
			return nil
		})
		s.mu.Lock()
		grants := len(s.permits)
		s.mu.Unlock()
		r := s.request(grantOf(b), nil)
		want(t, r.Failure != nil && r.Success == nil, true)
		want(t, s.checks.Load(), step+1)
		s.mu.Lock()
		want(t, len(s.permits), grants)
		s.mu.Unlock()
	}

	// Nothing else waits: any other request is refused as before.
	s.script(func(int32) error { return errBusy })
	s.fails(begin(6, data), wire.CodeUnavailable)
	want(t, s.checks.Load(), int32(1))
}

// Waiting ends well before the extension gives up on the request, which would
// end the channel for everybody.
func TestAGrantThatNeverSettlesIsUnavailable(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	f.bounds.settle = 300 * time.Millisecond
	s := &scripted{peer: f.pair("alpha")}
	s.script(func(int32) error { return errBusy })
	s.scriptTab()
	b := begin(5, []byte("picture"))
	began := time.Now()
	s.fails(grantOf(b), wire.CodeUnavailable)
	want(t, time.Since(began) < f.bounds.request/2, true)
	want(t, s.checks.Load() > 1, true)
	// The channel still answers.
	s.script(func(int32) error { return nil })
	s.upload(b, []byte("picture"))
	s.ok(grantOf(b))
}

// Eight grants share two workers. Each one's time runs from its arrival, so
// those that waited in the queue ask once and give their place up.
func TestWaitingGrantsDoNotAddUpInTheQueue(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	f.bounds.settle = 500 * time.Millisecond
	s := &scripted{peer: f.pair("alpha")}
	s.script(func(int32) error { return errBusy })
	s.scriptTab()
	b := begin(5, []byte("picture"))
	const grants = 8
	for range grants {
		s.send(grantOf(b))
	}
	for range grants {
		want(t, s.next().(*wire.ResultFrame).Failure, failure(wire.CodeUnavailable))
	}
	// Checks, not a clock: two workers ask every 50 ms for 500 ms, and the other
	// six ask once. Were the times added up, all eight would ask for 500 ms.
	// The room above 28 is for grants that arrive late on a busy host.
	if n := s.checks.Load(); n > 48 {
		t.Fatalf("%d checks: the waits added up", n)
	}
}

// scripted is a tab whose session answers each check by its number since the
// last reset: nil is yes, errRefused is no, and any other error cannot tell.
type scripted struct {
	*peer
	checks atomic.Int32
	answer atomic.Pointer[func(int32) error]
}

var errRefused, errBusy = errors.New("refused"), errors.New("busy")

func scriptedTab(t *testing.T) *scripted {
	s := &scripted{peer: running(t)}
	s.script(func(int32) error { return nil })
	s.scriptTab()
	return s
}

func (s *scripted) scriptTab() {
	s.tab(&OwnerBinding{DeviceID: uuid(), GrantRevision: 1, Current: func() (bool, error) {
		switch err := (*s.answer.Load())(s.checks.Add(1)); err {
		case nil:
			return true, nil
		case errRefused:
			return false, nil
		default:
			return false, err
		}
	}})
}

func (s *scripted) script(f func(int32) error) {
	s.answer.Store(&f)
	s.checks.Store(0)
}

// get reads m under ctx. The extension answers its nth confirmation with
// confirm(n), and 0 closes the connection without an answer.
func (s *scripted) get(ctx context.Context, m wire.MintedRead, proof string, confirm func(int) int) (*httptest.ResponseRecorder, error) {
	s.t.Helper()
	req := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
	req.Header.Set("Tmt-Object-Proof", proof)
	rec, done := httptest.NewRecorder(), make(chan error, 1)
	go func() { done <- s.ServeRead(response{rec}, req, "alpha", m.ID.String()) }()
	limit := time.After(4 * time.Second)
	for n := 1; ; n++ {
		select {
		case conn := <-s.incoming:
			_, err := http.ReadRequest(bufio.NewReader(conn))
			check(s.t, err)
			if status := confirm(n); status != 0 {
				_, err = fmt.Fprintf(conn, "HTTP/1.1 %d Status\r\n\r\n", status)
				check(s.t, err)
			}
			conn.Close()
		case err := <-done:
			return rec, err
		case <-limit:
			s.t.Fatal("the read did not end")
		}
	}
}

func yes(int) int { return 204 }

func unsent(t *testing.T, r *httptest.ResponseRecorder, status int) {
	t.Helper()
	want(t, r.Code, status)
	want(t, r.Body.Len(), 0)
	header := http.Header{}
	if status == 503 {
		header.Set("Cache-Control", "no-store")
	}
	want(t, r.Header(), header)
}

// The checks before the first byte: before and after the extension confirms,
// and once more under the store's lease.
func TestAnUnsettledReadWaitsAndARefusalEndsIt(t *testing.T) {
	s := scriptedTab(t)
	m, data := s.minted()
	for step := int32(1); step <= 3; step++ {
		s.script(func(n int32) error {
			if n == step {
				return errBusy
			}
			if n == step+1 {
				// Nothing is held while the answer is awaited, so a restart may go on.
				idle, err := s.local.TransfersIdle(t.Context())
				if err != nil || !idle {
					t.Errorf("step %d waits inside the store: %v %v", step, idle, err)
				}
			}
			return nil
		})
		r, err := s.get(t.Context(), m, m.Proof.String(), yes)
		check(t, err)
		want(t, r.Code, 200)
		want(t, bytes.Equal(r.Body.Bytes(), data), true)

		s.script(func(n int32) error {
			if n == step {
				return errBusy
			}
			if n > step {
				return errRefused
			}
			return nil
		})
		r, err = s.get(t.Context(), m, m.Proof.String(), yes)
		check(t, err)
		unsent(t, r, 404)

		// One refusal is final, whatever a later check would say.
		s.script(func(n int32) error {
			if n == step {
				return errRefused
			}
			return nil
		})
		r, err = s.get(t.Context(), m, m.Proof.String(), yes)
		check(t, err)
		unsent(t, r, 404)
		want(t, s.checks.Load(), step)
	}
	// Once the head is sent, a check that is not yes ends the response.
	for _, answer := range []error{errBusy, errRefused} {
		s.script(func(n int32) error {
			if n >= 4 {
				return answer
			}
			return nil
		})
		r, err := s.get(t.Context(), m, m.Proof.String(), yes)
		want(t, errors.Is(err, ErrUnavailable), true)
		want(t, r.Body.Len(), 0)
		want(t, s.checks.Load(), int32(4))
	}
}

func TestAReadThatNeverSettlesIsUnavailable(t *testing.T) {
	s := scriptedTab(t)
	m, _ := s.minted()
	busy := func(int32) error { return errBusy }
	free := func(int32) error { return nil }
	// The read's time ends at the session check numbered end, after whole
	// attempts that could not settle. It ends there and not on a clock, which on
	// a slow host runs out between two steps of an exchange with the extension.
	for name, tc := range map[string]struct {
		check   func(int32) error
		confirm func(int) int
		end     int32
	}{
		"session":   {busy, yes, 2},
		"extension": {free, func(int) int { return 503 }, 2},
		"silence":   {free, func(int) int { return 0 }, 2},
		"lease": {func(n int32) error {
			if n%3 == 0 {
				return errBusy
			}
			return nil
		}, yes, 6},
	} {
		t.Log(name)
		ctx, cancel := context.WithCancel(t.Context())
		s.script(func(n int32) error {
			if n == tc.end {
				cancel()
			}
			return tc.check(n)
		})
		r, err := s.get(ctx, m, m.Proof.String(), tc.confirm)
		cancel()
		check(t, err)
		want(t, s.checks.Load(), tc.end)
		unsent(t, r, 503)
	}

	// Only a read whose proof matched may learn that its check is unsettled.
	s.script(busy)
	r, err := s.get(t.Context(), m, m.ID.String(), yes)
	check(t, err)
	unsent(t, r, 404)
	r, err = s.get(t.Context(), wire.MintedRead{ID: uuid(), Proof: m.Proof}, m.Proof.String(), yes)
	check(t, err)
	unsent(t, r, 404)
	want(t, s.checks.Load(), int32(0))

	// A client that leaves ends the wait at once.
	ctx, cancel := context.WithCancel(t.Context())
	s.script(func(n int32) error {
		if n == 2 {
			cancel()
		}
		return errBusy
	})
	_, err = s.get(ctx, m, m.Proof.String(), yes)
	check(t, err)
	want(t, s.checks.Load(), int32(2))

	// Waiting does not extend the grant.
	s.mu.Lock()
	s.permits[m.ID].expires = time.Now().Add(200 * time.Millisecond)
	s.mu.Unlock()
	s.script(busy)
	r, err = s.get(t.Context(), m, m.Proof.String(), yes)
	check(t, err)
	want(t, r.Body.Len(), 0)
	want(t, r.Code == 503 || r.Code == 404, true)
	s.script(func(int32) error { return nil })
	r, err = s.get(t.Context(), m, m.Proof.String(), yes)
	check(t, err)
	want(t, r.Code != 200, true)
}

func TestAnExtensionThatCannotTellIsAskedAgain(t *testing.T) {
	s := scriptedTab(t)
	m, data := s.minted()
	for _, first := range []int{503, 0} {
		for last, status := range map[int]int{204: 200, 404: 404} {
			r, err := s.get(t.Context(), m, m.Proof.String(), func(n int) int {
				if n == 1 {
					return first
				}
				return last
			})
			check(t, err)
			if status == 200 {
				want(t, r.Code, 200)
				want(t, bytes.Equal(r.Body.Bytes(), data), true)
			} else {
				unsent(t, r, 404)
			}
		}
	}
}

// Storing the grant is the last check of a mint.
func TestAMintIsNotStoredWhenItsLastCheckCannotTell(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	f.bounds.settle = 100 * time.Millisecond
	s := &scripted{peer: f.pair("alpha")}
	s.script(func(int32) error { return nil })
	s.scriptTab()
	s.minted()
	data := []byte("picture")
	b := begin(5, data)
	mint := wire.MintReadInput{Object: wire.Retained{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes, Policy: b.Policy}}
	stored := func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.permits) }
	s.script(func(int32) error { return nil })
	s.ok(mint)
	last, before := s.checks.Load(), stored()
	for _, answer := range []error{errBusy, errRefused} {
		s.script(func(n int32) error {
			if n >= last {
				return answer
			}
			return nil
		})
		s.fails(mint, wire.CodeUnavailable)
		// A session that never answers is asked again; a refusal is final.
		want(t, s.checks.Load() > last, answer == errBusy)
		want(t, stored(), before)
	}
}

// slowReader stops a response after its first bytes until it is let go.
type slowReader struct {
	*httptest.ResponseRecorder
	first, release chan struct{}
}

func (slowReader) SetWriteDeadline(time.Time) error { return nil }
func (s slowReader) Write(b []byte) (int, error) {
	begins := s.Body.Len() == 0
	n, err := s.ResponseRecorder.Write(b)
	if begins {
		close(s.first)
		<-s.release
	}
	return n, err
}

// A device that is removed while it reads a file gets no further byte of it.
func TestRemovingADeviceEndsItsOpenRead(t *testing.T) {
	for _, removed := range []bool{false, true} {
		p := running(t)
		sessions, binding := p.browserSession()
		device, err := wire.ParseUuid4(binding.DeviceID)
		check(t, err)
		p.tab(&OwnerBinding{DeviceID: device, GrantRevision: 1, Current: func() (bool, error) {
			return sessions.Current(context.Background(), binding)
		}})
		// Less than one window, so that the extension is asked only once: the
		// read ends by the removed session itself.
		data := bytes.Repeat([]byte("0123456789"), 20000)
		b := begin(5, data)
		p.upload(b, data)
		m := p.ok(grantOf(b)).(wire.MintedRead)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
		req.Header.Set("Tmt-Object-Proof", m.Proof.String())
		w := slowReader{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
		done := make(chan error, 1)
		go func() { done <- p.ServeRead(w, req, "alpha", m.ID.String()) }()
		select {
		case conn := <-p.incoming:
			_, err := http.ReadRequest(bufio.NewReader(conn))
			check(t, err)
			_, err = fmt.Fprint(conn, "HTTP/1.1 204 Status\r\n\r\n")
			check(t, err)
			conn.Close()
		case <-ctx.Done():
			t.Fatal("the read did not ask the extension")
		}
		select {
		case <-w.first:
		case <-ctx.Done():
			t.Fatal("the read did not begin")
		}
		if removed {
			_, err := p.store.Revoke(ctx, binding.DeviceID)
			check(t, err)
			sessions.EndDevice(ctx, binding.DeviceID)
		}
		close(w.release)
		err = <-done
		if !removed {
			check(t, err)
			want(t, bytes.Equal(w.Body.Bytes(), data), true)
			continue
		}
		want(t, errors.Is(err, ErrUnavailable), true)
		want(t, w.Body.Len(), objects.ChunkBytes)
	}
}
