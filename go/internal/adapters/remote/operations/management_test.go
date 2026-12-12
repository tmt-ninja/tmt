package operations

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type browser struct {
	*ownerDoor
	app *Operations
	sid string
	seq int
}

func managed(t *testing.T, admin bool) *browser {
	d := newOwnerDoor(t, doorOptions{kind: "browser", mode: "hold"})
	b := &browser{ownerDoor: d, app: New(nil, nil, 65536, NewDevices(d.sessions, nil)), sid: d.open()}
	if admin {
		b.designate()
	}
	return b
}

func (b *browser) designate() {
	b.t.Helper()
	if _, err := b.store.Designate(b.t.Context(), b.grant.ClientID, testDoor); err != nil {
		b.t.Fatal(err)
	}
}

func (b *browser) request(op string, input map[string]any) map[string]any {
	b.t.Helper()
	b.seq++
	wire := b.wire(b.sid, b.seq, "remote."+op, encode(b.t, input))
	if id, ok := input["operationId"].(string); ok && op != "management.operation" {
		wire["id"] = id
		b.resign(wire)
	}
	return b.append(b.app, wire)
}

func (b *browser) pair() remoteprotocol.Grant {
	b.t.Helper()
	g := b.grant
	g.ClientID = remoteprotocol.NewID()
	copy(g.PublicKey[:], g.ClientID)
	if _, err := b.store.CommitGrant(b.t.Context(), g, remoteprotocol.NewID(), [32]byte{}); err != nil {
		b.t.Fatal(err)
	}
	return g
}

func (b *browser) deny(op string, in map[string]any, code string) {
	b.t.Helper()
	before := b.count("SELECT count(*) FROM management_receipts")
	got := b.request(op, in)
	if path(got, "error", "code") != code || b.count("SELECT count(*) FROM management_receipts") != before {
		b.t.Fatalf("%s: %v, want %s and no adoption", op, got, code)
	}
}

func TestSignedManagementRefusesBeforeAdoption(t *testing.T) {
	const invalid = "REMOTE_INPUT_INVALID"
	const owner = "REMOTE_MEMBER_OWNER_REQUIRED"
	const readOnly = "REMOTE_MANAGEMENT_READ_ONLY"
	id := remoteprotocol.NewID()
	for _, row := range []struct {
		name, op, code string
		in             map[string]any
	}{
		{"settings before designation", "settings.set", readOnly, object_("operationId", id, "setting", "open", "value", false)},
		{"nondesignated preview", "devices.remove-others.preview", readOnly, object_()},
		{"nondesignated removal", "devices.remove-others", readOnly, object_("operationId", id, "fingerprint", strings.Repeat("a", 64))},
		{"summary cannot mutate", "members.summary", invalid, object_("operationId", id)},
		{"missing cursor", "members.list", invalid, object_("limit", 1)},
		{"empty page", "members.list", invalid, object_("limit", 0, "cursor", nil)},
		{"large page", "devices.list", invalid, object_("limit", 51, "cursor", nil)},
		{"invalid cursor", "members.list", invalid, object_("limit", 1, "cursor", "broken")},
		{"unknown lookup", "management.operation", "REMOTE_MANAGEMENT_UNAVAILABLE", object_("operationId", id)},
		{"malformed fingerprint", "devices.remove-others", invalid, object_("operationId", id, "fingerprint", strings.Repeat("A", 64))},
		{"large input", "settings.show", invalid, object_("x", strings.Repeat("a", 1025))},
		{"unknown setting", "settings.set", invalid, object_("operationId", id, "setting", "remoteName", "value", "bad")},
		{"blank machine name", "devices.rename", invalid, object_("operationId", id, "clientId", id, "name", " ")},
		{"invalid id", "devices.revoke", invalid, object_("operationId", id, "clientId", "bad")},
		{"null boolean", "devices.talk", invalid, object_("operationId", id, "clientId", id, "enabled", nil)},
		{"forged role", "members.list", invalid, object_("cursor", nil, "limit", 1, "role", "owner")},
	} {
		t.Run(row.name, func(t *testing.T) { managed(t, false).deny(row.op, row.in, row.code) })
	}
	for _, value := range []any{"", "0", "01", "-1", "1.0", "1e5", "18446744073709551616", 42, true} {
		t.Run("invalid decimal "+string(encode(t, value)), func(t *testing.T) {
			managed(t, true).deny("settings.set", object_("operationId", id, "setting", "sessions-per-device", "value", value), invalid)
		})
	}
	for _, r := range []struct{ name, op, code string }{
		{"other person", "members.rename", owner}, {"self promotion", "members.sending", owner}, {"self revoke", "members.revoke", owner}, {"foreign remote", "members.rename", owner}, {"extra null", "members.rename", invalid}, {"unsafe revision", "members.rename", invalid}, {"zero revision", "members.rename", invalid}, {"other machines", "members.machines", owner}, {"remote name", "name.set", owner},
	} {
		t.Run(r.name, func(t *testing.T) {
			b := managed(t, false)
			in := object_("operationId", id, "remoteId", b.id, "memberId", b.grant.ClientID, "memberRevision", 1, "name", "Person")
			switch r.name {
			case "other person":
				in["memberId"] = b.pair().ClientID
			case "self promotion":
				delete(in, "name")
				in["enabled"] = true
			case "self revoke":
				delete(in, "name")
			case "foreign remote":
				in["remoteId"] = id
			case "extra null":
				in["enabled"] = nil
			case "unsafe revision":
				in["memberRevision"] = uint64(1) << 53
			case "zero revision":
				in["memberRevision"] = 0
			case "other machines":
				in = object_("memberId", b.pair().ClientID, "cursor", nil, "limit", 1)
			case "remote name":
				delete(in, "memberId")
				delete(in, "memberRevision")
			}
			b.deny(r.op, in, r.code)
			if b.count("SELECT count(*) FROM members WHERE revision!=1") != 0 {
				t.Fatal("partial mutation")
			}
		})
	}
}

func TestNonbrowserAgentScopesCannotReadManagement(t *testing.T) {
	for _, op := range []string{"settings.show", "members.summary", "devices.list"} {
		t.Run(op, func(t *testing.T) {
			d := newOwnerDoor(t, doorOptions{})
			b := browser{d, New(nil, nil, 65536, NewDevices(d.sessions, nil)), d.open(), 0}
			b.deny(op, object_(), "REMOTE_INPUT_INVALID")
		})
	}
}

func TestSignedOriginalRefusalStaysRefused(t *testing.T) {
	b := managed(t, false)
	id := remoteprotocol.NewID()
	in := object_("operationId", id, "remoteId", b.id, "memberId", b.grant.ClientID, "memberRevision", 2, "name", "Stale")
	got := b.request("members.rename", in)
	if got["state"] != "refused" || got["reason"] != "REMOTE_MEMBER_CONFLICT" {
		t.Fatal(got)
	}
	b.designate()
	if again := b.request("members.rename", in); !equalJSON(t, again, got) || b.count("SELECT count(*) FROM members WHERE display_name='Stale'") != 0 {
		t.Fatal(again)
	}
	in["name"] = "Different"
	b.deny("members.rename", in, "REMOTE_INTENT_CONFLICT")
	b.oracle("UPDATE management_receipts SET deadline_ms=1")
	b.deny("management.operation", object_("operationId", id), "REMOTE_MANAGEMENT_UNAVAILABLE")
	b.deny("members.rename", in, "REMOTE_INTENT_CONFLICT")
}

func TestSignedDeviceRefusedEffects(t *testing.T) {
	for _, op := range []string{"devices.rename", "devices.talk", "devices.revoke", "devices.remove-others"} {
		t.Run(op, func(t *testing.T) {
			b := managed(t, true)
			in := object_("operationId", remoteprotocol.NewID(), "clientId", remoteprotocol.NewID())
			reason := "REMOTE_DEVICE_NOT_FOUND"
			switch op {
			case "devices.rename":
				in["name"] = "New"
			case "devices.talk":
				in["enabled"] = false
			case "devices.remove-others":
				delete(in, "clientId")
				in["fingerprint"] = strings.Repeat("0", 64)
				reason = "REMOTE_DEVICE_LIST_CHANGED"
			}
			if got := b.request(op, in); got["state"] != "refused" || got["reason"] != reason {
				t.Fatal(got)
			}
		})
	}
}

func TestSignedRechecksDesignationAndScope(t *testing.T) {
	b := managed(t, true)
	other := b.pair()
	if _, err := b.store.Designate(t.Context(), other.ClientID, testDoor); err != nil {
		t.Fatal(err)
	}
	b.deny("settings.set", object_("operationId", remoteprotocol.NewID(), "setting", "open", "value", false), "REMOTE_MANAGEMENT_READ_ONLY")
	got := b.request("members.summary", object_())
	if !equalJSON(t, got, object_("memberCount", nil, "remoteId", b.id, "lastActiveAtMs", nil)) {
		t.Fatal(got)
	}
	if _, err := remotestore.ReadSettings(b.root); err != nil {
		t.Fatal(err)
	}
	if b.count("SELECT count(*) FROM device_last_use WHERE used_at_ms<=?", time.Now().UnixMilli()) != 1 {
		t.Fatal("unaccepted device recorded")
	}
}

func TestSignedWriterRollbackAndUnknownOriginal(t *testing.T) {
	for _, op := range []string{"members.rename", "members.sending", "members.revoke", "devices.revoke", "devices.talk", "devices.remove-others", "settings.set", "name.set"} {
		t.Run(op, func(t *testing.T) {
			b := managed(t, true)
			g := b.pair()
			id := remoteprotocol.NewID()
			in := object_("operationId", id)
			if strings.HasPrefix(op, "members.") {
				in["remoteId"] = b.id
				in["memberId"] = g.ClientID
				in["memberRevision"] = 1
			}
			switch op {
			case "members.rename":
				in["name"] = "Attempt"
			case "members.sending":
				in["enabled"] = false
			case "devices.revoke":
				in["clientId"] = b.grant.ClientID
			case "devices.talk":
				in["clientId"] = g.ClientID
				in["enabled"] = false
			case "devices.remove-others":
				in["fingerprint"] = b.request(op+".preview", object_())["fingerprint"]
			case "settings.set":
				in["setting"] = "open"
				in["value"] = false
			case "name.set":
				in["remoteId"] = b.id
				in["name"] = "Desk"
			}
			b.oracle("CREATE TRIGGER fail BEFORE UPDATE ON management_receipts BEGIN SELECT RAISE(ABORT,'late'); END")
			got := b.request(op, in)
			if got["state"] != "unknown" || b.count("SELECT count(*) FROM grants WHERE revision!=1 OR disabled") != 0 || b.count("SELECT count(*) FROM members WHERE display_name='Attempt' OR revoked_at_ms IS NOT NULL OR sending_enabled=0") != 0 || b.count("SELECT count(*) FROM settings_designation") != 1 {
				t.Fatal(got)
			}
			settings := remotestore.ReadSettingsOrDefault(b.root)
			name, _ := settings.RemoteName()
			if op == "settings.set" && settings.Open() || op == "name.set" && name != "Desk" {
				t.Fatal("lost file change")
			}
			b.oracle("DROP TRIGGER fail")
			if again := b.request(op, in); !equalJSON(t, again, got) {
				t.Fatal(again)
			}
		})
	}
}

func TestSignedIdentityAndBulkBounds(t *testing.T) {
	b := managed(t, true)
	id := remoteprotocol.NewID()
	in := object_("operationId", id, "clientId", b.grant.ClientID, "name", "First")
	original := b.request("devices.rename", in)
	if original["state"] != "committed" {
		t.Fatal(original)
	}
	b.oracle("WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<999) INSERT INTO management_receipts SELECT i,?,'op',zeroblob(32),1,0,1,'{}' FROM n", b.grant.ClientID)
	if !equalJSON(t, b.request("devices.rename", in), original) {
		t.Fatal("original lost")
	}
	in["operationId"] = remoteprotocol.NewID()
	b.deny("devices.rename", in, "REMOTE_MANAGEMENT_CAPACITY")
	b.oracle("WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1001) INSERT INTO grants SELECT i,randomblob(32),'browser',?,'test','all','status.read','direct',1,NULL,1,0 FROM n", testDoor)
	b.deny("devices.remove-others.preview", object_(), "REMOTE_DEVICE_REMOVAL_LIMIT")
}

func TestSignedRevokedMachineCannotRenameOrEnable(t *testing.T) {
	b := managed(t, true)
	g := b.pair()
	if _, err := b.store.Revoke(t.Context(), g.ClientID); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"devices.rename", "devices.talk"} {
		in := object_("operationId", remoteprotocol.NewID(), "clientId", g.ClientID)
		if op == "devices.rename" {
			in["name"] = "New"
		} else {
			in["enabled"] = true
		}
		if got := b.request(op, in); got["reason"] != "REMOTE_DEVICE_REVOKED" || got["state"] != "refused" {
			t.Fatal(got)
		}
	}
}

func TestSignedCursorAndOriginalStayBound(t *testing.T) {
	b := managed(t, true)
	g := b.pair()
	cursor := b.request("members.list", object_("cursor", nil, "limit", 1))["nextCursor"]
	if cursor == nil {
		t.Fatal("missing cursor")
	}
	b.deny("members.machines", object_("cursor", cursor, "limit", 1, "memberId", g.ClientID), "REMOTE_INPUT_INVALID")
	id := remoteprotocol.NewID()
	in := object_("operationId", id, "clientId", g.ClientID, "name", "First")
	if got := b.request("devices.rename", in); got["state"] != "committed" {
		t.Fatal(got)
	}
	b.oracle("UPDATE member_machines SET member_id=? WHERE client_id=?", g.ClientID, b.grant.ClientID)
	b.deny("management.operation", object_("operationId", id), "REMOTE_MANAGEMENT_UNAVAILABLE")
	b.oracle("UPDATE management_receipts SET outcome='{}'")
	b.deny("management.operation", object_("operationId", id), "REMOTE_MANAGEMENT_UNAVAILABLE")
	b.deny("members.list", object_("cursor", cursor, "limit", 1), "REMOTE_INPUT_INVALID")
}
