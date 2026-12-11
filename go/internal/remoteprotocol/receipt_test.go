package remoteprotocol

import "testing"

func TestRemoteReceiptKeepsNativeMemberOrderAndAuthority(t *testing.T) {
	const machine = "00000000-0000-4000-8000-000000000002"
	const client = "00000000-0000-4000-8000-000000000004"
	const allowed = "00000000-0000-2000-0000-000000000009"
	expiry := uint64(1790770000050)
	grant := Grant{
		ClientID: client, Kind: "cli", Origin: "cli", Name: "<Seat>",
		Agents: `["` + allowed + `"]`, Scopes: []string{"agents.read", "talk"}, Mode: "hold",
		IssuedAtMs: 1790770000000, ExpiresAtMs: &expiry, Revision: 1,
	}
	authority, err := grant.Authority()
	if err != nil || !authority.PermitsAgent(allowed) || authority.PermitsAgent(client) ||
		!authority.HoldsDispatch() || !grant.LiveAt(expiry-1) || grant.LiveAt(expiry) {
		t.Fatalf("grant authority = %+v, %v", authority, err)
	}
	got, err := ReceiptBytes(grant, machine, [32]byte{})
	const want = `{"grant":{"clientId":"00000000-0000-4000-8000-000000000004","machineId":"00000000-0000-4000-8000-000000000002","profile":"local-v1","publicKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","kind":"cli","origin":"cli","name":"<Seat>","agents":["00000000-0000-2000-0000-000000000009"],"scopes":["agents.read","talk"],"mode":"hold","issuedAtMs":1790770000000,"expiresAtMs":1790770000050,"revision":1,"disabled":false},"machinePublicKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`
	if err != nil || string(got) != want {
		t.Fatalf("receipt = %s, %v; want %s", got, err, want)
	}
	for _, encoded := range []string{`null`, `["` + allowed + `","` + allowed + `"]`, `["00000000-0000-0000-0000-000000000000"]`} {
		grant.Agents = encoded
		if _, err := ReceiptBytes(grant, machine, [32]byte{}); err == nil || grant.LiveAt(expiry-1) {
			t.Fatalf("accepted invalid stored authority %s", encoded)
		}
	}
}
