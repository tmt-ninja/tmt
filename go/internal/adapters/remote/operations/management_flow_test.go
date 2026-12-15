package operations

import (
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func (b *browser) original(id string, want map[string]any) {
	b.t.Helper()
	if got := b.request("management.operation", object_("operationId", id)); !equalJSON(b.t, got, want) {
		b.t.Fatalf("original %v, want %v", got, want)
	}
}

func (b *browser) lost(op string, in map[string]any) {
	b.t.Helper()
	b.seq++
	wire := b.wire(b.sid, b.seq, "remote."+op, encode(b.t, in))
	wire["id"] = in["operationId"]
	b.resign(wire)
	transport := session.NewMessageService(b.sessions, 65536, b.app)
	if reply, err := transport.Append(b.t.Context(), b.requestOrigin(), encode(b.t, wire)); err == nil || len(reply) != 0 {
		b.t.Fatalf("unexpected publication %s, %v", reply, err)
	}
}

func page(limit int) map[string]any { return object_("cursor", nil, "limit", limit) }
func TestBrowserSettingsAndSelfRenameNeverReachHeldWork(t *testing.T) {
	b := managed(t, false)
	if view := b.request("settings.show", object_()); path(view, "capabilities", "settingsWrite") != false || view["readOnlyReason"] != "local_cli_required" {
		t.Fatal(view)
	}
	b.designate()
	for _, capValue := range []any{"18446744073709551615", nil} {
		id := remoteprotocol.NewID()
		got := b.request("settings.set", object_("operationId", id, "setting", "sessions-per-device", "value", capValue))
		if got["state"] != "committed" || path(got, "result", "settings", "sessionsPerDevice") != capValue {
			t.Fatal(got)
		}
		if read := b.request("settings.show", object_()); path(read, "settings", "sessionsPerDevice") != capValue {
			t.Fatal(read)
		}
		b.original(id, got)
	}
	id := remoteprotocol.NewID()
	got := b.request("devices.rename", object_("operationId", id, "clientId", b.grant.ClientID, "name", "New name"))
	if got["sessionEnded"] != false || path(got, "result", "device", "name") != "New name" || path(got, "result", "device", "revision") != float64(1) {
		t.Fatal(got)
	}
	b.original(id, got)
	if b.count("SELECT count(*) FROM operations") != 0 {
		t.Fatal("managed as agent work")
	}
}

func TestSelfRevocationProvesCommitAndEndsAdmission(t *testing.T) {
	b := managed(t, true)
	id := remoteprotocol.NewID()
	got := b.request("devices.revoke", object_("operationId", id, "clientId", b.grant.ClientID))
	if got["state"] != "committed" || got["sessionEnded"] != true || path(got, "result", "device", "revoked") != true {
		t.Fatal(got)
	}
	wire := b.wire(b.sid, 2, "remote.management.operation", encode(t, object_("operationId", id)))
	if permit, _ := b.sessions.Admit(t.Context(), session.Append, b.requestOrigin(), encode(t, wire), 65536); permit != nil {
		permit.Release()
		t.Fatal("read after revoke")
	}
	open := b.wire("new", 0, "session.open", encode(t, object_("clientNonce", "12345678901234567890123456789012")))
	proof, ok := b.sessions.Open(t.Context(), b.requestOrigin(), encode(t, open))
	if !ok || proof.Cookie != "" {
		t.Fatal("expected signed refusal without a cookie")
	}
	reply := b.reply(proof.Response)
	if reply["sessionId"] != "new" || reply["sequence"] != "1" || path(b.verifyReply(reply, open), "error", "code") != "REMOTE_DEVICE_REVOKED" {
		t.Fatal(reply)
	}
	if permit, _ := b.sessions.Admit(t.Context(), session.Append, b.requestOrigin(), encode(t, wire), 65536); permit != nil {
		permit.Release()
		t.Fatal("revocation proof opened a session")
	}
}

func TestSelfTalkEndsOnlyOnChangeAndRecoversOriginal(t *testing.T) {
	b := managed(t, false)
	id := remoteprotocol.NewID()
	in := object_("operationId", id, "clientId", b.grant.ClientID, "enabled", false)
	b.deny("devices.talk", in, "REMOTE_MANAGEMENT_READ_ONLY")
	b.designate()
	got := b.request("devices.talk", in)
	if got["sessionEnded"] != true || path(got, "result", "device", "talkEnabled") != false || path(got, "result", "device", "revision") != float64(2) {
		t.Fatal(got)
	}
	b.sid = b.open()
	b.seq = 0
	b.original(id, got)
	in["operationId"] = remoteprotocol.NewID()
	if repeat := b.request("devices.talk", in); repeat["sessionEnded"] != false || path(repeat, "result", "device", "revision") != float64(2) {
		t.Fatal(repeat)
	}
	in["operationId"] = remoteprotocol.NewID()
	in["enabled"] = true
	if on := b.request("devices.talk", in); on["sessionEnded"] != true || path(on, "result", "device", "talkEnabled") != true {
		t.Fatal(on)
	}
	b.sid = b.open()
	b.seq = 0
	b.original(id, got)
}

func TestTwoKeysOnOneOriginCannotShareDesignation(t *testing.T) {
	b := managed(t, true)
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	other := *b.ownerDoor
	other.key = key
	other.grant.PublicKey = [32]byte(pub)
	other.grant.ClientID = remoteprotocol.NewID()
	if _, err := b.store.CommitGrant(t.Context(), other.grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	second := browser{&other, b.app, other.open(), 0}
	id := remoteprotocol.NewID()
	in := object_("operationId", id, "setting", "open", "value", false)
	forged := *b.ownerDoor
	forged.key = key
	impostor := browser{&forged, b.app, b.sid, 0}
	impostor.lost("settings.set", in)
	second.deny("settings.set", in, "REMOTE_MANAGEMENT_READ_ONLY")
	if view := second.request("settings.show", object_()); path(view, "capabilities", "devicesWrite") != false {
		t.Fatal(view)
	}
	if list := second.request("devices.list", page(50))["devices"].([]any); len(list) != 1 || list[0].(map[string]any)["clientId"] != other.grant.ClientID {
		t.Fatal(list)
	}
	cursor := b.request("devices.list", page(1))["nextCursor"]
	if cursor == nil {
		t.Fatal("missing cursor")
	}
	second.deny("devices.list", object_("limit", 1, "cursor", cursor), "REMOTE_INPUT_INVALID")
	if got := b.request("settings.set", in); got["state"] != "committed" {
		t.Fatal(got)
	}
	second.deny("management.operation", object_("operationId", id), "REMOTE_MANAGEMENT_UNAVAILABLE")
}

func TestSettingsPublicationLossAndMalformedProjection(t *testing.T) {
	b := managed(t, true)
	id := remoteprotocol.NewID()
	file := filepath.Join(b.root, "remote", "settings.json")
	if err := os.WriteFile(file, []byte(`{"sessionsPerDevice":2,"open":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	view := b.request("settings.show", object_())
	if path(view, "settings", "warning") == nil || path(view, "settings", "sessionsPerDevice") != nil || path(view, "settings", "source") != "default" {
		t.Fatal(view)
	}
	b.oracle("CREATE TRIGGER lost BEFORE UPDATE OF next_server_sequence ON sessions WHEN EXISTS(SELECT 1 FROM management_receipts WHERE outcome LIKE '%committed%') BEGIN SELECT RAISE(ABORT,'lost'); END")
	b.lost("settings.set", object_("operationId", id, "setting", "open", "value", false))
	b.oracle("DROP TRIGGER lost")
	if got := b.request("management.operation", object_("operationId", id)); got["state"] != "committed" || remotestore.ReadSettingsOrDefault(b.root).Open() {
		t.Fatal(got)
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if got := b.request("name.set", object_("operationId", remoteprotocol.NewID(), "remoteId", b.id, "name", "Unsafe")); got["reason"] != "REMOTE_SETTINGS_UNAVAILABLE" {
		t.Fatal(got)
	}
}

func TestSignedBulkRemovalRechecksPreviewAndRetainsTombstones(t *testing.T) {
	b := managed(t, true)
	for range 60 {
		b.pair()
	}
	preview := b.request("devices.remove-others.preview", object_())
	if preview["count"] != float64(60) {
		t.Fatal(preview)
	}
	first := b.request("devices.list", page(50))
	rows := first["devices"].([]any)
	if len(rows) != 50 || first["nextCursor"] == nil {
		t.Fatal(len(rows))
	}
	for _, key := range []string{"agents", "scopes", "publicKey", "origin"} {
		if _, ok := rows[0].(map[string]any)[key]; ok {
			t.Fatal(key)
		}
	}
	b.pair()
	remove := func(fp any) map[string]any {
		return b.request("devices.remove-others", object_("operationId", remoteprotocol.NewID(), "fingerprint", fp))
	}
	if got := remove(preview["fingerprint"]); got["reason"] != "REMOTE_DEVICE_LIST_CHANGED" {
		t.Fatal(got)
	}
	fp := b.request("devices.remove-others.preview", object_())["fingerprint"]
	b.oracle("CREATE TRIGGER fail_target BEFORE UPDATE OF disabled ON grants WHEN (SELECT count(*) FROM grants WHERE disabled=1)>2 BEGIN SELECT RAISE(ABORT,'blocked');END")
	if got := remove(fp); got["state"] != "unknown" || b.count("SELECT count(*) FROM grants WHERE disabled=1") != 0 {
		t.Fatal(got)
	}
	b.oracle("DROP TRIGGER fail_target")
	got := remove(fp)
	if path(got, "result", "removed") != float64(61) || got["sessionEnded"] != false || b.count("SELECT count(*) FROM grants WHERE disabled=1") != 61 {
		t.Fatal(got)
	}
	b.original(got["operationId"].(string), got)
	list := b.request("devices.list", page(1))
	if len(list["devices"].([]any)) != 1 || list["nextCursor"] != nil {
		t.Fatal(list)
	}
}

func TestSignedRosterMachinesAndPersonalRename(t *testing.T) {
	b := managed(t, false)
	g := b.pair()
	list := b.request("members.list", page(10))
	if list["administrator"] != false || len(list["members"].([]any)) != 1 {
		t.Fatal(list)
	}
	in := page(10)
	in["memberId"] = b.grant.ClientID
	row := b.request("members.machines", in)["machines"].([]any)[0].(map[string]any)
	if row["liveSessionCount"] != float64(1) || row["lastActivityAtMs"] == nil || row["thisBrowser"] != true {
		t.Fatal(row)
	}
	id := remoteprotocol.NewID()
	rename := object_("operationId", id, "remoteId", b.id, "memberId", b.grant.ClientID, "memberRevision", 1, "name", "Person")
	got := b.request("members.rename", rename)
	if path(got, "result", "member", "displayName") != "Person" || got["sessionEnded"] != false {
		t.Fatal(got)
	}
	b.original(id, got)
	b.designate()
	if got := b.request("name.set", object_("operationId", remoteprotocol.NewID(), "remoteId", b.id, "name", "Shared Remote")); path(got, "result", "remote", "displayName") != "Shared Remote" {
		t.Fatal(got)
	}
	rename["operationId"] = remoteprotocol.NewID()
	rename["memberId"] = g.ClientID
	if got := b.request("members.rename", rename); path(got, "result", "member", "role") != "user" {
		t.Fatal(got)
	}
	list = b.request("members.list", page(10))
	if list["administrator"] != true || list["displayName"] != "Shared Remote" || len(list["members"].([]any)) != 2 {
		t.Fatal(list)
	}
	if b.count("SELECT count(*) FROM members WHERE role='owner'") != 1 {
		t.Fatal("promoted member")
	}
}

func TestSignedMemberSendingAndRevokeShareOriginalJournal(t *testing.T) {
	b := managed(t, true)
	g := b.pair()
	summary := b.request("members.summary", object_())
	if len(summary) != 3 || summary["memberCount"] != float64(2) || summary["lastActiveAtMs"] == nil {
		t.Fatal(summary)
	}
	replay := b.append(b.app, b.wire(b.sid, b.seq, "remote.members.summary", encode(t, object_())))
	if path(replay, "error", "code") != "REMOTE_REPLAY" || b.count("SELECT count(*) FROM management_receipts") != 0 {
		t.Fatal(replay)
	}
	id := remoteprotocol.NewID()
	in := object_("operationId", id, "memberId", g.ClientID, "memberRevision", 1, "remoteId", b.id, "enabled", false)
	off := b.request("members.sending", in)
	if path(off, "result", "member", "sendingEnabled") != false || off["sessionEnded"] != false {
		t.Fatal(off)
	}
	delete(in, "enabled")
	in["memberRevision"] = 2
	in["operationId"] = remoteprotocol.NewID()
	removed := b.request("members.revoke", in)
	if path(removed, "result", "member", "revokedAtMs") == nil || b.count("SELECT count(*) FROM grants WHERE disabled=1") != 1 {
		t.Fatal(removed)
	}
	b.original(id, off)
	b.original(in["operationId"].(string), removed)
}

func TestDeviceReplayAndWakeAfterCommit(t *testing.T) {
	b := managed(t, true)
	d := b.app.management.(*Devices)
	retry := time.Second
	for _, want := range []int{1, 2, 4, 8, 16, 30, 30} {
		if got := replayDelay(false, &retry); got != time.Duration(want)*time.Second {
			t.Fatal(got)
		}
	}
	if replayDelay(true, &retry) != 5*time.Second || retry != time.Second {
		t.Fatal(retry)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var seen []map[string]any
	d.RunEvents(ctx, func(_ context.Context, event map[string]any) bool {
		seen = append(seen, event)
		if len(seen) == 1 {
			got := b.request("devices.revoke", object_("operationId", remoteprotocol.NewID(), "clientId", b.grant.ClientID))
			if got["state"] != "committed" {
				t.Fatal(got)
			}
			return false
		}
		cancel()
		return true
	})
	if len(seen) != 2 || seen[0]["name"] != b.grant.Name || !equalJSON(t, seen[1], object_("type", "device.revoked", "deviceId", b.grant.ClientID, "grantRevision", 2)) {
		t.Fatal(seen)
	}
}

func TestReplacementPairingWakesMissedRevocationReplay(t *testing.T) {
	b := managed(t, false)
	d := b.app.management.(*Devices)
	target, err := b.store.ResolveMachine(t.Context(), b.grant.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Terminal(t.Context(), func(s *remotestore.Store) (remotestore.Change, error) {
		return s.TerminalMachine(t.Context(), target, "remove", "", "")
	}); err != nil {
		t.Fatal(err)
	}
	// Consume the removal wake. The first sweep below finds Colab offline.
	select {
	case <-d.wake:
	default:
		t.Fatal("removal did not wake the worker")
	}
	fresh := b.grant
	fresh.ClientID, fresh.Name = remoteprotocol.NewID(), "Replacement"
	copy(fresh.PublicKey[:], fresh.ClientID)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var missed bool
	seen := map[string]map[string]any{}
	d.RunEvents(ctx, func(ctx context.Context, event map[string]any) bool {
		if !missed {
			missed = true
			if event["type"] != "device.revoked" || event["deviceId"] != b.grant.ClientID {
				t.Fatal(event)
			}
			if _, err := d.CommitGrant(ctx, fresh, remoteprotocol.NewID(), [32]byte{}); err != nil {
				t.Fatal(err)
			}
			// The pending wake must interrupt backoff even if it arrives
			// before the worker has finished the failed delivery.
			if len(d.wake) != 1 {
				t.Fatal("replacement left the old revocation waiting for retry")
			}
			return false
		}
		seen[event["deviceId"].(string)] = event
		if len(seen) == 2 {
			cancel()
		}
		return true
	})
	if !equalJSON(t, seen[b.grant.ClientID], object_("type", "device.revoked", "deviceId", b.grant.ClientID, "grantRevision", 2)) ||
		!equalJSON(t, seen[fresh.ClientID], object_("type", "device.renamed", "deviceId", fresh.ClientID, "grantRevision", 1, "name", fresh.Name)) {
		t.Fatal(seen)
	}
	if _, err := d.CommitGrant(t.Context(), fresh, remoteprotocol.NewID(), [32]byte{}); err == nil || len(d.wake) != 0 {
		t.Fatal("duplicate pairing produced a new wake")
	}
}

func TestTerminalAdmissionAndOfflineViews(t *testing.T) {
	b := managed(t, false)
	d := b.app.management.(*Devices)
	local := NewDevices(nil, b.store)
	in := remotestore.ManagementInput{Operation: "remote.members.machines", MemberTarget: remotestore.MemberTarget{MemberID: b.grant.ClientID}, Limit: 1}
	got, err := local.LocalRead(t.Context(), in)
	if err != nil || got["machines"].([]map[string]any)[0]["liveSessionCount"] != nil {
		t.Fatal(got, err)
	}
	if _, err := local.LocalRead(t.Context(), remotestore.ManagementInput{Operation: "remote.members.summary"}); err == nil {
		t.Fatal("local summary admitted")
	}
	target, err := b.store.ResolveMachine(t.Context(), b.grant.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(s *remotestore.Store) (remotestore.Change, error) {
		return s.TerminalMachine(t.Context(), target, "rename", "Tablet", "")
	}
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.Terminal(expired, apply); err == nil {
		t.Fatal("expired admission")
	}
	if b.count("SELECT count(*) FROM grants WHERE name='Tablet'") != 0 {
		t.Fatal("late writer")
	}
	result, err := d.Terminal(t.Context(), apply)
	if err != nil || path(result, "machine", "name") != "Tablet" || result["changed"] != true {
		t.Fatal(result, err)
	}
	if got := b.request("devices.list", page(1)); got["devices"].([]any)[0].(map[string]any)["name"] != "Tablet" {
		t.Fatal(got)
	}
}
