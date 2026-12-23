package control

import (
	"encoding/json/v2"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func TestNetworkStatusOmitsInvitation(t *testing.T) {
	f := fresh(t)
	f.cfg.Origin = "https://door.example"
	check(t, f.store.BindOrigin(t.Context(), f.cfg.Origin, false))
	f.cfg.Invites = &pairing.Invites{Store: f.store, Origin: f.cfg.Origin, Prefix: f.cfg.Prefix}
	f.start()
	invite := f.call("{\"op\":\"network.invite\",\"input\":{\"name\":\"Pat\",\"role\":\"owner\"}}")
	_, code, ok := strings.Cut(invite["url"].(string), "#")
	if !ok || len(code) != 26 {
		t.Fatal("missing invitation fragment")
	}
	for _, request := range []string{"{\"op\":\"status\"}", "{\"op\":\"status\",\"machine\":true}", "{\"op\":\"status\",\"objects\":true}"} {
		raw, err := json.Marshal(f.call(request))
		check(t, err)
		if !strings.Contains(string(raw), f.cfg.Origin) || strings.Contains(string(raw), code) {
			t.Fatal("invalid status projection")
		}
	}
}

func (f *fixture) members(op string, in row) document {
	f.t.Helper()
	v, err := f.client.Members(f.t.Context(), op, in)
	check(f.t, err)
	if v == nil {
		f.t.Fatal("owner absent")
	}
	return v
}
func TestMemberReadsAndExactMachineMutationsUseServingStore(t *testing.T) {
	f := fresh(t)
	ctx := t.Context()
	grant, err := (remoteprotocol.OwnerPolicy{}).GrantFor(remoteprotocol.Enrollment{MachineID: f.machine, WindowID: f.window, OfferID: remoteprotocol.NewID(), Kind: "browser", Origin: origin, Name: "Tablet", PublicKey: [32]byte{9}}, remoteprotocol.NewID(), uint64(time.Now().UnixMilli()))
	check(t, err)
	member, err := f.store.CommitGrant(ctx, grant, remoteprotocol.NewID(), [32]byte{})
	check(t, err)
	f.start()
	f.refuse(`{"op":"members.list","cursor":null,"limit":50,"admin":true}`, "REMOTE_INPUT_INVALID")
	f.refuse(`{"op":"members.list","limit":50}`, "REMOTE_INPUT_INVALID")
	f.refuse(`{"op":"members.machines","cursor":null,"limit":50,"memberId":""}`, "REMOTE_INPUT_INVALID")
	roster := f.call(`{"op":"members.list","cursor":null,"limit":50}`)
	if roster["administrator"] != true || roster["members"].([]any)[0].(map[string]any)["memberId"] != member {
		t.Fatal(roster)
	}
	machines := f.call(`{"op":"members.machines","cursor":null,"limit":50,"memberId":"` + member + `"}`)
	item := machines["machines"].([]any)[0].(map[string]any)
	if item["clientId"] != grant.ClientID || item["liveSessionCount"] != float64(0) || item["lastActivityAtMs"] != nil {
		t.Fatal(item)
	}
	read := func(in row) document { return f.members("members.read", in) }
	if read(row{"view": "roster", "limit": 50})["members"] == nil || read(row{"view": "machines", "reference": member, "limit": 50})["machines"] == nil {
		t.Fatal("missing shared projection")
	}
	target := func() document { return read(row{"view": "resolveMachine", "clientId": grant.ClientID}) }
	mutate := func(in row) document { return f.members("members.machine.mutate", in) }
	before := target()["target"]
	if got := mutate(row{"action": "rename", "target": before, "name": "Work"}); string(got["changed"]) != "true" {
		t.Fatal(got)
	}
	if got := mutate(row{"action": "designate", "target": target()["target"]}); got.text("designatedClientId") != grant.ClientID {
		t.Fatal(got)
	}
	designation := read(row{"view": "designation"})["target"]
	var bound document
	check(t, json.Unmarshal(designation, &bound))
	if bound.text("clientId") != grant.ClientID {
		t.Fatal(bound)
	}
	_, err = f.client.Members(ctx, "members.machine.mutate", row{"action": "undesignate", "expected": nil})
	code(t, err, "REMOTE_MEMBER_CONFLICT")
	mutate(row{"action": "undesignate", "expected": designation})
	if string(read(row{"view": "designation"})["target"]) != "null" {
		t.Fatal("designation survived")
	}
	person := func() document { return read(row{"view": "resolve", "reference": member}) }
	old := person()["target"]
	if v := f.members("members.mutate", row{"action": "rename", "name": "Reader", "target": old}); v.text("state") != "committed" {
		t.Fatal(v)
	}
	_, err = f.client.Members(ctx, "members.mutate", row{"action": "revoke", "target": old})
	code(t, err, "REMOTE_MEMBER_CONFLICT")
	_, err = f.client.Members(ctx, "members.machine.mutate", row{"action": "remove", "target": before})
	code(t, err, "REMOTE_MEMBER_CONFLICT")
	f.members("members.mutate", row{"action": "sending", "enabled": true, "target": person()["target"]})
	mutate(row{"action": "remove", "target": target()["target"]})
	g, ok, err := f.store.Grant(ctx, grant.ClientID)
	check(t, err)
	if !ok || !g.Disabled || g.Name != "Work" {
		t.Fatal("unexpected machine state")
	}
	f.members("members.mutate", row{"action": "revoke", "target": person()["target"]})
	p, err := f.store.ResolveMember(ctx, member)
	check(t, err)
	if p.RevokedAtMs == nil || p.DisplayName != "Reader" {
		t.Fatal(p)
	}
}

// Both operations belong to the terminal of a hub. They take exactly their own fields.
func TestManagingAHubIsDecidedAtTheTerminal(t *testing.T) {
	f := fresh(t)
	f.cfg.Origin = "https://door.example"
	check(t, f.store.BindOrigin(t.Context(), f.cfg.Origin, false))
	invites := &pairing.Invites{Store: f.store, Origin: f.cfg.Origin, Prefix: f.cfg.Prefix}
	f.cfg.Invites = invites
	f.start()
	device := remoteprotocol.NewID()
	manage := func(rest string) string { return `{"op":"network.manage","clientId":"` + device + `"` + rest + `}` }
	f.refuse(manage(`,"manages":true`), "REMOTE_INPUT_INVALID") // not a hub
	invites.Hub = true
	for _, rest := range []string{"", `,"manages":"true"`, `,"manages":null`, `,"manages":true,"role":"owner"`} {
		f.refuse(manage(rest), "REMOTE_INPUT_INVALID")
	}
	if e, ok := f.call(manage(`,"manages":true`))["error"]; !ok {
		t.Fatal("a device that does not exist got the right", e)
	}
	f.refuse(`{"op":"network.guests","limit":1}`, "REMOTE_INPUT_INVALID")
	f.call(`{"op":"network.invite","input":{"name":"Sam"}}`)
	guests, _ := f.call(`{"op":"network.guests"}`)["guests"].([]any)
	if len(guests) != 1 {
		t.Fatal(guests)
	}
	if g := guests[0].(map[string]any); g["name"] != "Sam" || g["joined"] != false {
		t.Fatal(g)
	}
}
