package session

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Native tests/admission.rs signatures_cover_the_canonical_framing_whatever_the_wire_encoding.
func TestSignaturesCoverTheCanonicalFramingWhateverTheWireEncoding(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	wire := door.wire(session, "1", "capabilities", []byte("{}"))
	canonical := encode(t, wire)
	// Reordered members, whitespace and escaped string bytes decode to the
	// same fields.
	keys := make([]string, 0, len(wire))
	for key := range wire {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	slices.Reverse(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, `"`+key+`" :`+"\n"+string(encode(t, wire[key])))
	}
	reordered := strings.ReplaceAll("{ "+strings.Join(parts, " ,\t")+" }", `"capabilities"`, `"\u0063apabilities"`)
	if reordered == string(canonical) {
		t.Fatal("the reordered text equals the canonical text")
	}
	message, ok := remoteprotocol.DecodeSignedMessage([]byte(reordered), 1024)
	want, err := fixtureEnvelope(wire).CanonicalBytes()
	if !ok || err != nil || !bytes.Equal(message.SigningBytes(), want) {
		t.Fatalf("signing bytes of the reordered wire differ: %t %v", ok, err)
	}
	door.admitOnce(mustDecode(t, reordered))
	// A signature over the wire text itself, rather than the framing, is refused.
	raw := door.wire(session, "2", "capabilities", []byte("{}"))
	raw["signature"] = remoteprotocol.EncodeBase64URL(ed25519.Sign(door.key, encode(t, raw)))
	if !door.unauthenticated(door.admit(raw)) {
		t.Fatal("a signature over the wire text was admitted")
	}
}

func mustDecode(t *testing.T, text string) map[string]any {
	t.Helper()
	var wire map[string]any
	if err := json.Unmarshal([]byte(text), &wire); err != nil {
		t.Fatal(err)
	}
	return wire
}

// Native tests/admission.rs closed_transport_consumes_once_and_machine_responses_increase.
func TestClosedTransportConsumesOnceAndMachineResponsesIncrease(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	transport := NewMessageService(door.sessions, 1024, nil)
	send := func(wire map[string]any) map[string]any {
		response, err := transport.Append(t.Context(), nil, encode(t, wire))
		if err != nil {
			t.Fatal(err)
		}
		return door.reply(response)
	}
	first := door.wire(session, "1", "capabilities", []byte("{}"))
	for index, want := range []struct{ sequence, code string }{{"2", "REMOTE_CLOSED"}, {"3", "REMOTE_REPLAY"}} {
		reply := send(first)
		payload := door.verifyReply(reply, first)
		if reply["sequence"] != want.sequence || payload["error"].(map[string]any)["code"] != want.code {
			t.Fatalf("exchange %d = %v %v", index, reply["sequence"], payload)
		}
	}
	next := door.wire(session, "2", "agents.list", []byte("{}"))
	reply := send(next)
	if reply["sequence"] != "4" || door.verifyReply(reply, next)["error"].(map[string]any)["code"] != "REMOTE_CLOSED" {
		t.Fatalf("next exchange = %v", reply)
	}
	if _, err := os.Stat(filepath.Join(door.root, "tmt.db")); !os.IsNotExist(err) {
		t.Fatalf("admission created core state: %v", err)
	}
	if _, err := transport.Append(t.Context(), nil, []byte("not a signed envelope")); err != ErrClosed {
		t.Fatalf("unsigned body = %v; want closed", err)
	}
}

// Native tests/admission.rs bad_signature_audience_time_and_origin_do_not_spend_sequence.
func TestBadSignatureAudienceTimeAndOriginDoNotSpendSequence(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	good := door.wire(session, "1", "capabilities", []byte("{}"))
	for _, field := range []string{"signature", "payload", "machineId", "windowId", "origin", "timestampMs"} {
		wire := map[string]any{}
		for key, value := range good {
			wire[key] = value
		}
		switch field {
		case "signature":
			wire[field] = remoteprotocol.EncodeBase64URL(make([]byte, 64))
		case "payload":
			wire[field] = remoteprotocol.EncodeBase64URL([]byte("{ }"))
		case "origin":
			wire[field] = testDoor
		case "timestampMs":
			wire[field] = 1
		default:
			wire[field] = remoteprotocol.NewID()
		}
		if field != "signature" && field != "payload" {
			door.resign(wire)
		}
		if !door.unauthenticated(door.admit(wire)) {
			t.Fatalf("changed %s was not refused unanswered", field)
		}
	}
	evil := "https://evil.example"
	if !door.unauthenticated(door.sessions.Admit(t.Context(), Append, &evil, encode(t, good), 1024)) {
		t.Fatal("a cli message with a request Origin was admitted")
	}
	door.admitOnce(good)
}

// Native tests/admission.rs single_in_flight_and_out_of_order_refuse_without_spending_next.
func TestSingleInFlightAndOutOfOrderRefuseWithoutSpendingNext(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	if code := door.signedCode(door.admit(door.wire(session, "2", "capabilities", []byte("{}")))); code != "REMOTE_REPLAY" {
		t.Fatalf("out of order = %q", code)
	}
	first := door.admitted(door.wire(session, "1", "capabilities", []byte("{}")))
	next := door.wire(session, "2", "capabilities", []byte("{}"))
	if code := door.signedCode(door.admit(next)); code != "REMOTE_REPLAY" {
		t.Fatalf("second in flight = %q", code)
	}
	if err := first.Revalidate(t.Context()); err != nil {
		t.Fatal(err)
	}
	first.Release()
	door.admitOnce(next)
}

// Native tests/admission.rs concurrent_sessions_keep_authority_until_device_revocation.
func TestConcurrentSessionsKeepAuthorityUntilDeviceRevocation(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	old := door.open()
	permit := door.admitted(door.wire(old, "1", "capabilities", []byte("{}")))
	fresh := door.open()
	if err := permit.Revalidate(t.Context()); err != nil {
		t.Fatal(err)
	}
	permit.Release()
	door.admitOnce(door.wire(old, "2", "capabilities", []byte("{}")))
	permit = door.admitted(door.wire(fresh, "1", "capabilities", []byte("{}")))
	// Revocation disables the grant and advances its revision.
	door.oracle("UPDATE grants SET disabled=1, revision=revision+1 WHERE client_id=?1", door.grant.ClientID)
	if code := remoteCode(permit.Revalidate(t.Context())); code != "REMOTE_CLOSED" {
		t.Fatalf("revalidate after revocation = %q", code)
	}
	if !door.unauthenticated(door.admit(door.wire(fresh, "2", "capabilities", []byte("{}")))) {
		t.Fatal("a revoked device was answered")
	}
}

// Native tests/admission.rs concurrent_duplicate_has_one_admission_winner.
func TestConcurrentDuplicateHasOneAdmissionWinner(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	body := encode(t, door.wire(session, "1", "capabilities", []byte("{}")))
	var ready, finished, done sync.WaitGroup
	ready.Add(1)
	finished.Add(2)
	done.Add(2)
	accepted := make([]bool, 2)
	for worker := range 2 {
		go func() {
			defer done.Done()
			ready.Wait()
			permit, _ := door.sessions.Admit(t.Context(), Append, nil, body, 1024)
			accepted[worker] = permit != nil
			finished.Done()
			finished.Wait()
			if permit != nil {
				permit.Release()
			}
		}()
	}
	ready.Done()
	done.Wait()
	if accepted[0] == accepted[1] {
		t.Fatalf("admissions = %v; want exactly one", accepted)
	}
	if code := door.signedCode(door.admit(door.wire(session, "1", "capabilities", []byte("{}")))); code != "REMOTE_REPLAY" {
		t.Fatalf("the spent sequence = %q", code)
	}
}

// Native tests/admission.rs unsupported_operations_and_route_mismatch_leave_client_sequence_unchanged.
func TestUnsupportedOperationsAndRouteMismatchLeaveClientSequenceUnchanged(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	if code := door.signedCode(door.admit(door.wire(session, "1", "run", []byte("{}")))); code != "REMOTE_INPUT_INVALID" {
		t.Fatalf("unsupported operation = %q", code)
	}
	good := door.wire(session, "1", "capabilities", []byte("{}"))
	if code := door.signedCode(door.sessions.Admit(t.Context(), Subscribe, nil, encode(t, good), 1024)); code != "REMOTE_INPUT_INVALID" {
		t.Fatalf("route mismatch = %q", code)
	}
	door.admitOnce(good)
}

// Native tests/admission.rs removed_or_empty_scopes_refuse_without_spending_sequence.
func TestRemovedOrEmptyScopesRefuseWithoutSpendingSequence(t *testing.T) {
	narrowed := slices.DeleteFunc(slices.Clone(supportedScopes), func(scope string) bool { return scope == "agents.read" })
	for _, scopes := range [][]string{narrowed, {}} {
		door := newOwnerDoor(t, doorOptions{scopes: scopes})
		session := door.open()
		if code := door.signedCode(door.admit(door.wire(session, "1", "agents.list", []byte("{}")))); code != "REMOTE_SCOPE_DENIED" {
			t.Fatalf("scopes %v: agents.list = %q", scopes, code)
		}
		door.admitOnce(door.wire(session, "1", "capabilities", []byte("{}")))
	}
}

// A device without talk is told which scope it lacks and where to grant it.
func TestMissingTalkNamesTheScopeAndTheSettingsPage(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{scopes: []string{"status.read"}})
	session := door.open()
	request := door.wire(session, "1", "dispatch.show", []byte("{}"))
	_, refusal := door.admit(request)
	if refusal == nil || refusal.Signed == nil {
		t.Fatal("missing talk was not a signed refusal")
	}
	payload := door.verifyReply(door.reply(refusal.Signed), request)
	want := map[string]any{"code": "REMOTE_SCOPE_DENIED", "message": "Device scope does not admit this operation.",
		"scope": "talk", "settingsUrl": testDoor + "/remote/settings"}
	if got := payload["error"].(map[string]any); !equalJSON(t, got, want) {
		t.Fatalf("missing talk = %v", got)
	}
}

func equalJSON(t *testing.T, a, b any) bool {
	return bytes.Equal(encode(t, a), encode(t, b))
}

// Native tests/admission.rs several_sessions_have_independent_sequences_and_signature_bound_replay.
func TestSeveralSessionsHaveIndependentSequencesAndSignatureBoundReplay(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	sessions := []string{door.open(), door.open(), door.open()}
	for _, session := range sessions {
		permit := door.admitted(door.wire(session, "1", "capabilities", []byte("{}")))
		if err := permit.Revalidate(t.Context()); err != nil {
			t.Fatal(err)
		}
		permit.Release()
	}
	signed := door.wire(sessions[0], "2", "capabilities", []byte("{}"))
	replay := map[string]any{}
	for key, value := range signed {
		replay[key] = value
	}
	replay["sessionId"] = sessions[1]
	if !door.unauthenticated(door.admit(replay)) {
		t.Fatal("a signature moved to another session was admitted")
	}
	door.admitOnce(signed)
	for _, session := range sessions[1:] {
		request := door.wire(session, "2", "capabilities", []byte("{}"))
		permit := door.admitted(request)
		response, err := permit.Response(t.Context(), map[string]bool{"ok": true})
		if err != nil {
			t.Fatal(err)
		}
		reply := door.reply(response)
		if reply["sequence"] != "2" {
			t.Fatalf("response sequence = %v", reply["sequence"])
		}
		door.verifyReply(reply, request)
		permit.Release()
	}
	door.sessions.Shutdown(t.Context())
	for _, session := range sessions {
		if permit, _ := door.admit(door.wire(session, "3", "capabilities", []byte("{}"))); permit != nil {
			permit.Release()
			t.Fatal("a stopped door admitted a message")
		}
	}
}

// Native tests/admission.rs explicit_off_is_unlimited_and_setting_changes_apply_at_the_next_open.
func TestExplicitOffIsUnlimitedAndSettingChangesApplyAtTheNextOpen(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	setLimit(t, door.root, nil)
	sessions := make([]string, 10)
	for index := range sessions {
		sessions[index] = door.open()
		door.admitOnce(door.wire(sessions[index], "1", "capabilities", []byte("{}")))
	}
	setLimit(t, door.root, intPointer(2))
	// Touch one session so it survives a lower limit independently of
	// creation order.
	door.clock.Advance(time.Millisecond)
	door.admitOnce(door.wire(sessions[0], "2", "capabilities", []byte("{}")))
	fresh := door.open()
	door.admitOnce(door.wire(sessions[0], "3", "capabilities", []byte("{}")))
	door.admitOnce(door.wire(fresh, "1", "capabilities", []byte("{}")))
	for _, session := range sessions[1:] {
		if code := door.signedCode(door.admit(door.wire(session, "2", "capabilities", []byte("{}")))); code != "REMOTE_SESSION_EVICTED" {
			t.Fatalf("evicted session = %q", code)
		}
	}
	setLimit(t, door.root, nil)
	another := door.open()
	door.admitOnce(door.wire(another, "1", "capabilities", []byte("{}")))
	door.admitOnce(door.wire(fresh, "2", "capabilities", []byte("{}")))
}

// Native tests/admission.rs unattached_timeout_is_proactive_per_session_and_reopenable.
func TestUnattachedTimeoutIsProactivePerSessionAndReopenable(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	first := door.open()
	door.clock.Advance(30 * time.Second)
	second := door.open()
	door.clock.Advance(31 * time.Second)
	if err := door.sessions.Maintain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if code := door.signedCode(door.admit(door.wire(first, "1", "capabilities", []byte("{}")))); code != "REMOTE_SESSION_ENDED" {
		t.Fatalf("unattached session after the grace = %q", code)
	}
	door.admitOnce(door.wire(second, "1", "capabilities", []byte("{}")))
	reopened := door.open()
	door.admitOnce(door.wire(reopened, "1", "capabilities", []byte("{}")))
}

// Native tests/admission.rs revision_change_and_expiry_end_all_sessions_without_waiting_for_requests.
func TestRevisionChangeAndExpiryEndAllSessionsWithoutWaitingForRequests(t *testing.T) {
	for _, expire := range []bool{false, true} {
		door := newOwnerDoor(t, doorOptions{})
		first, second := door.open(), door.open()
		permits := []*Permit{
			door.admitted(door.wire(first, "1", "capabilities", []byte("{}"))),
			door.admitted(door.wire(second, "1", "capabilities", []byte("{}"))),
		}
		want := "REMOTE_GRANT_CHANGED"
		if expire {
			door.oracle("UPDATE grants SET expires_at_ms=1")
			want = "REMOTE_CLOSED"
		} else {
			// Withdrawing talk advances the revision and nothing else.
			door.oracle("UPDATE grants SET scopes=?2, revision=revision+1 WHERE client_id=?1",
				door.grant.ClientID, "agents.read check.read results.read status.read")
		}
		door.clock.Advance(time.Second)
		if err := door.sessions.Maintain(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, permit := range permits {
			if code := remoteCode(permit.Revalidate(t.Context())); code != want {
				t.Fatalf("expire=%t: revalidate = %q; want %q", expire, code, want)
			}
		}
	}
}

// Native tests/admission.rs damaged_or_unreadable_settings_use_the_unlimited_default.
func TestDamagedOrUnreadableSettingsUseTheUnlimitedDefault(t *testing.T) {
	for _, damage := range []string{"broken_json", "invalid_field", "oversized", "directory"} {
		door := newOwnerDoor(t, doorOptions{})
		setLimit(t, door.root, intPointer(1))
		first := door.open()
		path := filepath.Join(door.root, "remote", "settings.json")
		var err error
		switch damage {
		case "broken_json":
			err = os.WriteFile(path, []byte("{"), 0600)
		case "invalid_field":
			err = os.WriteFile(path, []byte(`{"open":"invalid","sessionsPerDevice":1}`), 0600)
		case "oversized":
			err = os.WriteFile(path, bytes.Repeat([]byte(" "), 4097), 0600)
		case "directory":
			if err = os.Remove(path); err == nil {
				err = os.Mkdir(path, 0700)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		if settings := remotestore.ReadSettingsOrDefault(door.root); !settings.Malformed || settings.SessionsPerDevice() != nil {
			t.Fatalf("%s: settings = %+v", damage, settings)
		}
		second, third := door.open(), door.open()
		for _, session := range []string{first, second, third} {
			door.admitOnce(door.wire(session, "1", "capabilities", []byte("{}")))
		}
	}
}

// Native tests/admission.rs maintenance_scans_storage_at_most_once_a_second.
func TestMaintenanceScansStorageAtMostOnceASecond(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	first := door.open()
	// The next real grant scan must fail; skipped ticks must not touch it.
	door.oracle("ALTER TABLE grants RENAME TO unavailable_grants")
	for range 9 {
		door.clock.Advance(100 * time.Millisecond)
		if err := door.sessions.Maintain(t.Context()); err != nil {
			t.Fatalf("a throttled pass read storage: %v", err)
		}
	}
	door.clock.Advance(100 * time.Millisecond)
	if code := remoteCode(door.sessions.Maintain(t.Context())); code != "REMOTE_STATE_UNAVAILABLE" {
		t.Fatalf("the due pass = %q", code)
	}
	door.oracle("ALTER TABLE unavailable_grants RENAME TO grants")
	door.clock.Advance(time.Second)
	if err := door.sessions.Maintain(t.Context()); err != nil {
		t.Fatal(err)
	}
	door.admitOnce(door.wire(first, "1", "capabilities", []byte("{}")))
}

// Native tests/admission.rs requests_check_expiry_between_maintenance_scans.
func TestRequestsCheckExpiryBetweenMaintenanceScans(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	first := door.open()
	door.clock.Advance(59900 * time.Millisecond)
	if err := door.sessions.Maintain(t.Context()); err != nil {
		t.Fatal(err)
	}
	door.clock.Advance(100 * time.Millisecond)
	// Throttled, but the request must still refuse.
	if err := door.sessions.Maintain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if code := door.signedCode(door.admit(door.wire(first, "1", "capabilities", []byte("{}")))); code != "REMOTE_SESSION_ENDED" {
		t.Fatalf("expired between scans = %q", code)
	}
}

// Native tests/admission.rs explicit_session_limits_preserve_eviction_and_report_the_active_limit.
func TestExplicitSessionLimitsPreserveEvictionAndReportTheActiveLimit(t *testing.T) {
	for _, limit := range []int{8, 2} {
		door := newOwnerDoor(t, doorOptions{})
		setLimit(t, door.root, &limit)
		sessions := make([]string, limit+1)
		for index := range sessions {
			door.clock.Advance(time.Millisecond)
			sessions[index] = door.open()
		}
		setLimit(t, door.root, nil)
		request := door.wire(sessions[0], "1", "capabilities", []byte("{}"))
		_, refusal := door.admit(request)
		if refusal == nil || refusal.Signed == nil {
			t.Fatal("the evicted session was not a signed refusal")
		}
		payload := door.verifyReply(door.reply(refusal.Signed), request)["error"].(map[string]any)
		if payload["code"] != "REMOTE_SESSION_EVICTED" || payload["limit"] != float64(limit) || payload["settingsUrl"] != nil {
			t.Fatalf("limit %d: eviction = %v", limit, payload)
		}
		for _, session := range sessions[1:] {
			door.admitOnce(door.wire(session, "1", "capabilities", []byte("{}")))
		}
	}
}
