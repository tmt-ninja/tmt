package operations

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func (h *mountedDoor) get(cookie, path string, status int) string {
	h.t.Helper()
	req, err := http.NewRequestWithContext(h.t.Context(), "GET", h.origin+path, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status {
		h.t.Fatalf("get %s: %d %s %v", path, res.StatusCode, body, err)
	}
	return string(body)
}
func echoTunnel(t *testing.T, c net.Conn) {
	t.Helper()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	const msg = "\x00tab\xff"
	if _, err := io.WriteString(c, msg); err != nil {
		t.Fatal(err)
	}
	var got [len(msg)]byte
	if _, err := io.ReadFull(c, got[:]); err != nil || string(got[:]) != msg {
		t.Fatal(got, err)
	}
}
func detach(t *testing.T, a tab, c net.Conn) {
	t.Helper()
	c.Close()
	until := time.Now().Add(3 * time.Second)
	for a.state.HasTransport() {
		if time.Now().After(until) {
			t.Fatal("transport did not detach")
		}
		runtime.Gosched()
	}
}
func closedBefore(r io.Reader, before func() bool) bool {
	var p [1]byte
	for before() {
		n, err := r.Read(p[:])
		if n != 0 {
			return false
		}
		if !errors.Is(err, sys.ErrStdioInterrupted) {
			return errors.Is(err, io.EOF) || errors.Is(err, sys.ErrSocketReset)
		}
	}
	return false
}

type interruptedRead []error

func (s *interruptedRead) Read([]byte) (int, error) { err := (*s)[0]; *s = (*s)[1:]; return 0, err }

func TestClosureRetriesOnlyInterruptsWithinOriginalDeadline(t *testing.T) {
	for _, end := range []error{io.EOF, sys.ErrSocketReset, io.ErrUnexpectedEOF, nil} {
		r := interruptedRead{sys.ErrStdioInterrupted, end}
		if closedBefore(&r, func() bool { return true }) != (end == io.EOF || end == sys.ErrSocketReset) {
			t.Fatal(end)
		}
	}
	r := interruptedRead{sys.ErrStdioInterrupted, sys.ErrStdioInterrupted, io.EOF}
	if closedBefore(&r, func() bool { return len(r) > 1 }) || len(r) != 1 {
		t.Fatal("extended deadline")
	}
}
func requireClosed(t *testing.T, c net.Conn) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	c.SetReadDeadline(end)
	if !closedBefore(c, func() bool { return time.Now().Before(end) }) {
		t.Fatal("expected EOF or reset")
	}
}

const shellPath = testPrefix + "/x/-/shell"

func TestSharedCookieSelectsLiveTabAndReattachesWithinGrace(t *testing.T) {
	h := loopback(t, "browser", 0)
	a := h.tab()
	first := h.attach(a)
	b := h.tab()
	other := h.attach(b)
	if a.id == b.id || a.cookie == b.cookie || h.get("", mountPath, 200) != "" || h.get(a.cookie+"; "+a.cookie, mountPath, 200) != "" {
		t.Fatal("cookie isolation")
	}
	for _, x := range []tab{a, b} {
		if !strings.Contains(h.get(x.cookie, mountPath, 200), h.grant.ClientID) {
			t.Fatal("missing device")
		}
	}
	extra := h.connect(b.cookie, a.id, 101)
	first.Close()
	h.advance(61 * time.Second)
	echoTunnel(t, extra)
	echoTunnel(t, other)
	detach(t, a, extra)
	h.advance(59 * time.Second)
	if h.get(a.cookie, mountPath, 200) == "" {
		t.Fatal("lost reload")
	}
	again := h.connect(b.cookie, a.id, 101)
	echoTunnel(t, again)
	detach(t, a, again)
	h.advance(61 * time.Second)
	h.connect(b.cookie, a.id, 404)
	if !a.state.Ended() || h.get(a.cookie, mountPath, 200) != "" || h.tab().id == a.id {
		t.Fatal("detached tab did not expire")
	}
	echoTunnel(t, other)
}
func TestLatestCookieFollowsTwoSuccessiveSurvivors(t *testing.T) {
	h := loopback(t, "browser", 0)
	c := h.tab()
	oldest := h.attach(c)
	h.advance(time.Second)
	a := h.tab()
	second := h.attach(a)
	b := h.tab()
	for _, step := range []struct{ lost, live tab }{{b, a}, {a, c}} {
		h.advance(61 * time.Second)
		current, ok := h.sessions.Context(t.Context(), &b.cookie)
		if !ok || !step.lost.state.Ended() || current.Session != step.live.state || h.get(b.cookie, mountPath, 200) != current.Context.HeaderValue() {
			t.Fatal("incorrect carrier")
		}
		h.connect(b.cookie, step.lost.id, 404)
		if step.live.id == a.id {
			detach(t, a, second)
		}
	}
	echoTunnel(t, oldest)
	h.tab()
	if h.get(b.cookie, mountPath, 200) != "" {
		t.Fatal("retired alias")
	}
}
func (h *mountedDoor) probe(a tab, status int) map[string]any {
	h.t.Helper()
	got, _ := h.exchange(h.wire(a.id, 1, "capabilities", []byte("{}")), h.origin, "", status)
	return got
}
func TestOpenEvictsOldestDetachedOnly(t *testing.T) {
	for _, kind := range []string{"burst", "recent disconnect", "lowered", "lowered below attached"} {
		t.Run(kind, func(t *testing.T) {
			h := loopback(t, "browser", 4)
			var tabs []tab
			var peers []net.Conn
			attached := map[string]int{"burst": 2, "recent disconnect": 1, "lowered": 0, "lowered below attached": 3}[kind]
			for i := range 4 {
				a := h.tab()
				tabs = append(tabs, a)
				if i < attached {
					peers = append(peers, h.attach(a))
				}
				if kind == "recent disconnect" && i == 1 {
					detach(t, a, h.attach(a))
				}
				h.advance(time.Second)
			}
			limit := map[string]int{"burst": 4, "recent disconnect": 4, "lowered": 3, "lowered below attached": 2}[kind]
			h.limit.Store(int64(limit))
			if attached > limit {
				got, set := h.exchange(h.opening(), h.origin, "", 200)
				if path(got, "error", "code") != "REMOTE_SESSION_LIMIT" || set != "" {
					t.Fatal(got)
				}
			} else {
				h.tab()
			}
			for i, a := range tabs {
				evicted := i >= attached && i < attached+5-limit
				if a.state.Ended() != evicted {
					t.Fatalf("tab %d ended=%v", i, a.state.Ended())
				}
				if evicted {
					got := h.probe(a, 200)
					if path(got, "error", "code") != "REMOTE_SESSION_EVICTED" || path(got, "error", "limit") != float64(limit) || path(got, "error", "settingsUrl") != nil {
						t.Fatal(got)
					}
				}
			}
			for _, c := range peers {
				echoTunnel(t, c)
			}
		})
	}
}
func TestPermanentPairingCountsSessionsSeparatelyFromTunnels(t *testing.T) {
	for _, limit := range []int{1, 4, 8, 16, 0} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			h := loopback(t, "browser", limit)
			var peers []net.Conn
			var tabs []tab
			n := limit
			if n == 0 {
				n = 10
			}
			for range n {
				a := h.tab()
				tabs = append(tabs, a)
				peers = append(peers, h.attach(a))
			}
			if limit != 0 {
				got, set := h.exchange(h.opening(), h.origin, "", 200)
				if path(got, "error", "limit") != float64(limit) || set != "" {
					t.Fatal(got)
				}
			}
			if h.count("SELECT count(*) FROM grants") != 1 {
				t.Fatal("repaired")
			}
			if got := h.count("SELECT count(*) FROM sessions WHERE ended_reason IS NULL"); got != n {
				t.Fatalf("live sessions = %d, want %d", got, n)
			}
			for i, peer := range peers {
				echoTunnel(t, peer)
				detach(t, tabs[i], peer)
			}
			if got := h.count("SELECT count(*) FROM sessions WHERE ended_reason IS NULL"); got != n {
				t.Fatalf("sessions after disconnect = %d, want %d", got, n)
			}
		})
	}
}

func TestWindowShutdownEndsTransportsEvenWhenStopNoticesRollBack(t *testing.T) {
	h := loopback(t, "browser", 0)
	a, b := h.tab(), h.tab()
	c, d := h.attach(a), h.attach(b)
	// Fail on the second row regardless of iteration order. A per-session
	// commit would leave the first notice behind.
	h.oracle(`CREATE TRIGGER interrupt_stop BEFORE UPDATE OF ended_reason ON sessions
 WHEN NEW.ended_reason='REMOTE_SERVE_STOPPED' AND EXISTS(SELECT 1 FROM sessions WHERE ended_reason='REMOTE_SERVE_STOPPED')
 BEGIN SELECT RAISE(ABORT,'interrupted stop'); END`)
	// Keep storage unavailable until both independent transports are closed.
	stopped := make(chan struct{})
	if err := h.sessions.WithStoreOnly(func(*remotestore.Store) error {
		go func() { defer close(stopped); h.sessions.Shutdown(t.Context()) }()
		requireClosed(t, c)
		requireClosed(t, d)
		if !a.state.Ended() || !b.state.Ended() {
			t.Fatal("live session during shutdown")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not finish after store release")
	}
	if got := h.count("SELECT count(*) FROM sessions WHERE ended_reason IS NOT NULL"); got != 0 {
		t.Fatalf("partial stop notice count = %d", got)
	}
	h.oracle("DROP TRIGGER interrupt_stop")
	h.sessions.Shutdown(t.Context())
	if got := h.count("SELECT count(*) FROM sessions WHERE ended_reason='REMOTE_SERVE_STOPPED'"); got != 2 {
		t.Fatalf("retry committed %d notices", got)
	}
}

func (h *mountedDoor) terminal(action string) {
	h.t.Helper()
	ctx := h.t.Context()
	target, err := h.store.ResolveMachine(ctx, h.grant.ClientID)
	if err != nil {
		h.t.Fatal(err)
	}
	_, err = h.ops.management.(*Devices).Terminal(ctx, func(s *remotestore.Store) (remotestore.Change, error) {
		return s.TerminalMachine(ctx, target, action, "Renamed", "")
	})
	if err != nil {
		h.t.Fatal(err)
	}
}
func TestRenamePreservesMountedAuthorityAndRevocationClosesTunnels(t *testing.T) {
	h := loopback(t, "browser", 0)
	a := h.tab()
	c := h.attach(a)
	b := h.tab()
	d := h.attach(b)
	if shell := h.get(a.cookie, shellPath, 200); !strings.Contains(shell, `"extension":"remote"`) || !strings.HasSuffix(shell, `"version":1}`) {
		t.Fatal("shell")
	}
	h.terminal("rename")
	current, ok := h.sessions.Context(t.Context(), &a.cookie)
	if !ok || current.Session != a.state || current.Context.GrantRevision != 1 || current.Context.Name != "Renamed" || h.get(a.cookie, mountPath, 200) != current.Context.HeaderValue() {
		t.Fatal(current)
	}
	echoTunnel(t, c)
	h.terminal("remove")
	if !a.state.Ended() || !b.state.Ended() {
		t.Fatal("revocation acknowledged with live sessions")
	}
	requireClosed(t, c)
	requireClosed(t, d)
	h.get(a.cookie, shellPath, 404)
	h.probe(a, 404)
}
func TestRevisionAndShutdownNoticesRequireLiveWindowAndSignature(t *testing.T) {
	for _, stop := range []bool{false, true} {
		h := loopback(t, "browser", 8)
		a := h.tab()
		c := h.attach(a)
		code := "REMOTE_GRANT_CHANGED"
		if stop {
			h.sessions.Shutdown(t.Context())
			code = "REMOTE_SERVE_STOPPED"
		} else {
			if _, err := h.store.SetTalk(t.Context(), h.grant.ClientID, true); err != nil {
				t.Fatal(err)
			}
			h.advance(2 * time.Second)
		}
		requireClosed(t, c)
		if got := h.probe(a, 200); path(got, "error", "code") != code {
			t.Fatal(got)
		}
		bad := h.wire(a.id, 1, "capabilities", []byte("{}"))
		bad["signature"] = remoteprotocol.EncodeBase64URL(make([]byte, 64))
		h.exchange(bad, h.origin, "", 404)
		h.oracle("UPDATE sessions SET window_id=?", remoteprotocol.NewID())
		h.probe(a, 404)
		h.oracle("UPDATE sessions SET window_id=?,ended_at_ms=1", h.window)
		h.advance(2 * time.Second)
		h.probe(a, 404)
	}
}
func TestSignedRenameKeepsFrozenHoldAcrossDisconnect(t *testing.T) {
	core := newCoreFixture(t)
	h := loopbackWithCore(t, "browser", 0, core)
	h.oracle("UPDATE grants SET scopes=?,mode='hold'", strings.Join(supportedScopes, " "))
	if _, err := h.store.Designate(t.Context(), h.grant.ClientID, h.origin); err != nil {
		t.Fatal(err)
	}
	a := h.tab()
	c := h.attach(a)
	id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	held, _ := h.exchange(h.sendWire(a.id, 1, id, recipient, "hello"), h.origin, "", 200)
	if held["state"] != "held" {
		t.Fatal(held)
	}
	rid := remoteprotocol.NewID()
	wire := h.wire(a.id, 2, "remote.devices.rename", encode(t, object_("operationId", rid, "clientId", h.grant.ClientID, "name", "New")))
	wire["id"] = rid
	h.resign(wire)
	got, _ := h.exchange(wire, h.origin, "", 200)
	if got["sessionEnded"] != false || path(got, "result", "device", "revision") != float64(1) || !strings.Contains(h.get(a.cookie, mountPath, 200), "New") || h.count("SELECT count(*) FROM audit WHERE operation_id=? AND operation='remote.devices.rename' AND decision='committed'", rid) != 1 {
		t.Fatal(got)
	}
	receipt, _ := h.exchange(h.wire(a.id, 3, "remote.management.operation", encode(t, object_("operationId", rid))), h.origin, "", 200)
	if !equalJSON(t, got, receipt) {
		t.Fatal(receipt)
	}
	echoTunnel(t, c)
	detach(t, a, c)
	h.advance(61 * time.Second)
	approval := NewApproval(h.sessions, h.ops)
	grant, preview, err := approval.Preview(t.Context(), id)
	if err != nil || preview.Message != "[remote: Test device]\nhello" {
		t.Fatal(preview, err)
	}
	confirmed, err := approval.Confirm(t.Context(), id, grant)
	if err != nil || stateOf(confirmed) != "accepted" {
		t.Fatal(string(confirmed), err)
	}
	b := h.tab()
	again, _ := h.exchange(h.sendWire(b.id, 1, id, recipient, "hello"), h.origin, "", 200)
	if again["state"] != "accepted" || core.asked("user.identity") != 1 {
		t.Fatal(again)
	}
}

func TestDeviceCallbacksRetryAndReplayCommittedState(t *testing.T) {
	h := loopback(t, "browser", 0)
	run := func() (chan map[string]any, func()) {
		ctx, cancel := context.WithCancel(t.Context())
		seen := make(chan map[string]any, 8)
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.ops.management.(*Devices).RunEvents(ctx, func(ctx context.Context, event map[string]any) bool {
				ack := h.mounts.DeviceEvent(ctx, event)
				if ack {
					seen <- event
				}
				return ack
			})
		}()
		stop := func() {
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Error("worker stuck")
			}
		}
		t.Cleanup(stop)
		return seen, stop
	}
	check := func(seen chan map[string]any, kind string, name any) {
		t.Helper()
		select {
		case e := <-seen:
			if e["deviceId"] != h.grant.ClientID || e["type"] != kind || e["name"] != name {
				t.Fatal(e)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("missing callback")
		}
	}
	seen, stop := run()
	check(seen, "device.renamed", h.grant.Name)
	if h.events.Load() < 2 {
		t.Fatal("failed delivery not retried")
	}
	h.terminal("rename")
	check(seen, "device.renamed", "Renamed")
	h.terminal("remove")
	check(seen, "device.revoked", nil)
	stop()
	restarted, _ := run()
	check(restarted, "device.revoked", nil)
}

func TestDetachedAuthorityLossRefusesReloadImmediately(t *testing.T) {
	for _, kind := range []string{"evict", "revoke", "revision", "expiry", "stop", "end"} {
		t.Run(kind, func(t *testing.T) {
			h := loopback(t, "browser", 1)
			a := h.tab()
			detach(t, a, h.attach(a))
			if h.get(a.cookie, mountPath, 200) == "" {
				t.Fatal("lost grace")
			}
			var err error
			switch kind {
			case "evict":
				h.tab()
				if got := h.probe(a, 200); path(got, "error", "code") != "REMOTE_SESSION_EVICTED" || path(got, "error", "limit") != float64(1) {
					t.Fatal(got)
				}
			case "revoke":
				h.terminal("remove")
			case "revision":
				_, err = h.store.SetTalk(t.Context(), h.grant.ClientID, true)
			case "expiry":
				h.oracle("UPDATE grants SET expires_at_ms=1")
			case "stop":
				h.sessions.Shutdown(t.Context())
			case "end":
				h.sessions.EndDevice(t.Context(), h.grant.ClientID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if h.get(a.cookie, mountPath, 200) != "" || !a.state.Ended() {
				t.Fatal("detached authority retained")
			}
			h.connect(a.cookie, a.id, 404)
		})
	}
}
func TestEntryBurstKeepsAttachedAndOtherDevice(t *testing.T) {
	h := loopback(t, "browser", 3)
	x := h.attach(h.tab())
	y := h.attach(h.tab())
	original, key := h.grant, h.key
	h.key = ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	h.grant.PublicKey = [32]byte(h.key.Public().(ed25519.PublicKey))
	h.grant.ClientID = remoteprotocol.NewID()
	if _, err := h.store.CommitGrant(t.Context(), h.grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	other := h.tab()
	h.grant, h.key = original, key
	prev := h.tab()
	for range 5 {
		h.advance(time.Second)
		next := h.tab()
		if got := h.probe(prev, 200); path(got, "error", "code") != "REMOTE_SESSION_EVICTED" || other.state.Ended() || next.state.Ended() {
			t.Fatal(got)
		}
		echoTunnel(t, x)
		echoTunnel(t, y)
		prev = next
	}
}

func TestUnresponsiveCallbackDoesNotHoldMutationOrShutdown(t *testing.T) {
	h := loopback(t, "browser", 0)
	h.blockEvent.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ops.management.(*Devices).RunEvents(ctx, h.mounts.DeviceEvent)
	}()
	select {
	case <-h.holdEvent:
	case <-time.After(3 * time.Second):
		t.Fatal("missing callback")
	}
	h.terminal("rename")
	select {
	case <-h.eventClosed:
		t.Fatal("mutation waited for callback")
	default:
	}
	if h.count("SELECT count(*) FROM grants WHERE name='Renamed'") != 1 {
		t.Fatal("rename blocked behind delivery")
	}
	cancel()
	h.mounts.Shutdown()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker not joined")
	}
}
