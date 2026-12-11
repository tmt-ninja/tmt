package colabmodel

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func TestColabOwnerChainMatchesOracleAndRejectsReplayForkAndSubstitution(t *testing.T) {
	var v struct {
		Space, Seed, Public, StatementHash, Page string
		Statement                                json.RawMessage
	}
	readVector(t, "authority-v1.json", &v)
	owner := [32]byte(vectorHex(t, v.Public))
	seed := [32]byte(vectorHex(t, v.Seed))
	first, err := ParseStatementJSON(v.Statement)
	if err != nil {
		t.Fatal(err)
	}
	genesis, err := first.VerifyNext(v.Space, owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if genesis.Head.Revision != 1 || genesis.Head.Hash != [32]byte(vectorHex(t, v.StatementHash)) {
		t.Fatalf("genesis head: %+v", genesis.Head)
	}
	if _, err := first.VerifyNext(v.Space, owner, &genesis.Head); err == nil {
		t.Fatal("admitted replay as next statement")
	}
	payload := []byte(`{"pageId":"` + v.Page + `","mode":"shared"}`)
	next, err := SignStatement(v.Space, &genesis.Head, "page.history", payload, seed)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := next.JSON()
	if err != nil {
		t.Fatal(err)
	}
	roundtrip, err := ParseStatementJSON(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roundtrip.VerifyNext(v.Space, owner, &genesis.Head); err != nil {
		t.Fatal(err)
	}
	fork := genesis.Head
	fork.Hash[0] ^= 1
	for _, previous := range []*StatementHead{nil, &fork} {
		if _, err := roundtrip.VerifyNext(v.Space, owner, previous); err == nil {
			t.Fatal("admitted statement without the exact previous head")
		}
	}
	otherOwner := owner
	otherOwner[0] ^= 1
	if _, err := first.VerifyNext(v.Space, otherOwner, nil); err == nil {
		t.Fatal("admitted a different root")
	}
	var changed statementWire
	if err := json.Unmarshal(v.Statement, &changed); err != nil {
		t.Fatal(err)
	}
	changed.Payload = binaryEncoding.EncodeToString(payload)
	raw, err := json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseStatementJSON(raw); err == nil {
		t.Fatal("admitted substituted payload")
	}
}

func TestColabStrictOwnerPayloadSchemas(t *testing.T) {
	var v struct {
		Page, Device, Public, RecipientSeed, Payload, EpochKey string
		Wrap                                                   json.RawMessage
	}
	readVector(t, "authority-v1.json", &v)
	p, d := v.Page, v.Device
	pk := binaryEncoding.EncodeToString(vectorHex(t, v.Public))
	ek := binaryEncoding.EncodeToString(vectorHex(t, v.RecipientSeed))
	baseline := map[string]any{
		"pageId": p, "epoch": "1", "sourceDigest": ek, "baselineCommitment": ek, "title": "Page",
		"objectEnvelopeHash": ek, "membershipRevision": "2",
	}
	var member map[string]any
	if err := json.Unmarshal([]byte(v.Payload), &member); err != nil {
		t.Fatal(err)
	}
	cases := map[string]map[string]any{
		"member.add":     member,
		"member.remove":  {"memberId": d, "cuts": []any{}},
		"member.role":    {"memberId": d, "cuts": []any{}, "role": "viewer"},
		"link.add":       {"linkId": d, "role": "editor", "linkSignKey": pk, "linkEncKey": ek, "pages": []string{p}},
		"link.remove":    {"linkId": d, "cuts": []any{}},
		"device.revoke":  {"deviceId": d, "cuts": []any{}},
		"bridge.add":     {"machineId": d, "machineSignKey": pk, "encKey": ek, "pages": []string{p}},
		"epoch.advance":  {"pageId": p, "epoch": "1", "cuts": []any{}, "baseline": baseline, "wraps": []json.RawMessage{v.Wrap}},
		"page.share":     {"pageId": p, "epoch": "1", "mode": "private"},
		"page.history":   {"pageId": p, "mode": "shared"},
		"retention.set":  {"pageId": p, "days": nil},
		"page.archive":   {"pageId": p},
		"page.unarchive": {"pageId": p},
		"page.delete":    {"pageId": p},
	}
	wantAdmission := func(t *testing.T, op string, fields map[string]any, want bool) {
		t.Helper()
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		_, err = DecodeStatementPayload(op, raw)
		if (err == nil) != want {
			t.Fatalf("%s accepted = %t (%v); want %t", op, err == nil, err, want)
		}
	}
	for op, fields := range cases {
		t.Run(op, func(t *testing.T) {
			wantAdmission(t, op, fields, true)
			fields["extra"] = true
			wantAdmission(t, op, fields, false)
			delete(fields, "extra")
		})
	}
	for _, pages := range [][]string{{p, p}, {d, p}, slices.Repeat([]string{p}, 257)} {
		member["pages"] = pages
		wantAdmission(t, "member.add", member, false)
	}
	cut, err := (StreamCut{StreamID: d, Namespace: "content", CheckpointSeq: "0", TailHeadSeq: "0"}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	makeCut := func(epoch string) map[string]any {
		return map[string]any{"pageId": p, "epoch": epoch, "namespace": "content", "cut": binaryEncoding.EncodeToString(cut)}
	}
	revoke := cases["device.revoke"]
	revoke["cuts"] = []any{makeCut("2"), makeCut("10")}
	wantAdmission(t, "device.revoke", revoke, true)
	for _, bad := range [][]any{{makeCut("10"), makeCut("2")}, {makeCut("2"), makeCut("2")}, slices.Repeat([]any{makeCut("2")}, 513)} {
		revoke["cuts"] = bad
		wantAdmission(t, "device.revoke", revoke, false)
	}
	key := binaryEncoding.EncodeToString(vectorHex(t, v.EpochKey))
	k2, k10 := StatementPublishedKey{"2", key}, StatementPublishedKey{"10", key}
	share := map[string]any{"pageId": p, "mode": "public", "epoch": "10", "publishedKeys": []StatementPublishedKey{k2, k10}}
	wantAdmission(t, "page.share", share, true)
	for _, bad := range []any{nil, []StatementPublishedKey{}, []StatementPublishedKey{k2},
		[]StatementPublishedKey{k10, k2}, []StatementPublishedKey{k10, k10}, slices.Repeat([]StatementPublishedKey{k10}, 65)} {
		share["publishedKeys"] = bad
		wantAdmission(t, "page.share", share, false)
	}
	for _, literal := range [][]byte{[]byte("0"), []byte("1.0"), []byte("1e1"), []byte("9007199254740992")} {
		raw := append([]byte(`{"pageId":"`+p+`","days":`), bytes.TrimSpace(literal)...)
		if _, err := DecodeStatementPayload("retention.set", append(raw, '}')); err == nil {
			t.Fatalf("accepted invalid days %q", literal)
		}
	}
}
