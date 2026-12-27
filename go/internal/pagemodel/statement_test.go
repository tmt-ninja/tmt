package colabmodel

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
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
	wantAdmission(t, "retention.set", map[string]any{"pageId": p}, false)
	wantAdmission(t, "retention.set", map[string]any{"pageId": p, "days": 7}, true)
	for _, role := range []string{"owner", "admin", "EDITOR"} {
		bad := maps.Clone(member)
		bad["role"] = role
		wantAdmission(t, "member.add", bad, false)
	}
	for field, width := range map[string]int{"encKey": 31, "signKey": 32} {
		bad := maps.Clone(member)
		bad[field] = binaryEncoding.EncodeToString(make([]byte, width))
		wantAdmission(t, "member.add", bad, false)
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
	for _, mode := range []string{"private", "link"} {
		share["mode"] = mode
		for _, keys := range [][]StatementPublishedKey{nil, {}, {k10}} {
			share["publishedKeys"] = keys
			wantAdmission(t, "page.share", share, keys != nil && len(keys) == 0)
		}
	}
	for _, literal := range [][]byte{[]byte("-1"), []byte("1.5"), []byte(`"1"`), []byte("0"), []byte("1.0"), []byte("1e1"), []byte("9007199254740992")} {
		raw := append([]byte(`{"pageId":"`+p+`","days":`), bytes.TrimSpace(literal)...)
		if _, err := DecodeStatementPayload("retention.set", append(raw, '}')); err == nil {
			t.Fatalf("accepted invalid days %q", literal)
		}
	}
}

func TestOwnerMemberVectorsIsolatePrincipalAdmission(t *testing.T) {
	v, _, _, _ := authorityFixture(t)
	head := v.genesis(t)
	owner, seed := [32]byte(vectorHex(t, v.Public)), [32]byte(vectorHex(t, v.Seed))
	var rows struct {
		Cases []struct {
			Name, Operation string
			Accepted        *bool
			Envelope        json.RawMessage
		}
	}
	readVector(t, "owner-member-v1.json", &rows)
	if len(rows.Cases) != 4 {
		t.Fatalf("expected four owner rows, got %d", len(rows.Cases))
	}
	for _, row := range rows.Cases {
		t.Run(row.Name, func(t *testing.T) {
			stmt, err := ParseStatementJSON(row.Envelope)
			if err != nil || row.Accepted == nil || !VerifySignature(owner[:], stmt.statement, stmt.signature[:]) {
				t.Fatalf("invalid owner vector: %v", err)
			}
			if _, err := DecodeStatementPayload(row.Operation, stmt.payload); err != nil {
				t.Fatal(err)
			}
			_, verify := stmt.VerifyNext(v.Space, owner, &head)
			_, sign := SignStatement(v.Space, &head, row.Operation, stmt.payload, seed)
			if (verify == nil) != *row.Accepted || (sign == nil) != *row.Accepted {
				t.Fatalf("verify %v, sign %v, want accepted %t", verify, sign, *row.Accepted)
			}
		})
	}
}

func TestHistoryPayloadAndOwnerStatements(t *testing.T) {
	v, _, _, _ := authorityFixture(t)
	head := v.genesis(t)
	owner := [32]byte(vectorHex(t, v.Public))
	if len(v.HistoryCases) != 10 {
		t.Fatalf("expected ten history rows, got %d", len(v.HistoryCases))
	}
	for _, row := range v.HistoryCases {
		t.Run(row.Name, func(t *testing.T) {
			_, decode := DecodeStatementPayload(row.Operation, []byte(row.Payload))
			stmt, verify := ParseStatementJSON(row.Envelope)
			if verify == nil {
				_, verify = stmt.VerifyNext(v.Space, owner, &head)
			}
			if row.Accepted == nil || (decode == nil) != *row.Accepted || (verify == nil) != *row.Accepted {
				t.Fatalf("history decode %v, verify %v", decode, verify)
			}
		})
	}
	if validStatementOperation("page.scripts") || !validStatementOperation("page.history") {
		t.Fatal("wrong history operation admission")
	}
	wrong, err := ParseStatementJSON(v.HistoryWrongOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrong.VerifyNext(v.Space, owner, &head); err == nil {
		t.Fatal("accepted history from another owner")
	}
}

func TestStatementLimitsWithUniqueOrderedEntries(t *testing.T) {
	v, _, _, _ := authorityFixture(t)
	var member map[string]any
	if err := json.Unmarshal([]byte(v.Payload), &member); err != nil {
		t.Fatal(err)
	}
	var ids []string
	var cuts []map[string]string
	var keys []StatementPublishedKey
	for i := 1; i <= 513; i++ {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012x", i)
		ids = append(ids, id)
		cut, err := (StreamCut{StreamID: id, Namespace: "content", CheckpointSeq: "0", TailHeadSeq: "0"}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		cuts = append(cuts, map[string]string{"pageId": v.Page, "epoch": "1", "namespace": "content", "cut": binaryEncoding.EncodeToString(cut)})
		if i <= 65 {
			keys = append(keys, StatementPublishedKey{strconv.Itoa(i), binaryEncoding.EncodeToString(vectorHex(t, v.EpochKey))})
		}
	}
	check := func(op string, payload any, want bool) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeStatementPayload(op, raw); (err == nil) != want {
			t.Errorf("%s want accepted %t, got %v", op, want, err)
		}
	}
	for extra := range 2 {
		member["pages"] = ids[:256+extra]
		check("member.add", member, extra == 0)
		check("device.revoke", map[string]any{"deviceId": v.Device, "cuts": cuts[:512+extra]}, extra == 0)
		check("page.share", map[string]any{"pageId": v.Page, "mode": "public", "epoch": strconv.Itoa(64 + extra), "publishedKeys": keys[:64+extra]}, extra == 0)
	}
	base := []byte(`{"pageId":"` + v.Page + `"}`)
	exact := append(base, bytes.Repeat([]byte(" "), 768*1024-len(base))...)
	if _, err := DecodeStatementPayload("page.delete", exact); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeStatementPayload("page.delete", append(exact, ' ')); err == nil {
		t.Fatal("accepted oversized payload")
	}
	if _, err := DecodeStatementPayload("page.delete", append([]byte(`{"pageId":"`+v.Page+`",`), base[1:]...)); err == nil {
		t.Fatal("duplicate page ID")
	}
	if _, err := DecodeStatementPayload("unknown", []byte("{}")); err == nil {
		t.Fatal("unknown operation")
	}
}

func TestStatementBindsExactPayloadBytes(t *testing.T) {
	v, _, _, _ := authorityFixture(t)
	seed := [32]byte(vectorHex(t, v.Seed))
	want := v.genesis(t)
	for _, suffix := range []string{"", " "} {
		stmt, err := SignStatement(v.Space, nil, "member.add", []byte(v.Payload+suffix), seed)
		if err != nil {
			t.Fatal(err)
		}
		got, err := stmt.Hash()
		if err != nil || (got == want.Hash) != (suffix == "") {
			t.Fatalf("statement hash for suffix %q: %v", suffix, err)
		}
	}
	stmt, err := ParseStatementJSON(v.Statement)
	if err != nil {
		t.Fatal(err)
	}
	stmt.signature = [64]byte{}
	if _, err := stmt.VerifyNext(v.Space, [32]byte(vectorHex(t, v.Public)), nil); err == nil {
		t.Fatal("accepted zero signature")
	}
	for _, prefix := range []string{`{"extra":true,`, `{"payload":"` + binaryEncoding.EncodeToString(stmt.payload) + `",`} {
		if _, err := ParseStatementJSON(append([]byte(prefix), v.Statement[1:]...)); err == nil {
			t.Fatal("accepted extra or duplicate statement field")
		}
	}
}

func TestGenesisPinsEditorAndSuccessorsCannotReusePrincipal(t *testing.T) {
	v, _, _, _ := authorityFixture(t)
	head := v.genesis(t)
	seed, owner := [32]byte(vectorHex(t, v.Seed)), [32]byte(vectorHex(t, v.Public))
	var original map[string]any
	if err := json.Unmarshal([]byte(v.Payload), &original); err != nil {
		t.Fatal(err)
	}
	check := func(op string, prev *StatementHead, fields map[string]any, want bool) {
		t.Helper()
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeStatementPayload(op, raw); err != nil {
			t.Fatalf("invalid schema: %v", err)
		}
		_, signErr := SignStatement(v.Space, prev, op, raw, seed)
		// Independently sign even when the local signer refuses the principal.
		h := StatementHeader{Space: v.Space, Operation: op, PayloadDigest: sha256.Sum256(raw), Revision: "1"}
		if prev != nil {
			h.Revision, h.PreviousHash = "2", prev.Hash
		}
		input, err := h.Encode()
		if err != nil {
			t.Fatal(err)
		}
		stmt := StatementEnvelope{statement: input, payload: raw, signature: [64]byte(ed25519.Sign(ed25519.NewKeyFromSeed(seed[:]), input))}
		result, verifyErr := stmt.VerifyNext(v.Space, owner, prev)
		if (signErr == nil) != want || (verifyErr == nil) != want {
			t.Fatalf("%s sign=%v verify=%v want %t", op, signErr, verifyErr, want)
		}
		if want && result.Head.OwnerMember != head.OwnerMember {
			t.Fatal("changed owner binding")
		}
	}
	check("page.history", nil, map[string]any{"pageId": v.Page, "mode": "shared"}, false)
	member := maps.Clone(original)
	member["role"] = "viewer"
	check("member.add", nil, member, false)
	key := SigningPublicKey([32]byte{3})
	member["role"], member["memberId"] = "editor", v.Page
	member["signKey"], member["encKey"] = binaryEncoding.EncodeToString(key[:]), binaryEncoding.EncodeToString(bytes.Repeat([]byte{4}, 32))
	check("member.add", &head, member, true)
	for _, field := range []string{"memberId", "signKey", "encKey"} {
		reuse := maps.Clone(member)
		reuse[field] = original[field]
		check("member.add", &head, reuse, false)
	}
}

func TestEpochStatementBindsBaselineWrapAndEarlierCut(t *testing.T) {
	v, w, _, _ := authorityFixture(t)
	head := v.genesis(t)
	key := binaryEncoding.EncodeToString(vectorHex(t, v.EpochKey))
	baseline := map[string]string{"pageId": v.Page, "epoch": "1", "sourceDigest": key, "baselineCommitment": key, "title": "Page", "objectEnvelopeHash": key, "membershipRevision": "2"}
	payload := map[string]any{"pageId": v.Page, "epoch": "1", "cuts": []any{}, "baseline": baseline, "wraps": []json.RawMessage{v.Wrap}}
	check := func(schema, sign bool) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		_, decode := DecodeStatementPayload("epoch.advance", raw)
		_, signed := SignStatement(v.Space, &head, "epoch.advance", raw, [32]byte(vectorHex(t, v.Seed)))
		if (decode == nil) != schema || (signed == nil) != sign {
			t.Fatalf("decode %v sign %v, want %t %t", decode, signed, schema, sign)
		}
	}
	check(true, true)
	baseline["membershipRevision"] = "3"
	check(false, false) // The wrap still names revision two.
	h, err := w.Header()
	if err != nil {
		t.Fatal(err)
	}
	h.MembershipRevision = "3"
	future, err := SealWrap(h, [32]byte(vectorHex(t, v.EpochKey)), [32]byte(vectorHex(t, v.Seed)))
	if err != nil {
		t.Fatal(err)
	}
	next, err := future.JSON()
	if err != nil {
		t.Fatal(err)
	}
	payload["wraps"] = []json.RawMessage{next}
	check(true, false) // Internally consistent but ahead of the next statement.
	baseline["membershipRevision"] = "2"
	w.signature = [64]byte{}
	invalid, err := w.JSON()
	if err != nil {
		t.Fatal(err)
	}
	payload["wraps"] = []json.RawMessage{invalid}
	check(true, false)
	payload["wraps"] = []json.RawMessage{v.Wrap}
	baseline["pageId"] = v.Device
	check(false, false)
	baseline["pageId"] = v.Page
	cut, err := (StreamCut{StreamID: v.Device, Namespace: "content", CheckpointSeq: "0", TailHeadSeq: "0"}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	payload["cuts"] = []map[string]string{{"pageId": v.Page, "epoch": "1", "namespace": "content", "cut": binaryEncoding.EncodeToString(cut)}}
	check(true, false)
	payload["epoch"] = "2"
	check(false, false)
}

func TestOnlyDeviceRevocationListsSortedUniqueFolds(t *testing.T) {
	const id = "50000000-0000-4000-8000-000000000001"
	revoke := func(folds []string) (StatementDeviceRevoke, error) {
		t.Helper()
		fields := map[string]any{"deviceId": id, "cuts": []string{}}
		if folds != nil {
			fields["folds"] = folds
		}
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		value, err := DecodeStatementPayload("device.revoke", raw)
		if err != nil {
			return StatementDeviceRevoke{}, err
		}
		return value.(StatementDeviceRevoke), nil
	}
	var hashes []string
	for i := range 513 {
		var h [32]byte
		binary.BigEndian.PutUint16(h[:], uint16(i))
		hashes = append(hashes, binaryEncoding.EncodeToString(h[:]))
	}
	listed, err := revoke(hashes[:512])
	if err != nil || !listed.ListsFold([32]byte{}) || !listed.ListsFold([32]byte{1, 255}) || listed.ListsFold([32]byte{2}) {
		t.Fatalf("fold list membership: %v", err)
	}
	none, err := revoke(nil)
	if err != nil || none.ListsFold([32]byte{}) {
		t.Fatalf("legacy revocation: %v", err)
	}
	for _, bad := range [][]string{hashes, {hashes[1], hashes[0]}, {hashes[1], hashes[1]}, {binaryEncoding.EncodeToString(bytes.Repeat([]byte{1}, 31))}, {"!"}} {
		if _, err := revoke(bad); err == nil {
			t.Errorf("accepted invalid fold list of size %d", len(bad))
		}
	}
	if _, err := DecodeStatementPayload("member.remove", []byte(`{"memberId":"`+id+`","cuts":[],"folds":[]}`)); err == nil {
		t.Fatal("accepted folds on member removal")
	}
}
