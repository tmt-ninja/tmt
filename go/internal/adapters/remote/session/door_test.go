package session

import (
	"bytes"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func cookieEntry(id, client string, token byte) *entry {
	hash := [32]byte(bytes.Repeat([]byte{token}, 32))
	return &entry{id: id, clientID: client, busy: new(atomic.Bool), token: &hash, grantRevision: 1, state: NewState(time.Now)}
}

func insertCookie(l *live, session *entry) {
	l.issueCookie(session.clientID, session.id, *session.token)
	l.bySession[session.id] = session
}

func newLive() *live {
	return &live{bySession: map[string]*entry{}, byToken: map[[32]byte]string{}, latestToken: map[string][32]byte{}, nonces: map[[2]string]uint64{}}
}

// Native session.rs cookie_tests hundred_cookie_issue_remove_cycles_keep_only_one_latest_alias.
func TestHundredCookieIssueRemoveCyclesKeepOnlyOneLatestAlias(t *testing.T) {
	l := newLive()
	insertCookie(l, cookieEntry("survivor", "device", 0))
	insertCookie(l, cookieEntry("other", "other-device", 255))
	var previous *[32]byte
	for token := 1; token <= 100; token++ {
		insertCookie(l, cookieEntry("temporary", "device", byte(token)))
		if previous != nil {
			if _, ok := l.byToken[*previous]; ok {
				t.Fatalf("cycle %d kept the superseded alias", token)
			}
		}
		removed := l.bySession["temporary"]
		delete(l.bySession, "temporary")
		l.removeCookie(removed, "survivor")
		hash := [32]byte(bytes.Repeat([]byte{byte(token)}, 32))
		if l.byToken[hash] != "survivor" || len(l.byToken) > len(l.bySession)+1 || len(l.byToken) != 3 {
			t.Fatalf("cycle %d: aliases %v", token, l.byToken)
		}
		previous = &hash
	}
	removed := l.bySession["survivor"]
	delete(l.bySession, "survivor")
	l.removeCookie(removed, "")
	if len(l.byToken) != 1 || len(l.latestToken) != 1 || l.byToken[[32]byte(bytes.Repeat([]byte{255}, 32))] != "other" {
		t.Fatalf("after the last removal: %v %v", l.byToken, l.latestToken)
	}
}

// Native session.rs cookie_tests removal_cleans_all_nonlatest_aliases_and_carries_the_latest_pointer_again.
func TestRemovalCleansAllNonlatestAliasesAndCarriesTheLatestPointerAgain(t *testing.T) {
	l := newLive()
	insertCookie(l, cookieEntry("older", "device", 1))
	insertCookie(l, cookieEntry("carrier", "device", 2))
	insertCookie(l, cookieEntry("issuer", "device", 3))
	issuer := l.bySession["issuer"]
	delete(l.bySession, "issuer")
	l.removeCookie(issuer, "carrier")
	// Extra stale aliases must not survive cleanup even if an earlier owner
	// left them.
	l.byToken[[32]byte(bytes.Repeat([]byte{4}, 32))] = "carrier"
	carrier := l.bySession["carrier"]
	delete(l.bySession, "carrier")
	l.removeCookie(carrier, "older")
	key := func(b byte) [32]byte { return [32]byte(bytes.Repeat([]byte{b}, 32)) }
	if l.byToken[key(3)] != "older" || len(l.byToken) != 2 {
		t.Fatalf("aliases = %v", l.byToken)
	}
	for _, stale := range []byte{2, 4} {
		if _, ok := l.byToken[key(stale)]; ok {
			t.Fatalf("stale alias %d survived", stale)
		}
	}
}

// Native session.rs restart_tests restart_held_approval_still_defers_and_preserves_the_row.
func TestRestartHeldApprovalStillDefersAndPreservesTheRow(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{mode: "hold"})
	id := remoteprotocol.NewID()
	door.oracle(`INSERT INTO operations(id,client_id,operation,digest,frozen,phase,receipt,updated_ms,grant_revision,member_id)
		VALUES(?1,?2,'dispatch.create',zeroblob(32),?3,'held',?4,1,1,(SELECT member_id FROM member_machines WHERE client_id=?2))`,
		id, door.grant.ClientID, []byte("held intent"), `{"state":"held","operationId":"`+id+`"}`)
	ran := false
	stopped, err := door.sessions.WhileIdle(t.Context(), time.Now().Add(250*time.Millisecond), func() (bool, error) {
		ran = true
		return true, nil
	})
	if err != nil || stopped || ran {
		t.Fatalf("a held approval allowed the restart: %t %t %v", stopped, ran, err)
	}
	if session, ok, err := door.store.OperationSession(t.Context(), door.grant.ClientID, id); err != nil || session != "" || ok {
		t.Fatalf("held row changed: %q %t %v", session, ok, err)
	}
	door.oracle("DELETE FROM operations WHERE id=?1", id)
	if stopped, err := door.sessions.WhileIdle(t.Context(), time.Now().Add(250*time.Millisecond), func() (bool, error) { return true, nil }); err != nil || !stopped {
		t.Fatalf("an idle door deferred: %t %v", stopped, err)
	}
}

// Native session.rs restart_tests restart_active_session_effect_still_defers.
func TestRestartActiveSessionEffectStillDefers(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	permit := door.admitted(door.wire(door.open(), "1", "capabilities", []byte("{}")))
	stopped, err := door.sessions.WhileIdle(t.Context(), time.Now().Add(250*time.Millisecond), func() (bool, error) {
		t.Fatal("an effect in flight allowed the restart")
		return true, nil
	})
	if err != nil || stopped || !permit.busy.Load() {
		t.Fatalf("restart with an effect in flight: %t %v", stopped, err)
	}
}

// Native session.rs restart_tests restart_empty_live_contention_is_not_session_activity
// and restart_store_observation_contention_is_not_held_approval.
func TestRestartLockContentionIsNotSessionActivity(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	for _, held := range []func() func(){
		func() func() { door.sessions.mu.Lock(); return door.sessions.mu.Unlock },
		func() func() { door.sessions.storeMu.Lock(); return door.sessions.storeMu.Unlock },
	} {
		release := held()
		timer := time.AfterFunc(50*time.Millisecond, release)
		stopped, err := door.sessions.WhileIdle(t.Context(), time.Now().Add(5*time.Second), func() (bool, error) { return true, nil })
		timer.Stop()
		if err != nil || !stopped {
			t.Fatalf("observation contention deferred the restart: %t %v", stopped, err)
		}
	}
}

// Native session.rs maintenance_tests
// a_maintenance_pass_reads_each_device_grant_once_and_ends_only_that_devices_sessions,
// for the ending: the per-pass grant read count has no Go counter.
func TestAMaintenancePassEndsOnlyTheRevokedDevicesSessions(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	devices := []string{door.grant.ClientID}
	for index := range 2 {
		grant := door.grant
		grant.ClientID = remoteprotocol.NewID()
		grant.PublicKey[0] += byte(index + 1)
		if _, err := door.store.CommitGrant(t.Context(), grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
			t.Fatal(err)
		}
		devices = append(devices, grant.ClientID)
	}
	door.sessions.mu.Lock()
	for _, device := range devices {
		for range 4 {
			id := remoteprotocol.NewID()
			door.sessions.live.bySession[id] = &entry{id: id, clientID: device, busy: new(atomic.Bool), grantRevision: 1, state: NewState(door.clock.Now)}
		}
	}
	door.sessions.mu.Unlock()
	if err := door.sessions.Maintain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if live := len(door.sessions.live.bySession); live != 12 {
		t.Fatalf("live sessions = %d", live)
	}
	door.oracle("UPDATE grants SET disabled=1 WHERE client_id=?1", devices[0])
	door.clock.Advance(MaintenanceInterval)
	if err := door.sessions.Maintain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if live := len(door.sessions.live.bySession); live != 8 {
		t.Fatalf("live sessions after one revocation = %d", live)
	}
	for _, session := range door.sessions.live.bySession {
		if session.clientID == devices[0] {
			t.Fatal("a revoked device's session survived")
		}
	}
}

// Native journal/tests.rs wait_wakes_on_session_end_or_shutdown_even_before_wait_starts.
func TestWaitWakesOnSessionEndOrShutdownEvenBeforeWaitStarts(t *testing.T) {
	for _, stop := range []bool{false, true} {
		door := newOwnerDoor(t, doorOptions{})
		// The change lands before the wait starts: the captured generation
		// keeps it from being lost.
		if stop {
			door.sessions.Shutdown(t.Context())
		} else {
			door.sessions.EndDevice(t.Context(), door.grant.ClientID)
		}
		started := time.Now()
		err := door.sessions.Wait(0, time.Now().Add(25*time.Second))
		if time.Since(started) > 2*time.Second {
			t.Fatalf("stop=%t: the wait missed the change", stop)
		}
		if stop && remoteCode(err) != "REMOTE_SERVE_STOPPED" || !stop && err != nil {
			t.Fatalf("stop=%t: wait = %v", stop, err)
		}
	}
	// A change after the wait starts wakes it too.
	door := newOwnerDoor(t, doorOptions{})
	timer := time.AfterFunc(20*time.Millisecond, func() { door.sessions.EndDevice(t.Context(), door.grant.ClientID) })
	defer timer.Stop()
	started := time.Now()
	if err := door.sessions.Wait(0, time.Now().Add(25*time.Second)); err != nil || time.Since(started) > 2*time.Second {
		t.Fatalf("wait across a later change = %v after %v", err, time.Since(started))
	}
}

// openWire is a fresh signed session.open control with a valid nonce.
func (d *ownerDoor) openWire() map[string]any { return d.wire("new", "0", "session.open", d.nonce()) }

func (d *ownerDoor) tryOpen(wire map[string]any, origin *string) (Opened, bool) {
	return d.sessions.Open(d.t.Context(), origin, encode(d.t, wire))
}

// openCode requires a signed rejected open and returns its code.
func (d *ownerDoor) openCode(wire map[string]any) string {
	d.t.Helper()
	opened, ok := d.tryOpen(wire, d.requestOrigin())
	if !ok || opened.Cookie != "" {
		d.t.Fatalf("open = %t, cookie %q; want a signed rejection", ok, opened.Cookie)
	}
	reply := d.reply(opened.Response)
	payload := d.verifyReply(reply, wire)
	if reply["sessionId"] != "new" || reply["sequence"] != "1" {
		d.t.Fatalf("rejected open session %v sequence %v", reply["sessionId"], reply["sequence"])
	}
	return payload["error"].(map[string]any)["code"].(string)
}

// R5a rows for session.open refusals that native proves only in
// tests/sessions.rs (moved to R6b): each drives Sessions directly.
func TestSessionOpenRefusalsAreOpaqueBeforeTheSignatureVerifies(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	for name, change := range map[string]func(map[string]any){
		"machine": func(w map[string]any) { w["machineId"] = remoteprotocol.NewID() },
		"window":  func(w map[string]any) { w["windowId"] = remoteprotocol.NewID() },
		"skew":    func(w map[string]any) { w["timestampMs"] = uint64(time.Now().Add(-61 * time.Second).UnixMilli()) },
		"future":  func(w map[string]any) { w["timestampMs"] = uint64(time.Now().Add(61 * time.Second).UnixMilli()) },
		"origin":  func(w map[string]any) { w["origin"] = testDoor },
		"client":  func(w map[string]any) { w["clientId"] = remoteprotocol.NewID() },
		"request": func(w map[string]any) {
			w["kind"], w["sessionId"], w["sequence"] = "request", remoteprotocol.NewID(), "1"
		},
		"subscribe": func(w map[string]any) { w["operation"] = "subscribe" },
		"no nonce":  func(w map[string]any) { w["payload"] = remoteprotocol.EncodeBase64URL([]byte(`{}`)) },
		"extra": func(w map[string]any) {
			w["payload"] = remoteprotocol.EncodeBase64URL([]byte(`{"clientNonce":"` + strings.Repeat("a", 32) + `","x":1}`))
		},
		"uppercase": func(w map[string]any) {
			w["payload"] = remoteprotocol.EncodeBase64URL([]byte(`{"clientNonce":"` + strings.Repeat("A", 32) + `"}`))
		},
		"short": func(w map[string]any) {
			w["payload"] = remoteprotocol.EncodeBase64URL([]byte(`{"clientNonce":"` + strings.Repeat("a", 31) + `"}`))
		},
	} {
		wire := door.openWire()
		change(wire)
		// A change the canonical framing cannot express keeps the old
		// signature; decoding refuses it before any verification.
		if _, err := fixtureEnvelope(wire).CanonicalBytes(); err == nil {
			door.resign(wire)
		}
		if opened, ok := door.tryOpen(wire, nil); ok {
			t.Fatalf("%s: open answered %s", name, opened.Response)
		}
	}
	unsigned := door.openWire()
	unsigned["signature"] = remoteprotocol.EncodeBase64URL(make([]byte, 64))
	if _, ok := door.tryOpen(unsigned, nil); ok {
		t.Fatal("an unsigned open was answered")
	}
	evil := "https://evil.example"
	if _, ok := door.tryOpen(door.openWire(), &evil); ok {
		t.Fatal("a cli open with a request Origin was answered")
	}
	// Opaque refusals record nothing: the device still opens normally.
	door.open()
}

func TestSessionOpenOriginsFollowTheDeviceKind(t *testing.T) {
	other := "http://127.0.0.1:40001"
	for _, row := range []struct {
		kind     string
		accepted func(d *ownerDoor) []*string
		refused  func(d *ownerDoor) []*string
	}{
		{"browser", func(d *ownerDoor) []*string { return []*string{d.requestOrigin()} }, func(d *ownerDoor) []*string { return []*string{nil, &other} }},
		{"addon", func(d *ownerDoor) []*string { return []*string{d.requestOrigin()} }, func(d *ownerDoor) []*string { return []*string{nil, &other} }},
		// A browser paired from another origin than this door never opens here.
		{"foreign-browser", func(*ownerDoor) []*string { return nil }, func(d *ownerDoor) []*string { return []*string{d.requestOrigin(), nil} }},
	} {
		door := newOwnerDoor(t, doorOptions{kind: row.kind})
		for _, origin := range row.refused(door) {
			if _, ok := door.tryOpen(door.openWire(), origin); ok {
				t.Fatalf("%s: open from %v was answered", row.kind, origin)
			}
		}
		for _, origin := range row.accepted(door) {
			if _, ok := door.tryOpen(door.openWire(), origin); !ok {
				t.Fatalf("%s: open from %v was refused", row.kind, *origin)
			}
		}
	}
}

func TestSessionOpenReplaysAndNonceCapacityRefuse(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	wire := door.openWire()
	if _, ok := door.tryOpen(wire, nil); !ok {
		t.Fatal("first open refused")
	}
	if _, ok := door.tryOpen(wire, nil); ok {
		t.Fatal("a replayed open was answered")
	}
	// The nonce, not the envelope, is the replay key.
	again := door.wire("new", "0", "session.open", nil)
	again["payload"] = wire["payload"]
	door.resign(again)
	if _, ok := door.tryOpen(again, nil); ok {
		t.Fatal("a reused nonce in a new envelope was answered")
	}
	door.sessions.mu.Lock()
	for index := len(door.sessions.live.nonces); index < nonceLimit; index++ {
		door.sessions.live.nonces[[2]string{"filler", strings.Repeat("0", 28) + sequenceText(uint64(index))}] = ^uint64(0)
	}
	door.sessions.mu.Unlock()
	if _, ok := door.tryOpen(door.openWire(), nil); ok {
		t.Fatal("an open past the nonce capacity was answered")
	}
}

func TestEndedAuthorityGetsASignedRejectedOpenThatSpendsItsNonce(t *testing.T) {
	expiry := uint64(time.Now().Add(time.Hour).UnixMilli())
	for _, row := range []struct {
		change string
		code   string
	}{
		{"UPDATE grants SET disabled=1, revision=revision+1", "REMOTE_DEVICE_REVOKED"},
		{"UPDATE grants SET expires_at_ms=1", "REMOTE_GRANT_EXPIRED"},
	} {
		door := newOwnerDoor(t, doorOptions{expiry: &expiry})
		door.oracle(row.change)
		wire := door.openWire()
		if code := door.openCode(wire); code != row.code {
			t.Fatalf("%s: rejected open = %q", row.change, code)
		}
		if _, ok := door.tryOpen(wire, nil); ok {
			t.Fatalf("%s: the rejected open's nonce was not spent", row.change)
		}
	}
}

func TestSessionOpenSpendsTheCallBudget(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	now := uint64(time.Now().UnixMilli())
	for range 120 {
		if err := door.store.ChargeCall(t.Context(), door.grant.ClientID, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := door.tryOpen(door.openWire(), nil); ok {
		t.Fatal("an open past the call budget was answered")
	}
}

func TestSessionLimitRefusesWhenEverySessionIsAttached(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	setLimit(t, door.root, intPointer(1))
	first := door.open()
	release, ok := door.sessions.live.bySession[first].state.Attach()
	if !ok {
		t.Fatal("attach refused")
	}
	wire := door.openWire()
	opened, answered := door.tryOpen(wire, nil)
	if !answered {
		t.Fatal("the capped open was not answered")
	}
	payload := door.verifyReply(door.reply(opened.Response), wire)["error"].(map[string]any)
	want := map[string]any{"code": "REMOTE_SESSION_LIMIT",
		"message": "Device session limit reached; close another page or change the session limit.",
		"limit":   1, "settingsUrl": testDoor + "/remote/settings"}
	if !equalJSON(t, payload, want) {
		t.Fatalf("capped open = %v", payload)
	}
	// The attached session survives; after its last transport closes it is
	// the one evicted.
	door.admitOnce(door.wire(first, "1", "capabilities", []byte("{}")))
	release()
	second := door.open()
	if code := door.signedCode(door.admit(door.wire(first, "2", "capabilities", []byte("{}")))); code != "REMOTE_SESSION_EVICTED" {
		t.Fatalf("detached session = %q", code)
	}
	door.admitOnce(door.wire(second, "1", "capabilities", []byte("{}")))
}

func TestAStoppedDoorRefusesOpens(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	door.sessions.Shutdown(t.Context())
	if _, ok := door.tryOpen(door.openWire(), nil); ok {
		t.Fatal("a stopped door answered an open")
	}
}

// browserCookie opens a browser session and returns its Cookie header value.
func (d *ownerDoor) browserCookie() (string, string) {
	d.t.Helper()
	wire := d.openWire()
	opened, ok := d.tryOpen(wire, d.requestOrigin())
	if !ok {
		d.t.Fatal("browser open refused")
	}
	prefix := CookieName + "="
	parts := strings.Split(opened.Cookie, "; ")
	attributes := "; HttpOnly; SameSite=Strict"
	if remoteprotocol.NetworkOrigin(d.grant.Origin) {
		attributes += "; Secure"
	}
	if !strings.HasPrefix(parts[0], prefix) || !strings.HasSuffix(opened.Cookie, attributes) ||
		!strings.HasPrefix(parts[1], "Path=/r/") || !strings.HasSuffix(parts[1], "/x/") {
		d.t.Fatalf("Set-Cookie = %q", opened.Cookie)
	}
	return parts[0], d.reply(opened.Response)["sessionId"].(string)
}

func TestCookieContextCarriesTheDeviceAndRefusesEverythingElse(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{kind: "browser"})
	cookie, session := door.browserCookie()
	admitted, ok := door.sessions.Context(t.Context(), &cookie)
	if !ok || admitted.Context.DeviceID != door.grant.ClientID || admitted.Context.GrantRevision != 1 ||
		admitted.Context.PublicKey != door.grant.PublicKey || admitted.Context.Origin != testDoor {
		t.Fatalf("context = %+v, %t", admitted.Context, ok)
	}
	if requested, ok := door.sessions.ContextFor(t.Context(), &cookie, &session); !ok || requested.Session != admitted.Session {
		t.Fatal("the cookie's own session was not admitted by ID")
	}
	unknown := remoteprotocol.NewID()
	token := strings.TrimPrefix(cookie, CookieName+"=")
	for name, header := range map[string]*string{
		"absent":    nil,
		"duplicate": pointer(cookie + "; " + cookie),
		"malformed": pointer(CookieName + "=" + token[:len(token)-1]),
		"other":     pointer(CookieName + "=" + remoteprotocol.EncodeBase64URL(make([]byte, 32))),
		"name":      pointer("tmt_doors=" + token),
	} {
		if _, ok := door.sessions.Context(t.Context(), header); ok {
			t.Fatalf("%s cookie was admitted", name)
		}
	}
	if _, ok := door.sessions.ContextFor(t.Context(), &cookie, &unknown); ok {
		t.Fatal("an unknown requested session was admitted")
	}
	other := pointer("theme=dark; " + cookie)
	if _, ok := door.sessions.Context(t.Context(), other); !ok {
		t.Fatal("an unrelated cookie beside the door cookie refused it")
	}
	// Observation never extends idle; a context read does.
	door.clock.Advance(time.Second)
	if _, ok := door.sessions.ObservationContext(t.Context(), &cookie); !ok || admitted.Session.Idle() != time.Second {
		t.Fatalf("observation touched the session: idle %v", admitted.Session.Idle())
	}
	if _, ok := door.sessions.Context(t.Context(), &cookie); !ok || admitted.Session.Idle() != 0 {
		t.Fatalf("context did not touch the session: idle %v", admitted.Session.Idle())
	}
	binding := OwnerBinding{Session: admitted.Session, DeviceID: door.grant.ClientID, GrantRevision: 1}
	if live, err := door.sessions.Current(t.Context(), binding); !live || err != nil {
		t.Fatal("the live binding is not current", err)
	}
	// Other session work in the way says nothing about this session.
	door.sessions.mu.Lock()
	live, err := door.sessions.Current(t.Context(), binding)
	door.sessions.mu.Unlock()
	if live || err == nil {
		t.Fatal("a check that could not finish gave an answer", live)
	}
	// A revision change refuses the cookie and ends the device's sessions.
	door.oracle("UPDATE grants SET revision=revision+1")
	if _, ok := door.sessions.Context(t.Context(), &cookie); ok {
		t.Fatal("a cookie of an old revision was admitted")
	}
	if live, err := door.sessions.Current(t.Context(), binding); !admitted.Session.Ended() || live || err != nil {
		t.Fatal("the old revision's session survived its refused cookie")
	}
}

func TestCookieContextEndsWithIdleExpiryAndStop(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{kind: "browser"})
	cookie, _ := door.browserCookie()
	door.clock.Advance(UnattachedIdle)
	if _, ok := door.sessions.Context(t.Context(), &cookie); ok {
		t.Fatal("an idle-expired cookie was admitted")
	}
	cookie, _ = door.browserCookie()
	door.sessions.Shutdown(t.Context())
	if _, ok := door.sessions.Context(t.Context(), &cookie); ok {
		t.Fatal("a stopped door admitted a cookie")
	}
}

func pointer(value string) *string { return &value }

// Native mount.rs DeviceContext::header_value: compact JSON with every
// non-ASCII or control character escaped.
func TestDeviceContextHeaderValueIsHeaderSafe(t *testing.T) {
	context := DeviceContext{DeviceID: "11111111-1111-4111-8111-111111111111", Kind: "browser", Origin: testDoor,
		Name: "Caf\u00e9 \u2028 tab\x7f\U0001F600", PublicKey: [32]byte{1}, GrantRevision: 3}
	want := `{"deviceId":"11111111-1111-4111-8111-111111111111","kind":"browser","origin":"http://127.0.0.1:32100",` +
		`"name":"Caf\u00e9 \u2028 tab\u007f\ud83d\ude00","publicKey":"` + remoteprotocol.EncodeBase64URL(context.PublicKey[:]) +
		`","owner":true,"grantRevision":3}`
	if got := context.HeaderValue(); got != want {
		t.Fatalf("header value =\n%s\nwant\n%s", got, want)
	}
}
